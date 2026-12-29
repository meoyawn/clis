package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/meoyawn/clis/ardia"
	"github.com/steipete/sweetcookie"
)

type session struct {
	LIAT       string        `json:"li_at"`
	JSessionID string        `json:"jsessionid"`
	Source     string        `json:"source"`
	Profile    string        `json:"profile,omitempty"`
	ImportedAt time.Time     `json:"imported_at"`
	ExpiresAt  *time.Time    `json:"expires_at,omitempty"`
	Cookies    []savedCookie `json:"cookies,omitempty"`
}

type authStatus struct {
	Authenticated bool       `json:"authenticated"`
	Source        string     `json:"source,omitempty"`
	Profile       string     `json:"profile,omitempty"`
	ImportedAt    *time.Time `json:"imported_at,omitempty"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	Reason        string     `json:"reason,omitempty"`
	Verified      *bool      `json:"verified,omitempty"`
	CheckedAt     *time.Time `json:"checked_at,omitempty"`
	HTTPRequests  int        `json:"http_requests,omitempty"`
	CookieUpdates []string   `json:"cookie_updates,omitempty"`
	Warnings      []string   `json:"warnings,omitempty"`
}

func (s session) usesArdiaBrowser() bool { return s.Source == string(ardia.Browser) }

func (s session) validateCookieState() error {
	for _, c := range []*http.Cookie{{Name: "li_at", Value: s.LIAT}, {Name: "JSESSIONID", Value: s.JSessionID}} {
		if c.Value == "" || c.Valid() != nil {
			return fmt.Errorf("missing or invalid %s cookie; run linkedin auth login", c.Name)
		}
	}
	if len(s.Cookies) > 0 {
		haveLiat, haveJS := false, false
		for _, c := range s.Cookies {
			if !c.valid() {
				return fmt.Errorf("saved cookies contain an invalid cookie; run linkedin auth login")
			}
			switch c.Name {
			case "li_at":
				if c.Value != s.LIAT {
					return fmt.Errorf("saved li_at cookie does not match the session; run linkedin auth login")
				}
				haveLiat = true
			case "JSESSIONID":
				if strings.Trim(c.Value, `"`) != s.JSessionID {
					return fmt.Errorf("saved JSESSIONID cookie does not match the session; run linkedin auth login")
				}
				haveJS = true
			}
		}
		if !haveLiat || !haveJS {
			return fmt.Errorf("saved cookies are missing li_at or JSESSIONID; run linkedin auth login")
		}
	}
	return nil
}

func (s session) validate() error {
	if err := s.validateCookieState(); err != nil {
		return err
	}
	if s.ExpiresAt != nil && !s.ExpiresAt.After(time.Now()) {
		return fmt.Errorf("saved cookies expired at %s; run linkedin auth login", s.ExpiresAt.Format(time.RFC3339))
	}
	return nil
}

func (s session) status() authStatus {
	status := authStatus{Source: s.Source, Profile: s.Profile, ImportedAt: &s.ImportedAt, ExpiresAt: s.ExpiresAt}
	if err := s.validate(); err != nil {
		status.Reason = err.Error()
	} else {
		status.Authenticated = true
	}
	return status
}

// verifyOnline checks the session with one read-only LinkedIn API GET. For
// saved-snapshot sessions, cookie names updated by the response are reported;
// Ardia-backed sessions use the live browser jar, so values are never copied.
func (c *linkedinClient) verifyOnline(ctx context.Context) (authStatus, error) {
	now := time.Now().UTC()
	var payload json.RawMessage
	err := c.getJSON(ctx, "/voyager/api/me", &payload)
	latest := c.session.status()
	latest.CheckedAt = &now
	latest.HTTPRequests = c.requests
	if len(c.lastCookieUpdates) > 0 {
		latest.CookieUpdates = append([]string(nil), c.lastCookieUpdates...)
	}
	if err != nil {
		verified := false
		latest.Verified = &verified
		latest.Warnings = append(latest.Warnings, "Online LinkedIn check failed; see stderr")
		return latest, err
	}
	verified := true
	latest.Verified = &verified
	if c.browserBacked {
		if !latest.Authenticated {
			latest.Warnings = append(latest.Warnings, "saved local cookie snapshot expired; verified with the live Ardia browser session")
		}
		latest.Authenticated = true
		latest.Reason = ""
	} else if !latest.Authenticated {
		return latest, fmt.Errorf("saved cookies are no longer valid after the online check; run linkedin auth login")
	}
	return latest, nil
}

