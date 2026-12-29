package cli

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// savedCookie is one browser cookie replayed for www.linkedin.com. Values are
// written only to the private 0600 auth file and are never printed.
type savedCookie struct {
	Name     string     `json:"name"`
	Value    string     `json:"value"`
	Domain   string     `json:"domain"`
	Path     string     `json:"path"`
	Secure   bool       `json:"secure,omitempty"`
	HTTPOnly bool       `json:"http_only,omitempty"`
	SameSite string     `json:"same_site,omitempty"`
	Expires  *time.Time `json:"expires_at,omitempty"`
}

func normalizeCookieDomain(domain string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(domain), "."))
}

func validLinkedinCookieDomain(domain string) bool {
	d := normalizeCookieDomain(domain)
	return d == "linkedin.com" || d == "www.linkedin.com"
}

func validCookieValue(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b < 0x20 || b == 0x7f || b == ';' {
			return false
		}
	}
	return true
}

func (c savedCookie) valid() bool {
	if c.Name == "" || strings.ContainsAny(c.Name, "\r\n;= ") {
		return false
	}
	if !validLinkedinCookieDomain(c.Domain) || !validCookieValue(c.Value) {
		return false
	}
	return strings.HasPrefix(c.Path, "/")
}

func cookieDomainMatches(host, domain string) bool {
	host = strings.ToLower(host)
	d := normalizeCookieDomain(domain)
	if d == "" {
		return false
	}
	return host == d || strings.HasSuffix(host, "."+d)
}

func cookiePathMatches(reqPath, cookiePath string) bool {
	if cookiePath == "" {
		cookiePath = "/"
	}
	if reqPath == "" {
		reqPath = "/"
	}
	if !strings.HasPrefix(reqPath, cookiePath) {
		return false
	}
	return len(reqPath) == len(cookiePath) || strings.HasSuffix(cookiePath, "/") || reqPath[len(cookiePath)] == '/'
}

func sameCookie(a, b savedCookie) bool {
	if a.Name != b.Name || a.Value != b.Value || a.Domain != b.Domain || a.Path != b.Path || a.Secure != b.Secure || a.HTTPOnly != b.HTTPOnly || a.SameSite != b.SameSite {
		return false
	}
	if a.Expires == nil || b.Expires == nil {
		return a.Expires == nil && b.Expires == nil
	}
	return a.Expires.Equal(*b.Expires)
}

func sameSiteName(v http.SameSite) string {
	switch v {
	case http.SameSiteNoneMode:
		return "None"
	case http.SameSiteLaxMode:
		return "Lax"
	case http.SameSiteStrictMode:
		return "Strict"
	default:
		return ""
	}
}

func (s *session) recomputeExpiry() {
	var earliest *time.Time
	for _, c := range s.Cookies {
		if (c.Name != "li_at" && c.Name != "JSESSIONID") || c.Expires == nil {
			continue
		}
		exp := c.Expires.UTC()
		if earliest == nil || exp.Before(*earliest) {
			earliest = &exp
		}
	}
	s.ExpiresAt = earliest
}

func (s *session) addImportedCookie(c savedCookie) bool {
	if c.Path == "" {
		c.Path = "/"
	}
	if c.Domain == "" {
		c.Domain = "www.linkedin.com"
	}
	if c.Expires != nil {
		exp := c.Expires.UTC()
		c.Expires = &exp
	}
	if !c.valid() {
		return false
	}
	for i := range s.Cookies {
		if s.Cookies[i].Name == c.Name && normalizeCookieDomain(s.Cookies[i].Domain) == normalizeCookieDomain(c.Domain) && s.Cookies[i].Path == c.Path {
			s.Cookies[i] = c
			goto updateFields
		}
	}
	s.Cookies = append(s.Cookies, c)
updateFields:
	switch c.Name {
	case "li_at":
		s.LIAT = c.Value
	case "JSESSIONID":
		s.JSessionID = strings.Trim(c.Value, `"`)
	}
	return true
}

func (s *session) syncAuthCookies() {
	if len(s.Cookies) == 0 {
		return
	}
	var liat, js string
	haveLiat, haveJS := false, false
	for _, c := range s.Cookies {
		switch c.Name {
		case "li_at":
			liat, haveLiat = c.Value, true
		case "JSESSIONID":
			js, haveJS = strings.Trim(c.Value, `"`), true
		}
	}
	if haveLiat {
		s.LIAT = liat
	} else {
		s.LIAT = ""
	}
	if haveJS {
		s.JSessionID = js
	} else {
		s.JSessionID = ""
	}
}

