package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"
)

const siteOrigin = "https://planetazdorovo.ru"
const defaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/148.0.0.0 Safari/537.36"
const maxPageBytes = 16 << 20
const requestBudget = 2

var errBrowserCheck = errors.New("site verification failed")

// browserCheckError carries import guidance for the saved browser, or the
// legacy default when cookies did not come from a managed auth store.
type browserCheckError struct {
	browser string
	cause   error
}

func (e *browserCheckError) Error() string {
	browser := e.browser
	if browser == "" {
		browser = "<browser>"
	}
	message := fmt.Sprintf("site verification failed; run planeta-zdorovo auth import --browser %s, then retry the command", browser)
	if e.cause != nil {
		return message + "; " + e.cause.Error()
	}
	return message
}

func (e *browserCheckError) Is(target error) bool { return target == errBrowserCheck }
func (e *browserCheckError) Unwrap() error        { return e.cause }

var citySlug = regexp.MustCompile("^[a-z0-9]+(?:-[a-z0-9]+)*$")
var validID = regexp.MustCompile("^-?[1-9][0-9]*$")

type client struct {
	http            *http.Client
	base            *url.URL
	userAgent       string
	requests        int
	budgetUsed      int
	browser         string
	saveCookies     func([]*http.Cookie) error
	renewProtection func(context.Context) ([]*http.Cookie, error)
	renewMu         sync.Mutex
	renewed         bool
}

// Each client belongs to one invocation: optional city selection and one data page.
// Redirects and automatic pagination are disabled; only a Qrator challenge
// gets one clearance renewal and one retry.
func newClient(origin, userAgent string, cookies []*http.Cookie) (*client, error) {
	base, err := url.Parse(origin)
	if err != nil || base.Host == "" || (base.Scheme != "https" && base.Scheme != "http") || base.User != nil {
		return nil, fmt.Errorf("invalid origin %q: expected an HTTP(S) origin", origin)
	}
	if userAgent == "" || strings.ContainsAny(userAgent, "\r\n") {
		return nil, fmt.Errorf("user-agent must be nonempty and contain no newlines")
	}
	jar, err := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	if err != nil {
		return nil, fmt.Errorf("create cookie jar: %w", err)
	}
	jar.SetCookies(base, cookies)
	defaultTransport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("default HTTP transport has type %T; expected *http.Transport", http.DefaultTransport)
	}
	transport := defaultTransport.Clone()
	transport.ResponseHeaderTimeout = 30 * time.Second
	// Prevent net/http's transparent retry on a failed reused connection.
	transport.DisableKeepAlives = true
	transport.ForceAttemptHTTP2 = false
	return &client{
		base: base, userAgent: userAgent,
		http: &http.Client{
			Transport: transport, Jar: jar, Timeout: 45 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func isAnonymousCookie(name string) bool {
	switch name {
	case "qrator_jsid", "qrator_jsid2", "city_id", "city_code", "region_id":
		return true
	}
	return false
}

// Optional legacy header-file support. Normal use is auth import.
func readCookies(path string) (result []*http.Cookie, err error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path) // #nosec G304 G703 -- The CLI explicitly accepts a user-selected local cookie file.
	if err != nil {
		return nil, fmt.Errorf("open cookie file %q: %w", path, err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close cookie file %q: %w", path, closeErr))
		}
	}()
	data, err := io.ReadAll(io.LimitReader(f, (64<<10)+1))
	if err != nil {
		return nil, fmt.Errorf("read cookie file %q: %w", path, err)
	}
	if len(data) > 64<<10 {
		return nil, fmt.Errorf("cookie file %q exceeds 64 KiB", path)
	}
	header := strings.TrimSpace(string(data))
	if len(header) >= 7 && strings.EqualFold(header[:7], "Cookie:") {
		header = strings.TrimSpace(header[7:])
	}
	if header == "" || strings.ContainsAny(header, "\r\n") {
		return nil, fmt.Errorf("cookie file %q must contain one nonempty Cookie header line", path)
	}
	cookies, err := http.ParseCookie(header)
	if err != nil {
		return nil, fmt.Errorf("cookie file %q contains an invalid Cookie header", path)
	}
	var anonymous []*http.Cookie
	for _, cookie := range cookies {
		if isAnonymousCookie(cookie.Name) {
			cookie.Path = "/"
			anonymous = append(anonymous, cookie)
		}
	}
	if len(anonymous) == 0 {
		return nil, fmt.Errorf("cookie file %q contains no supported anonymous Qrator or city cookies", path)
	}
	return anonymous, nil
}

func (c *client) selectCity(ctx context.Context, city string) error {
	if !citySlug.MatchString(city) {
		return fmt.Errorf("invalid city %q: expected a lowercase city URL slug", city)
	}
	// Reuse the site's saved city selection only when all region cookies are
	// present. A matching slug alone cannot establish the numeric city/region
	// used by the catalog for prices and stock.
	selected := c.cookieValue("city_code") == city
	for _, name := range []string{"city_id", "region_id"} {
		id, err := strconv.ParseUint(c.cookieValue(name), 10, 64)
		if err != nil || id == 0 {
			selected = false
		}
	}
	if selected {
		return nil
	}
	u := c.base.ResolveReference(&url.URL{Path: "/" + city + "/"})
	if _, err := c.get(ctx, u); err != nil {
		return fmt.Errorf("select city %q: %w", city, err)
	}
	return c.verifyCity(city)
}

func (c *client) verifyCity(city string) error {
	if got := c.cookieValue("city_code"); got != city {
		return fmt.Errorf("site selected city %q instead of requested city %q", got, city)
	}
	return nil
}

func (c *client) Search(ctx context.Context, query, city string, number int) (*searchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("query %q must not be empty", query)
	}
	if number < 1 {
		return nil, fmt.Errorf("page %d must be at least 1", number)
	}
	if err := c.selectCity(ctx, city); err != nil {
		return nil, err
	}
	u := c.searchURL(query, number)
	body, err := c.get(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("fetch search page %d: %w", number, err)
	}
	if err := c.verifyCity(city); err != nil {
		return nil, err
	}
	page, err := parseSearchPage(body, u, city)
	if err != nil {
		return nil, fmt.Errorf("parse search page %d: %w", number, err)
	}
	if number > page.totalPages {
		return nil, fmt.Errorf("page %d exceeds available pages (%d)", number, page.totalPages)
	}
	if page.currentPage != 0 && page.currentPage != number {
		return nil, fmt.Errorf("requested page %d but site returned page %d", number, page.currentPage)
	}
	result := &searchResult{
		Query: query, City: city, SourceURL: u.String(), FetchedAt: time.Now().UTC(), HTTPRequests: c.requests,
		Total: page.total, Count: len(page.products), Page: number, TotalPages: page.totalPages,
		HasMore: number < page.totalPages, Results: page.products,
	}
	if result.HasMore {
		next := number + 1
		result.NextPage, result.NextURL = &next, c.searchURL(query, next).String()
	}
	return result, nil
}