type authStore struct{ dir string }

func (s authStore) path() string { return filepath.Join(s.dir, "cookies.json") }

func (s authStore) read() (session, error) {
	f, err := os.Open(s.path())
	if err != nil {
		return session{}, err
	}
	defer f.Close()
	var result session
	if err := json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&result); err != nil {
		return session{}, fmt.Errorf("invalid saved cookie file; run linkedin auth login")
	}
	return result, nil
}

func (s authStore) load() (session, error) {
	result, err := s.read()
	if errors.Is(err, os.ErrNotExist) {
		return session{}, fmt.Errorf("no saved cookies; run linkedin auth login")
	}
	if err != nil {
		return session{}, fmt.Errorf("load saved cookies: %w", err)
	}
	if err := result.validate(); err != nil {
		if !result.usesArdiaBrowser() || result.validateCookieState() != nil {
			return session{}, err
		}
	}
	return result, nil
}

func (s authStore) save(value session) error {
	if err := value.validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return fmt.Errorf("create cookie directory: %w", err)
	}
	if err := os.Chmod(s.dir, 0700); err != nil {
		return fmt.Errorf("protect cookie directory: %w", err)
	}
	f, err := os.CreateTemp(s.dir, ".cookies-*")
	if err != nil {
		return fmt.Errorf("create cookie file: %w", err)
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := json.NewEncoder(f).Encode(value); err != nil {
		return fmt.Errorf("save cookies: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close cookie file: %w", err)
	}
	if err := os.Rename(f.Name(), s.path()); err != nil {
		return fmt.Errorf("replace cookie file: %w", err)
	}
	return nil
}

func importSession(ctx context.Context, browsers []sweetcookie.Browser, profile, file string) (session, []string, error) {
	if file != "" {
		browsers = []sweetcookie.Browser{sweetcookie.BrowserInline}
	}
	var warnings []string
	for _, browser := range browsers {
		if err := ctx.Err(); err != nil {
			return session{}, warnings, err
		}
		result, err := ardia.Get(ctx, sweetcookie.Options{
			URL:      "https://www.linkedin.com/voyager/api/graphql",
			Browsers: []sweetcookie.Browser{browser},
			Profiles: map[sweetcookie.Browser]string{browser: profile},
			Inline:   sweetcookie.InlineCookies{File: file}, Mode: sweetcookie.ModeMerge,
			Timeout: 5 * time.Second,
		})
		warnings = append(warnings, result.Warnings...)
		if err != nil && browser == ardia.Browser && len(browsers) > 1 {
			// In auto mode an unavailable Ardia is a warning, as sweetcookie
			// reports its own unavailable browsers.
			warnings = append(warnings, err.Error())
			continue
		}
		if err != nil {
			return session{}, warnings, fmt.Errorf("read LinkedIn cookies with SweetCookie: %w", err)
		}
		// Never combine authentication cookies from different profiles/containers.
		type sourceKey struct {
			source    sweetcookie.Source
			container int
		}
		groups := make(map[sourceKey]*session)
		var order []sourceKey
		now := time.Now()
		for _, cookie := range result.Cookies {
			key := sourceKey{source: cookie.Source, container: cookie.Container.ID}
			s := groups[key]
			if s == nil {
				// The requested browser, not cookie.Source.Browser: Ardia is read as Chromium.
				s = &session{Source: string(browser), Profile: cookie.Source.Profile, ImportedAt: now.UTC()}
				groups[key] = s
				order = append(order, key)
			}
			if cookie.Expires != nil && !cookie.Expires.After(now) {
				continue
			}
			s.addImportedCookie(savedCookie{
				Name: cookie.Name, Value: cookie.Value, Domain: cookie.Domain, Path: cookie.Path,
				Secure: cookie.Secure, HTTPOnly: cookie.HTTPOnly, SameSite: string(cookie.SameSite), Expires: cookie.Expires,
			})
		}
		for _, key := range order {
			s := groups[key]
			s.recomputeExpiry()
			if s.validate() == nil {
				return *s, warnings, nil
			}
		}
	}
	return session{}, warnings, fmt.Errorf("no usable LinkedIn session found: li_at and JSESSIONID must come from the same profile; sign in at linkedin.com, then run linkedin auth login --browser <browser> [--profile <profile>]")
}
