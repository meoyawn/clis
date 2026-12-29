package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/publicsuffix"
)

const DefaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/148.0.0.0 Safari/537.36"
const maxPageBytes = 16 << 20
const requestBudget = 2

// DDoSGuardError identifies a blocked catalog request and names the saved
// browser used to import the anonymous cookies, so recovery is actionable.
type DDoSGuardError struct {
	URL     string
	Browser string
	Cause   error
}

func (e *DDoSGuardError) Error() string {
	message := fmt.Sprintf("DDoS-Guard rejected the anonymous session at %s; run megastroy auth import --browser %s, then retry the command", e.URL, BrowserGuidance(e.Browser))
	if e.Cause != nil {
		return message + "; " + e.Cause.Error()
	}
	return message
}

func (e *DDoSGuardError) Unwrap() error { return e.Cause }

type Client struct {
	http            *http.Client
	base            *url.URL
	session         Session
	requests        int
	renewProtection func(context.Context) ([]*http.Cookie, error)
	renewMu         sync.Mutex
	renewed         bool
}

// SetRenewProtection installs the slow-path renewal invoked at most once when
// DDoS-Guard rejects the saved anonymous cookies.
func (c *Client) SetRenewProtection(fn func(context.Context) ([]*http.Cookie, error)) {
	c.renewProtection = fn
}