func (c *client) searchURL(query string, page int) *url.URL {
	values := url.Values{"q": {query}}
	if page > 1 {
		values.Set("PAGEN_1", strconv.Itoa(page))
	}
	return c.base.ResolveReference(&url.URL{Path: "/search/", RawQuery: values.Encode()})
}

func (c *client) Detail(ctx context.Context, id, city, sourceURL string) (*detailResult, error) {
	u, err := validateProductURL(sourceURL, c.base, city, id)
	if err != nil {
		return nil, err
	}
	if err := c.selectCity(ctx, city); err != nil {
		return nil, err
	}
	body, err := c.get(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("fetch product %s: %w", id, err)
	}
	if err := c.verifyCity(city); err != nil {
		return nil, err
	}
	result, err := parseDetailPage(body, u, city, id)
	if err != nil {
		return nil, fmt.Errorf("parse product %s: %w", id, err)
	}
	result.HTTPRequests = c.requests
	result.FetchedAt = time.Now().UTC()
	return result, nil
}

func validateProductURL(raw string, base *url.URL, city, id string) (*url.URL, error) {
	if !validID.MatchString(id) {
		return nil, fmt.Errorf("invalid product id %q: expected a numeric catalog ID", id)
	}
	if !citySlug.MatchString(city) {
		return nil, fmt.Errorf("invalid city %q: expected a lowercase city URL slug", city)
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Scheme != base.Scheme || u.Host != base.Host || !strings.HasPrefix(u.Path, "/"+city+"/catalog/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("product URL must be a canonical %s/%s/catalog/ URL for id %s", base, city, id)
	}
	match := productID.FindStringSubmatch(u.Path)
	if len(match) != 2 || match[1] != id {
		return nil, fmt.Errorf("product URL does not match requested id %s", id)
	}
	return u, nil
}

func (c *client) cookieValue(name string) string {
	for _, cookie := range c.http.Jar.Cookies(c.base) {
		if cookie.Name == name {
			return cookie.Value
		}
	}
	return ""
}

func (c *client) get(ctx context.Context, target *url.URL) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.budgetUsed >= requestBudget {
		return nil, fmt.Errorf("HTTP request budget of %d exhausted", requestBudget)
	}
	if target.Scheme != c.base.Scheme || target.Host != c.base.Host {
		return nil, fmt.Errorf("refusing request outside the catalog origin")
	}
	c.budgetUsed++
	body, cookies, challenge, err := c.send(ctx, target)
	if !challenge {
		if err != nil {
			return nil, err
		}
		if c.saveCookies != nil {
			if err := c.saveCookies(cookies); err != nil {
				return nil, err
			}
		}
		return body, nil
	}
	if c.renewProtection == nil {
		return nil, &browserCheckError{browser: c.browser}
	}
	if err := c.renew(ctx); err != nil {
		return nil, &browserCheckError{browser: c.browser, cause: err}
	}
	body, cookies, challenge, err = c.send(ctx, target)
	if challenge {
		return nil, &browserCheckError{browser: c.browser, cause: errors.New("the renewed site-verification cookie was rejected too")}
	}
	if err != nil {
		return nil, err
	}
	if c.saveCookies != nil {
		if err := c.saveCookies(cookies); err != nil {
			return nil, err
		}
	}
	return body, nil
}

