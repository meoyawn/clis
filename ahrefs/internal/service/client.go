package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const maxResponseBytes = 32 << 20

// Ahrefs binds BSSESSID to the browser's User-Agent and rejects the session
// (HTTP 401) from another one. Keep this in step with Ardia's Chrome version.
const userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36"

// The web client's release; Ahrefs varies responses on it.
const clientVersion = "release-20261218-bk80360-f93f8f80f2c2f"

var diagnosticPattern = regexp.MustCompile(`^[A-Za-z0-9_.:/ -]{1,128}$`)

// Names an OCaml variant constructor, such as an error code or a table cell tag.
var variantPattern = regexp.MustCompile(`^[A-Z][A-Za-z0-9_]{1,63}$`)

type Client struct {
	http *http.Client
}

func NewClient(client *http.Client) *Client { return &Client{http: client} }

// All endpoints used here are the web application's read-only POST queries.
func (c *Client) call(ctx context.Context, endpoint string, input, output any) error {
	return c.post(ctx, endpoint, "/site-audit", input, output)
}

func (c *Client) post(ctx context.Context, endpoint, referer string, input, output any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("encode %s request: %w", endpoint, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, Origin+"/v4/"+endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create %s request: %w", endpoint, err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", Origin)
	req.Header.Set("Referer", Origin+referer)
	req.Header.Set("User-Agent", userAgent)
	return c.read(req, endpoint, output)
}

func (c *Client) get(ctx context.Context, endpoint string, input, output any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("encode %s request: %w", endpoint, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, Origin+"/v4/"+endpoint+"?input="+url.QueryEscape(string(body)), nil)
	if err != nil {
		return fmt.Errorf("create %s request: %w", endpoint, err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", Origin+"/site-explorer")
	req.Header.Set("Origin", Origin)
	req.Header.Set("User-Agent", userAgent)
	return c.read(req, endpoint, output)
}

func (c *Client) read(req *http.Request, endpoint string, output any) error {
	req.Header.Set("X-Client-Version", clientVersion)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("request to Ahrefs %s failed: %w", endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		extra := ""
		if retry := resp.Header.Get("Retry-After"); resp.StatusCode == http.StatusTooManyRequests && diagnosticPattern.MatchString(retry) {
			extra += "; Retry-After: " + retry
		}
		if requestID := resp.Header.Get("X-Request-Id"); diagnosticPattern.MatchString(requestID) {
			extra += "; request ID: " + requestID
		}
		return fmt.Errorf("request to Ahrefs %s returned HTTP %d%s; no retry performed; check the signed-in Ardia session before rerunning", endpoint, resp.StatusCode, extra)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read Ahrefs %s response: %w", endpoint, err)
	}
	if len(b) > maxResponseBytes {
		return fmt.Errorf("response from Ahrefs %s exceeded %d bytes", endpoint, maxResponseBytes)
	}
	if !json.Valid(b) {
		return fmt.Errorf("request to Ahrefs %s returned a non-JSON response; check for a login or protection page in Ardia", endpoint)
	}
	// Some web queries return bare objects/arrays, others an OCaml result tuple.
	if strings.HasPrefix(strings.TrimSpace(string(b)), "[") {
		var parts []json.RawMessage
		if err := json.Unmarshal(b, &parts); err != nil {
			return fmt.Errorf("decode Ahrefs %s response: %w", endpoint, err)
		}
		var tag string
		if len(parts) > 0 && json.Unmarshal(parts[0], &tag) == nil {
			if tag != "Ok" || len(parts) != 2 {
				var code string
				if len(parts) == 2 && json.Unmarshal(parts[1], &code) == nil && code == "SeDomainIsNotVerified" {
					return fmt.Errorf("request to Ahrefs %s: domain is not verified; this account requires domain ownership or a plan with competitor access", endpoint)
				}
				if len(parts) == 2 && json.Unmarshal(parts[1], &code) == nil && code == "SeRowsPerReportLimitReached" {
					return fmt.Errorf("request to Ahrefs %s: the plan's rows-per-report limit is reached; read fewer rows or from a smaller offset", endpoint)
				}
				return fmt.Errorf("request to Ahrefs %s returned an API error%s or unsupported result; check the signed-in Ardia session", endpoint, errorCode(parts))
			}
			b = parts[1]
		}
	}
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		return fmt.Errorf("request to Ahrefs %s returned an empty result", endpoint)
	}
	if err := json.Unmarshal(b, output); err != nil {
		return fmt.Errorf("decode Ahrefs %s response: %w", endpoint, err)
	}
	return nil
}

// Names the error variant of an ["Error", "Code"] or ["Error", ["Code", ...]]
// result when it is a plain identifier; other content is never echoed.
func errorCode(parts []json.RawMessage) string {
	if len(parts) != 2 {
		return ""
	}
	var code string
	if json.Unmarshal(parts[1], &code) != nil {
		var nested []json.RawMessage
		if json.Unmarshal(parts[1], &nested) != nil || len(nested) == 0 || json.Unmarshal(nested[0], &code) != nil {
			return ""
		}
	}
	if !variantPattern.MatchString(code) {
		return ""
	}
	return " (" + code + ")"
}
