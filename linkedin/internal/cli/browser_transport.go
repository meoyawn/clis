package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	ardiaBrowseSession   = "linkedin-cli"
	ardiaScriptTimeout   = "10m"
	ardiaMaxInlineBody   = 16 << 20
	ardiaMaxResponseBody = 64 << 20
	ardiaRequestTimeout  = 10 * time.Minute
)

type ardiaScriptRunner func(ctx context.Context, script string) ([]byte, error)

// ardiaTransport executes authenticated LinkedIn requests inside the user's
// running Ardia browser. Cookies, CSRF tokens and response cookie rotations
// stay in the browser jar instead of being replayed from a stale snapshot.
type ardiaTransport struct {
	run ardiaScriptRunner
}

func newArdiaHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       ardiaRequestTimeout,
		Transport:     &ardiaTransport{run: runArdiaScript},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func runArdiaScript(ctx context.Context, script string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "ardia", "--json", "browse", "script",
		"--session", ardiaBrowseSession,
		"--close",
		"--timeout", ardiaScriptTimeout,
		"--max-output", "0")
	cmd.Stdin = strings.NewReader(script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		// ardia browse script prints a JSON error envelope on stdout and exits 1
		// for script failures; let RoundTrip surface that specific error.
		if trimmed := bytes.TrimSpace(stdout.Bytes()); json.Valid(trimmed) {
			return trimmed, nil
		}
		detail := cleanArdiaError(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return nil, fmt.Errorf("ardia browser unavailable for the saved Ardia session: %s; open Ardia and sign in to linkedin.com, or re-import another browser", detail)
	}
	return stdout.Bytes(), nil
}

type ardiaBridgeRequest struct {
	URL        string            `json:"url"`
	Method     string            `json:"method"`
	Headers    map[string]string `json:"headers"`
	Referrer   string            `json:"referrer,omitempty"`
	BodyBase64 string            `json:"bodyBase64,omitempty"`
	HasFile    bool              `json:"hasFile,omitempty"`
	FilePath   string            `json:"filePath,omitempty"`
	FileFirst  int64             `json:"fileFirst,omitempty"`
	FileLast   int64             `json:"fileLast,omitempty"`
	CSRF       bool              `json:"csrf,omitempty"`
	Flagship   bool              `json:"flagship,omitempty"`
}

type ardiaBridgeResponse struct {
	Redirected bool              `json:"redirected"`
	Status     int               `json:"status"`
	StatusText string            `json:"statusText"`
	URL        string            `json:"url"`
	Headers    map[string]string `json:"headers"`
	Body       string            `json:"body"`
	Encoding   string            `json:"encoding"`
}

type ardiaEnvelope struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
	Code    string          `json:"code"`
}

type ardiaEnvelopeData struct {
	Value json.RawMessage `json:"value"`
}

// requestFileBody carries both a normal io.Reader for the fallback HTTP
// transport and the local path/range so the browser can attach the file
// directly without base64-encoding large uploads.
type requestFileBody struct {
	reader      io.Reader
	path        string
	first, last int64
}

func (b *requestFileBody) Read(p []byte) (int, error) { return b.reader.Read(p) }

// Close keeps http.NewRequestWithContext from wrapping the body in io.NopCloser,
// which would hide browserFile from the Ardia transport.
func (b *requestFileBody) Close() error { return nil }

func (b *requestFileBody) browserFile() (string, int64, int64) {
	return b.path, b.first, b.last
}

func skipArdiaHeader(key string) bool {
	lower := strings.ToLower(key)
	switch lower {
	case "host", "connection", "content-length", "transfer-encoding", "accept-encoding",
		"user-agent", "cookie", "referer", "origin", "accept-charset", "date", "dnt",
		"expect", "keep-alive", "permissions-policy", "priority", "proxy-authorization",
		"proxy-connection", "te", "trailer", "upgrade-insecure-requests", "via",
		"csrf-token":
		return true
	}
	return strings.HasPrefix(lower, "sec-") || strings.HasPrefix(lower, "proxy-") || strings.HasPrefix(lower, "access-control-request-")
}