// send makes one HTTP request without retrying. The retry after renewal is
// issued by get, which keeps the whole-command request budget separate from
// the actual request count reported in JSON.
func (c *client) send(ctx context.Context, target *url.URL) (body []byte, cookies []*http.Cookie, challenge bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil) // #nosec G704 -- Scheme and host match the configured catalog origin in get.
	if err != nil {
		return nil, nil, false, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9,en;q=0.5")
	c.requests++
	resp, err := c.http.Do(req) // #nosec G704 -- The origin is validated by the caller and the client rejects redirects.
	if err != nil {
		return nil, nil, false, fmt.Errorf("HTTP request: %w", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxPageBytes+1))
	cookies = resp.Cookies()
	closeErr := resp.Body.Close()
	if closeErr != nil {
		closeErr = fmt.Errorf("close response: %w", closeErr)
	}
	if strings.Contains(strings.ToLower(string(body)), "/__qrator/") {
		return nil, cookies, true, nil
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		e := fmt.Errorf("HTTP %d redirect from %s; redirects are disabled to keep the request count fixed; repeat search to refresh product URLs", resp.StatusCode, target.Path)
		return nil, cookies, false, errors.Join(e, closeErr)
	}
	if resp.StatusCode != http.StatusOK {
		e := fmt.Errorf("HTTP %d from %s (no automatic retries)", resp.StatusCode, target.Path)
		return nil, cookies, false, errors.Join(e, closeErr)
	}
	if readErr != nil {
		return nil, cookies, false, errors.Join(fmt.Errorf("read response: %w", readErr), closeErr)
	}
	if closeErr != nil {
		return nil, cookies, false, closeErr
	}
	if len(body) > maxPageBytes {
		return nil, cookies, false, fmt.Errorf("page exceeds %d bytes", maxPageBytes)
	}
	return body, cookies, false, nil
}

// renew replaces the rejected clearance once per client. Fresh cookies come
// from a hidden system web view's own session; values rotated by the server on
// later responses stay in the invocation's cookie jar and are saved by
// saveCookies.
func (c *client) renew(ctx context.Context) error {
	c.renewMu.Lock()
	defer c.renewMu.Unlock()
	if c.renewProtection == nil {
		return errors.New("site-verification renewal is not available")
	}
	if c.renewed {
		return errors.New("the renewed site-verification cookie was rejected too")
	}
	c.renewed = true
	fresh, err := c.renewProtection(ctx)
	if err != nil {
		return fmt.Errorf("renew site-verification cookie: %w", err)
	}
	if len(fresh) == 0 {
		return errors.New("renew site-verification cookie: the web view received no fresh clearance cookie")
	}
	if err := c.replaceProtectionCookies(fresh); err != nil {
		return fmt.Errorf("apply renewed site-verification cookie: %w", err)
	}
	return nil
}

func (c *client) replaceProtectionCookies(fresh []*http.Cookie) error {
	jar, err := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	if err != nil {
		return fmt.Errorf("create cookie jar: %w", err)
	}
	freshNames := make(map[string]bool, len(fresh))
	for _, cookie := range fresh {
		if cookie != nil {
			freshNames[cookie.Name] = true
		}
	}
	var kept []*http.Cookie
	for _, cookie := range c.http.Jar.Cookies(c.base) {
		if isClearanceCookie(cookie.Name) && !freshNames[cookie.Name] {
			continue
		}
		kept = append(kept, &http.Cookie{Name: cookie.Name, Value: cookie.Value, Path: "/"}) // #nosec G124 -- Re-seeds the invocation-local jar for the configured catalog origin.
	}
	jar.SetCookies(c.base, kept)
	jar.SetCookies(c.base, fresh)
	c.http.Jar = jar
	return nil
}

func pageNumber(u *url.URL) int {
	value := u.Query().Get("PAGEN_1")
	if value == "" {
		return 1
	}
	number, err := strconv.Atoi(value)
	if err != nil {
		return 0
	}
	return number
}