// cookieList returns saved cookies, or synthesizes the legacy two-cookie set
// for auth files written before browser cookies were preserved.
func (s session) cookieList() []savedCookie {
	if len(s.Cookies) > 0 {
		return append([]savedCookie(nil), s.Cookies...)
	}
	return []savedCookie{
		{Name: "li_at", Value: s.LIAT, Domain: ".www.linkedin.com", Path: "/", Secure: true, HTTPOnly: true},
		{Name: "JSESSIONID", Value: `"` + s.JSessionID + `"`, Domain: ".www.linkedin.com", Path: "/", Secure: true},
	}
}

type cookiePair struct {
	name  string
	value string
}

func (s session) cookiePairs(target *url.URL) []cookiePair {
	host := strings.ToLower(target.Hostname())
	path := target.Path
	if path == "" {
		path = "/"
	}
	now := time.Now()
	pairs := make([]cookiePair, 0, len(s.Cookies)+2)
	seen := make(map[string]bool)
	for _, c := range s.cookieList() {
		if !c.valid() || !cookieDomainMatches(host, c.Domain) || !cookiePathMatches(path, c.Path) {
			continue
		}
		if c.Secure && target.Scheme != "https" {
			continue
		}
		if c.Expires != nil && !c.Expires.After(now) {
			continue
		}
		if seen[c.Name] {
			continue
		}
		seen[c.Name] = true
		pairs = append(pairs, cookiePair{name: c.Name, value: c.Value})
	}
	return pairs
}

func formatCookiePairs(pairs []cookiePair) string {
	parts := make([]string, len(pairs))
	for i, pair := range pairs {
		parts[i] = pair.name + "=" + pair.value
	}
	return strings.Join(parts, "; ")
}

func (s session) cookieHeader(target *url.URL) string {
	return formatCookiePairs(s.cookiePairs(target))
}

// mergeResponseCookies applies Set-Cookie rotations from saved-snapshot
// requests and persists them through the auth store when present on the client.
// Ardia-backed requests run in the live browser, which owns cookie rotations
// and does not expose Set-Cookie headers to page JavaScript.
func (c *linkedinClient) mergeResponseCookies(resp *http.Response) error {
	if c.browserBacked {
		return nil
	}
	parsed := resp.Cookies()
	if len(parsed) == 0 {
		return nil
	}
	host := "www.linkedin.com"
	if resp.Request != nil && resp.Request.URL != nil && resp.Request.URL.Hostname() != "" {
		host = strings.ToLower(resp.Request.URL.Hostname())
	}
	updated := c.session
	updated.Cookies = c.session.cookieList()
	changed := false
	changedNames := map[string]bool{}
	now := time.Now()
	for _, hc := range parsed {
		domain := hc.Domain
		if domain == "" {
			domain = host
		}
		if !validLinkedinCookieDomain(domain) {
			continue
		}
		path := hc.Path
		if path == "" {
			path = "/"
		}
		expired := hc.MaxAge < 0 || (!hc.Expires.IsZero() && !hc.Expires.After(now))
		idx := -1
		for i, old := range updated.Cookies {
			if old.Name == hc.Name && old.Path == path && normalizeCookieDomain(old.Domain) == normalizeCookieDomain(domain) {
				idx = i
				break
			}
		}
		if expired {
			if idx >= 0 {
				updated.Cookies = append(updated.Cookies[:idx], updated.Cookies[idx+1:]...)
				changed = true
				changedNames[hc.Name] = true
			}
			continue
		}
		value := hc.Value
		if hc.Name == "JSESSIONID" {
			value = `"` + strings.Trim(value, `"`) + `"`
		}
		nc := savedCookie{Name: hc.Name, Value: value, Domain: domain, Path: path, Secure: hc.Secure, HTTPOnly: hc.HttpOnly, SameSite: sameSiteName(hc.SameSite)}
		if !hc.Expires.IsZero() {
			exp := hc.Expires.UTC()
			nc.Expires = &exp
		} else if hc.MaxAge > 0 {
			exp := now.Add(time.Duration(hc.MaxAge) * time.Second).UTC()
			nc.Expires = &exp
		}
		if !nc.valid() {
			continue
		}
		if idx >= 0 {
			if sameCookie(updated.Cookies[idx], nc) {
				continue
			}
			updated.Cookies[idx] = nc
			changed = true
			changedNames[hc.Name] = true
			continue
		}
		updated.Cookies = append(updated.Cookies, nc)
		changed = true
		changedNames[hc.Name] = true
	}
	if !changed {
		return nil
	}
	names := make([]string, 0, len(changedNames))
	for name := range changedNames {
		names = append(names, name)
	}
	sort.Strings(names)
	c.lastCookieUpdates = names
	updated.syncAuthCookies()
	if err := updated.validate(); err != nil {
		return fmt.Errorf("LinkedIn rotated its session cookies: %w", err)
	}
	updated.recomputeExpiry()
	if c.save != nil {
		if err := c.save(updated); err != nil {
			return fmt.Errorf("save rotated LinkedIn cookies: %w", err)
		}
	}
	c.session = updated
	return nil
}