func prepareArdiaRequest(req *http.Request) (ardiaBridgeRequest, error) {
	u := req.URL
	if u == nil || u.Scheme != "https" || u.Hostname() != "www.linkedin.com" || u.Port() != "" || u.User != nil {
		return ardiaBridgeRequest{}, errors.New("browser-backed LinkedIn request requires https://www.linkedin.com")
	}
	out := ardiaBridgeRequest{
		URL:      u.String(),
		Method:   req.Method,
		Headers:  map[string]string{},
		Referrer: req.Header.Get("Referer"),
	}
	if out.Referrer != "" {
		ref, err := url.Parse(out.Referrer)
		if err != nil || ref.Scheme != "https" || ref.Host != "www.linkedin.com" || ref.User != nil {
			return ardiaBridgeRequest{}, errors.New("browser-backed LinkedIn request has an unsupported referrer")
		}
	}
	for key, values := range req.Header {
		if skipArdiaHeader(key) || len(values) == 0 {
			continue
		}
		out.Headers[strings.ToLower(key)] = strings.Join(values, ", ")
	}
	document := req.Method == http.MethodGet && strings.Contains(req.Header.Get("Accept"), "text/html")
	out.CSRF = !document
	out.Flagship = strings.HasPrefix(u.Path, "/flagship-web/")
	if req.Body != nil && req.Body != http.NoBody {
		defer req.Body.Close()
		if file, ok := req.Body.(interface{ browserFile() (string, int64, int64) }); ok {
			path, first, last := file.browserFile()
			abs, err := filepath.Abs(path)
			if err != nil {
				return ardiaBridgeRequest{}, fmt.Errorf("resolve upload file for Ardia browser: %w", err)
			}
			info, err := os.Stat(abs)
			if err != nil {
				return ardiaBridgeRequest{}, fmt.Errorf("open upload file for Ardia browser: %w", err)
			}
			if !info.Mode().IsRegular() || first < 0 || last < first || last >= info.Size() {
				return ardiaBridgeRequest{}, errors.New("invalid upload file or byte range for Ardia browser")
			}
			out.HasFile = true
			out.FilePath = abs
			out.FileFirst = first
			out.FileLast = last
			return out, nil
		}
		data, err := io.ReadAll(io.LimitReader(req.Body, ardiaMaxInlineBody+1))
		if err != nil {
			return ardiaBridgeRequest{}, fmt.Errorf("read LinkedIn request body for Ardia browser: %w", err)
		}
		if len(data) > ardiaMaxInlineBody {
			return ardiaBridgeRequest{}, fmt.Errorf("LinkedIn request body exceeds %d MiB for the Ardia browser bridge", ardiaMaxInlineBody>>20)
		}
		out.BodyBase64 = base64.StdEncoding.EncodeToString(data)
	}
	return out, nil
}

func buildArdiaScript(req ardiaBridgeRequest) (string, error) {
	encoded, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("encode Ardia browser request: %w", err)
	}
	const prefix = "const __req = "
	const suffix = `;
return await withTab("https://www.linkedin.com/robots.txt", async (p) => {
  if (__req.hasFile) {
    await p.evaluate(() => {
      let input = document.getElementById("__linkedin_cli_upload");
      if (!input) {
        input = document.createElement("input");
        input.type = "file";
        input.id = "__linkedin_cli_upload";
        input.style.display = "none";
        (document.body || document.documentElement).appendChild(input);
      }
    });
    await p.setInputFiles("#__linkedin_cli_upload", __req.filePath);
  }
  return await p.evaluate(async (req) => {
    function cookieValue(name) {
      const prefix = name + "=";
      const parts = (document.cookie || "").split(";");
      for (let i = 0; i < parts.length; i++) {
        const item = parts[i].trim();
        if (item.indexOf(prefix) === 0) return item.slice(prefix.length);
      }
      return "";
    }
    function decodeBase64(value) {
      const binary = atob(value);
      const bytes = new Uint8Array(binary.length);
      for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
      return bytes;
    }
    function encodeBase64(bytes) {
      let binary = "";
      const chunk = 0x8000;
      for (let i = 0; i < bytes.length; i += chunk) {
        binary += String.fromCharCode.apply(null, bytes.subarray(i, i + chunk));
      }
      return btoa(binary);
    }
    const headers = {};
    const inputHeaders = req.headers || {};
    for (const key of Object.keys(inputHeaders)) headers[key] = inputHeaders[key];
    if (req.csrf) {
      const session = cookieValue("JSESSIONID").replace(/^"|"$/g, "");
      if (!session) throw new Error("LinkedIn JSESSIONID cookie is unavailable in Ardia; sign in to linkedin.com in Ardia");
      headers["csrf-token"] = session;
    }
    if (headers["x-li-track"]) {
      const density = window.devicePixelRatio || 1;
      const width = Math.round((window.screen && window.screen.width ? window.screen.width : 0) * density);
      const height = Math.round((window.screen && window.screen.height ? window.screen.height : 0) * density);
      let zone = "UTC";
      try { zone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC"; } catch (e) {}
      const version = req.flagship ? "0.2.9493" : "1.13.49047";
      headers["x-li-track"] = JSON.stringify({
        clientVersion: version,
        mpVersion: version,
        osName: "web",
        timezoneOffset: -new Date().getTimezoneOffset() / 60,
        timezone: zone,
        deviceFormFactor: "DESKTOP",
        mpName: req.flagship ? "web" : "voyager-web",
        displayDensity: density,
        displayWidth: width,
        displayHeight: height
      });
    }
    const options = {
      method: req.method,
      headers: headers,
      credentials: "include",
      redirect: "manual",
      cache: "no-store"
    };
    if (req.referrer) options.referrer = req.referrer;
    else options.referrerPolicy = "no-referrer";
    if (req.hasFile) {
      const input = document.getElementById("__linkedin_cli_upload");
      const file = input && input.files && input.files[0];
      if (!file) throw new Error("LinkedIn upload file is not available in Ardia");
      options.body = file.slice(req.fileFirst, req.fileLast + 1);
    } else if (req.bodyBase64) {
      options.body = decodeBase64(req.bodyBase64);
    }
    let response;
    try {
      response = await fetch(req.url, options);
    } catch (e) {
      throw new Error("LinkedIn browser fetch failed: " + String(e && e.message ? e.message : e));
    }
    if (response.type === "opaqueredirect" || response.status === 0) {
      return { redirected: true };
    }
    const outputHeaders = {};
    response.headers.forEach((value, key) => { outputHeaders[key.toLowerCase()] = value; });
    const declared = Number(outputHeaders["content-length"] || "0");
    if (declared > 67108864) throw new Error("LinkedIn response exceeds 64 MiB");
    const buffer = await response.arrayBuffer();
    if (buffer.byteLength > 67108864) throw new Error("LinkedIn response exceeds 64 MiB");
    const contentType = (outputHeaders["content-type"] || "").toLowerCase();
    const textual = contentType === "" || contentType.indexOf("text/") === 0 ||
      /^application\/(?:json|(?:[a-z0-9.+-]+\+)?json|javascript|ecmascript|xml|(?:[a-z0-9.+-]+\+)?xml|x-www-form-urlencoded|graphql|x-component)/.test(contentType);
    let body = "";
    let encoding = "utf8";
    if (textual) {
      try {
        body = new TextDecoder("utf-8", { fatal: true }).decode(buffer);
      } catch (e) {
        body = encodeBase64(new Uint8Array(buffer));
        encoding = "base64";
      }
    } else {
      body = encodeBase64(new Uint8Array(buffer));
      encoding = "base64";
    }
    return {
      status: response.status,
      statusText: response.statusText,
      url: response.url,
      headers: outputHeaders,
      body: body,
      encoding: encoding
    };
  }, __req);
}, { background: true });`
	return prefix + string(encoded) + suffix, nil
}