func NewClient(session Session) (*Client, error) {
	base, err := url.Parse(Origin)
	if err != nil {
		return nil, fmt.Errorf("parse catalog origin: %w", err)
	}
	jar, err := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	if err != nil {
		return nil, fmt.Errorf("create cookie jar: %w", err)
	}
	jar.SetCookies(base, session.HTTPCookies(time.Now()))
	if session.UserAgent == "" {
		session.UserAgent = DefaultUserAgent
	}
	if strings.ContainsAny(session.UserAgent, "\r\n") {
		return nil, fmt.Errorf("user-agent must not contain newlines")
	}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ResponseHeaderTimeout: 30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		DisableKeepAlives:     true,
	}
	return &Client{
		base: base, session: session,
		http: &http.Client{Transport: transport, Jar: jar, Timeout: 60 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func (c *Client) Session() Session { return c.session }

func (c *Client) get(ctx context.Context, u *url.URL) (*goquery.Document, int, error) {
	if u.Scheme != c.base.Scheme || u.Host != c.base.Host || u.User != nil {
		return nil, 0, fmt.Errorf("refusing a request outside %s", Origin)
	}
	body, status, err := c.fetch(ctx, u)
	if err != nil {
		return nil, 0, err
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, 0, fmt.Errorf("parse HTML: %w", err)
	}
	return doc, status, nil
}

// fetch makes the single normal request, renews clearance once through the
// web view on a challenge, and retries the rejected request once.
func (c *Client) fetch(ctx context.Context, u *url.URL) ([]byte, int, error) {
	body, cookies, status, challenge, err := c.send(ctx, u)
	if challenge {
		if c.renewProtection == nil {
			return nil, 0, &DDoSGuardError{URL: u.String(), Browser: c.session.Browser}
		}
		if err := c.renew(ctx); err != nil {
			return nil, 0, &DDoSGuardError{URL: u.String(), Browser: c.session.Browser, Cause: err}
		}
		body, cookies, status, challenge, err = c.send(ctx, u)
		if challenge {
			return nil, 0, &DDoSGuardError{URL: u.String(), Browser: c.session.Browser, Cause: errors.New("the renewed DDoS-Guard cookies were rejected too")}
		}
	}
	if err != nil {
		return nil, 0, err
	}
	// Only anonymous anti-bot cookies are retained. Account/session cookies from
	// the public site never become part of the CLI's saved state.
	if status == http.StatusOK {
		c.session.Merge(cookies, time.Now())
	}
	return body, status, nil
}

// send makes exactly one HTTP request without retrying.
func (c *Client) send(ctx context.Context, u *url.URL) (body []byte, cookies []*http.Cookie, status int, challenge bool, err error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, 0, false, err
	}
	if c.requests >= requestBudget {
		return nil, nil, 0, false, fmt.Errorf("HTTP request budget of %d exhausted", requestBudget)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, 0, false, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("User-Agent", c.session.UserAgent)
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	c.requests++
	response, err := c.http.Do(req)
	if err != nil {
		return nil, nil, 0, false, fmt.Errorf("fetch %s: %w", u.Path, err)
	}
	defer response.Body.Close()
	cookies = response.Cookies()
	status = response.StatusCode
	if status == http.StatusForbidden {
		return nil, cookies, status, true, nil
	}
	body, err = io.ReadAll(io.LimitReader(response.Body, maxPageBytes+1))
	if err != nil {
		return nil, cookies, status, false, fmt.Errorf("read %s: %w", u.Path, err)
	}
	if len(body) > maxPageBytes {
		return nil, cookies, status, false, fmt.Errorf("page exceeds %d bytes", maxPageBytes)
	}
	lower := bytes.ToLower(body)
	if bytes.Contains(lower, []byte("<title>ddos-guard")) || bytes.Contains(lower, []byte("data-ddg-origin=")) {
		return body, cookies, status, true, nil
	}
	if status >= 300 && status < 400 {
		return body, cookies, status, false, fmt.Errorf("HTTP %d redirect from %s; redirect not followed", status, u.Path)
	}
	if status != http.StatusOK && status != http.StatusNotFound {
		return body, cookies, status, false, fmt.Errorf("HTTP %d from %s", status, u.Path)
	}
	return body, cookies, status, false, nil
}

// renew replaces the anonymous cookie set once per client with the full set
// received by the hidden system web view.
func (c *Client) renew(ctx context.Context) error {
	c.renewMu.Lock()
	defer c.renewMu.Unlock()
	if c.renewProtection == nil {
		return errors.New("DDoS-Guard renewal is not available")
	}
	if c.renewed {
		return errors.New("the renewed DDoS-Guard cookies were rejected too")
	}
	c.renewed = true
	fresh, err := c.renewProtection(ctx)
	if err != nil {
		return fmt.Errorf("renew DDoS-Guard clearance: %w", err)
	}
	stored, picked, err := freshCookieSet(fresh, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("renew DDoS-Guard clearance: %w", err)
	}
	jar, err := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	if err != nil {
		return fmt.Errorf("create cookie jar: %w", err)
	}
	jar.SetCookies(c.base, picked)
	c.http.Jar = jar
	c.session.Cookies = stored
	return nil
}

// Probe verifies saved clearance with one homepage request, renewing and
// retrying once if DDoS-Guard challenges it.
func (c *Client) Probe(ctx context.Context) error {
	_, status, err := c.get(ctx, c.base.ResolveReference(&url.URL{Path: "/"}))
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("homepage returned HTTP %d", status)
	}
	return nil
}

type SearchOptions struct {
	Query          string
	Page           int
	Limit          int
	IncludeFilters bool
	Filters        url.Values
	Sort           Sort
}

var filterKeyPattern = regexp.MustCompile(`^(?:field[1-9][0-9]*\[\]|(?:field[1-9][0-9]*|price)\[(?:from|to)\]|category_id|in_stock)$`)
var bareFieldPattern = regexp.MustCompile(`^field[1-9][0-9]*$`)

func ParseFilters(raw []string) (url.Values, error) {
	values := url.Values{}
	for _, entry := range raw {
		key, value, ok := strings.Cut(entry, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if bareFieldPattern.MatchString(key) {
			key += "[]"
		}
		if !ok || !filterKeyPattern.MatchString(key) || value == "" {
			return nil, fmt.Errorf("invalid filter %q: use a key and value returned by search --include-filters (for example field79[]=Terminus)", entry)
		}
		if !strings.HasSuffix(key, "[]") && values.Has(key) {
			return nil, fmt.Errorf("filter %q may only be supplied once", key)
		}
		if key == "category_id" && !productIDPattern.MatchString(value) {
			return nil, fmt.Errorf("invalid category_id %q: expected a positive integer", value)
		}
		if key == "in_stock" && value != "0" && value != "1" {
			return nil, fmt.Errorf("invalid in_stock %q: expected 0 or 1", value)
		}
		if strings.HasSuffix(key, "[from]") || strings.HasSuffix(key, "[to]") {
			n := number(value)
			if n == nil || *n < 0 {
				return nil, fmt.Errorf("invalid range value %q for %s: expected a nonnegative number", value, key)
			}
			value = strconv.FormatFloat(*n, 'f', -1, 64)
		}
		if !slices.Contains(values[key], value) {
			values.Add(key, value)
		}
	}
	for key, valuesForKey := range values {
		if stem, ok := strings.CutSuffix(key, "[from]"); ok {
			if max := number(values.Get(stem + "[to]")); max != nil && *number(valuesForKey[0]) > *max {
				return nil, fmt.Errorf("invalid %s range: from %s exceeds to %s", stem, valuesForKey[0], values.Get(stem+"[to]"))
			}
		}
	}
	return values, nil
}

func (o SearchOptions) target(base *url.URL) (*url.URL, error) {
	if strings.TrimSpace(o.Query) == "" {
		return nil, fmt.Errorf("query %q must not be empty", o.Query)
	}
	if o.Page < 1 {
		return nil, fmt.Errorf("page %d must be at least 1", o.Page)
	}
	if o.Limit < 0 {
		return nil, fmt.Errorf("limit %d must not be negative", o.Limit)
	}
	var raw []string
	for k, vs := range o.Filters {
		for _, v := range vs {
			raw = append(raw, k+"="+v)
		}
	}
	values, err := ParseFilters(raw)
	if err != nil {
		return nil, err
	}
	values.Set("q", strings.TrimSpace(o.Query))
	values.Set("noredirect", "1")
	if o.Page > 1 {
		values.Set("page", strconv.Itoa(o.Page-1))
	}
	if o.Sort.value != "" {
		values.Set("sort", o.Sort.String())
	}
	return base.ResolveReference(&url.URL{Path: "/catalog/search", RawQuery: values.Encode()}), nil
}

func (c *Client) Search(ctx context.Context, o SearchOptions) (*SearchResult, error) {
	u, err := o.target(c.base)
	if err != nil {
		return nil, err
	}
	doc, status, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}
	result, err := parseSearch(doc, u, o, status)
	if err != nil {
		return nil, fmt.Errorf("parse search: %w", err)
	}
	result.Metadata = metadata(doc, u, c.requests)
	if o.Limit > 0 && o.Limit < len(result.Results) {
		result.Results = result.Results[:o.Limit]
		result.Count = len(result.Results)
		result.Warnings = append(result.Warnings, "--limit trims this server page; next_page skips the omitted products too")
	}
	return result, nil
}

func (c *Client) Details(ctx context.Context, rawID string) (*DetailResult, error) {
	id, err := productID(rawID)
	if err != nil {
		return nil, err
	}
	u := c.base.ResolveReference(&url.URL{Path: "/products/" + id})
	doc, status, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("product %s returned HTTP %d", id, status)
	}
	result, err := parseDetails(doc, u, id)
	if err != nil {
		return nil, fmt.Errorf("parse product %s: %w", id, err)
	}
	result.Metadata = metadata(doc, u, c.requests)
	if len(result.Characteristics) == 0 {
		result.Warnings = append(result.Warnings, "No characteristics published in the recognized product section")
	}
	return result, nil
}

func metadata(doc *goquery.Document, u *url.URL, requests int) Metadata {
	location := textOf(doc.Find(".selected-city").First())
	return Metadata{SourceURL: u.String(), FetchedAt: time.Now().UTC(), HTTPRequests: requests, Location: location}
}