func cleanArdiaError(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 500 {
		text = strings.ToValidUTF8(text[:500], "") + "..."
	}
	return text
}

func (t *ardiaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	bridgeReq, err := prepareArdiaRequest(req)
	if err != nil {
		return nil, err
	}
	script, err := buildArdiaScript(bridgeReq)
	if err != nil {
		return nil, err
	}
	run := t.run
	if run == nil {
		run = runArdiaScript
	}
	output, err := run(req.Context(), script)
	if err != nil {
		return nil, err
	}
	var envelope ardiaEnvelope
	if err := json.Unmarshal(bytes.TrimSpace(output), &envelope); err != nil {
		return nil, errors.New("ardia browser returned an invalid script response")
	}
	if !envelope.Success || envelope.Error != "" {
		message := cleanArdiaError(envelope.Error)
		if message == "" {
			message = "browser request failed"
		}
		return nil, fmt.Errorf("LinkedIn browser request failed: %s", message)
	}
	var data ardiaEnvelopeData
	if err := json.Unmarshal(envelope.Data, &data); err != nil || len(data.Value) == 0 || string(data.Value) == "null" {
		return nil, errors.New("ardia browser returned no LinkedIn response data")
	}
	var result ardiaBridgeResponse
	if err := json.Unmarshal(data.Value, &result); err != nil {
		return nil, errors.New("ardia browser returned an invalid LinkedIn response")
	}
	if result.Redirected {
		return &http.Response{
			StatusCode: http.StatusFound,
			Status:     "302 Found",
			Header:     make(http.Header),
			Body:       http.NoBody,
			Request:    req,
		}, nil
	}
	if result.Status < 100 || result.Status > 999 {
		return nil, fmt.Errorf("ardia browser returned invalid LinkedIn HTTP status %d", result.Status)
	}
	var body []byte
	if result.Encoding == "" || result.Encoding == "utf8" {
		body = []byte(result.Body)
	} else {
		if result.Encoding != "base64" {
			return nil, errors.New("ardia browser returned an invalid body encoding")
		}
		decoded, err := base64.StdEncoding.DecodeString(result.Body)
		if err != nil {
			return nil, errors.New("ardia browser returned an invalid base64 LinkedIn response")
		}
		body = decoded
	}
	if len(body) > ardiaMaxResponseBody {
		return nil, fmt.Errorf("LinkedIn response exceeds %d MiB", ardiaMaxResponseBody>>20)
	}
	headers := make(http.Header, len(result.Headers))
	for key, value := range result.Headers {
		switch strings.ToLower(key) {
		case "set-cookie", "set-cookie2", "content-encoding", "transfer-encoding", "connection":
			continue
		}
		headers.Set(key, value)
	}
	if headers.Get("Content-Length") != "" {
		headers.Set("Content-Length", strconv.Itoa(len(body)))
	}
	statusText := result.StatusText
	if statusText == "" {
		statusText = http.StatusText(result.Status)
	}
	status := strconv.Itoa(result.Status)
	if statusText != "" {
		status += " " + statusText
	}
	return &http.Response{
		StatusCode:    result.Status,
		Status:        status,
		Proto:         "HTTP/2.0",
		ProtoMajor:    2,
		ProtoMinor:    0,
		Header:        headers,
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}, nil
}
