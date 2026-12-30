package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/meoyawn/clis/ardia"
	"github.com/steipete/sweetcookie"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const BrowserUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36"

// ProtectionMargin treats a protection cookie expiring sooner as stale.
const ProtectionMargin = 30 * time.Second

type Session struct {
	UserAgent  string        `json:"user_agent"`
	ImportedAt time.Time     `json:"imported_at"`
	Profile    string        `json:"profile"`
	Cookies    []SavedCookie `json:"cookies"`
}
type SavedCookie struct {
	Name     string     `json:"name"`
	Value    string     `json:"value"`
	Domain   string     `json:"domain"`
	Path     string     `json:"path"`
	Expires  *time.Time `json:"expires,omitempty"`
	Secure   bool       `json:"secure"`
	HTTPOnly bool       `json:"http_only"`
}
type AuthStatus struct {
	Path        string   `json:"path"`
	Imported    bool     `json:"imported"`
	Profile     string   `json:"profile,omitempty"`
	CookieNames []string `json:"cookie_names"`
}

func SessionPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, Name, "session.json"), nil
}
func validCookie(c SavedCookie) bool {
	u, _ := url.Parse(Origin)
	root := strings.TrimPrefix(u.Hostname(), "www.")
	return slices.Contains(cookieNames, c.Name) && (strings.TrimPrefix(c.Domain, ".") == root || strings.TrimPrefix(c.Domain, ".") == u.Hostname()) && c.Path == "/" && c.Value != "" && (&http.Cookie{Name: c.Name, Value: c.Value}).Valid() == nil
}
func LoadSession(path string) (Session, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return Session{}, nil
	}
	if err != nil {
		return Session{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 128<<10 {
		return Session{}, fmt.Errorf("session file must be an owner-only regular file smaller than 128 KiB")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return Session{}, err
	}
	var s Session
	if err = json.Unmarshal(b, &s); err != nil {
		return Session{}, fmt.Errorf("decode saved session: %w", err)
	}
	if s.ImportedAt.IsZero() || s.UserAgent == "" || strings.ContainsAny(s.UserAgent, "\r\n") {
		return Session{}, fmt.Errorf("invalid saved session; run auth login")
	}
	for _, c := range s.Cookies {
		if !validCookie(c) {
			return Session{}, fmt.Errorf("saved session contains an unsupported cookie; run auth login")
		}
	}
	return s, nil
}
func SaveSession(path string, s Session) error {
	for _, c := range s.Cookies {
		if !validCookie(c) {
			return fmt.Errorf("refusing to save an unsupported cookie")
		}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("session directory must not be a symlink")
	}
	if err = os.Chmod(dir, 0700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".session-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(b)
	closeErr := f.Close()
	if err = errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func ImportSession(ctx context.Context, path, profile, ua string) (*AuthStatus, error) {
	if ua == "" {
		ua = BrowserUserAgent
	}
	if strings.ContainsAny(ua, "\r\n") {
		return nil, fmt.Errorf("user-agent must not contain newlines")
	}
	opts := sweetcookie.Options{URL: Origin + "/", Names: slices.Clone(cookieNames), Browsers: []sweetcookie.Browser{ardia.Browser}, Mode: sweetcookie.ModeFirst, Timeout: 30 * time.Second}
	if profile != "" {
		opts.Profiles = map[sweetcookie.Browser]string{ardia.Browser: profile}
	}
	r, err := ardia.Get(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("read Ardia cookies using sweetcookie: %w", err)
	}
	s := Session{UserAgent: ua, ImportedAt: time.Now().UTC(), Profile: profile}
	for _, c := range r.Cookies {
		saved := SavedCookie{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path, Expires: c.Expires, Secure: c.Secure, HTTPOnly: c.HTTPOnly}
		if saved.Path == "" {
			saved.Path = "/"
		}
		if validCookie(saved) && (saved.Expires == nil || saved.Expires.After(time.Now())) {
			s.Cookies = append(s.Cookies, saved)
		}
	}
	hasProtection := false
	for _, cookie := range s.Cookies {
		if strings.HasPrefix(cookie.Name, "qrator_") {
			hasProtection = true
		}
	}
	if !hasProtection && SessionCity(s).Slug == "" {
		return nil, fmt.Errorf("no usable catalog cookies found; open %s in Ardia, complete any check manually and select a city, then import the same profile", Origin)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = SaveSession(path, s); err != nil {
		return nil, err
	}
	return SessionStatus(path, s), nil
}

// SaveLogin stores the allow-listed cookies of a person's web view session,
// with the User-Agent of the engine that received them.
func SaveLogin(path, ua string, cookies []*http.Cookie) error {
	if ua == "" || strings.ContainsAny(ua, "\r\n") {
		return fmt.Errorf("the web view reported no usable user-agent")
	}
	s := Session{UserAgent: ua, ImportedAt: time.Now().UTC()}
	for _, c := range cookies {
		saved := SavedCookie{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path, Secure: c.Secure, HTTPOnly: c.HttpOnly}
		if saved.Path == "" {
			saved.Path = "/"
		}
		if !c.Expires.IsZero() {
			expires := c.Expires.UTC()
			saved.Expires = &expires
		}
		if validCookie(saved) {
			s.Cookies = append(s.Cookies, saved)
		}
	}
	if FreshProtection(s, 0) == "" {
		return fmt.Errorf("the window was closed before the site finished its check; the saved session is unchanged")
	}
	return SaveSession(path, s)
}

// RenewProtection replaces the session's Qrator cookies with those a browser
// engine received after passing the site's check, keeping the saved city and
// language cookies. It fails unless a fresh protection cookie results.
func RenewProtection(s Session, fresh []*http.Cookie, margin time.Duration) (Session, error) {
	now := time.Now().UTC()
	cookies := make([]SavedCookie, 0, len(s.Cookies)+len(fresh))
	for _, old := range s.Cookies {
		if !strings.HasPrefix(old.Name, "qrator_") {
			cookies = append(cookies, old)
		}
	}
	for _, c := range fresh {
		if c == nil || !strings.HasPrefix(c.Name, "qrator_") || c.MaxAge < 0 {
			continue
		}
		saved := SavedCookie{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path, Secure: c.Secure, HTTPOnly: c.HttpOnly}
		if saved.Path == "" {
			saved.Path = "/"
		}
		if c.MaxAge > 0 {
			expires := now.Add(time.Duration(c.MaxAge) * time.Second)
			saved.Expires = &expires
		} else if !c.Expires.IsZero() {
			expires := c.Expires.UTC()
			saved.Expires = &expires
		}
		if !validCookie(saved) || (saved.Expires != nil && !saved.Expires.After(now)) {
			continue
		}
		cookies = append(cookies, saved)
	}
	s.Cookies = cookies
	if FreshProtection(s, margin) == "" {
		return Session{}, fmt.Errorf("the web view received no fresh %s cookie", ProtectionCookie)
	}
	if s.UserAgent == "" {
		s.UserAgent = BrowserUserAgent
	}
	if s.ImportedAt.IsZero() {
		s.ImportedAt = now
	}
	return s, nil
}

// FreshProtection returns the value of a protection cookie that stays valid
// for at least margin, or "" when the session has none.
func FreshProtection(s Session, margin time.Duration) string {
	for _, c := range s.Cookies {
		if c.Name == ProtectionCookie && (c.Expires == nil || c.Expires.After(time.Now().Add(margin))) {
			return c.Value
		}
	}
	return ""
}
func SessionStatus(path string, s Session) *AuthStatus {
	r := &AuthStatus{Path: path, Imported: !s.ImportedAt.IsZero(), Profile: s.Profile, CookieNames: []string{}}
	for _, c := range s.Cookies {
		if c.Expires == nil || c.Expires.After(time.Now()) {
			r.CookieNames = append(r.CookieNames, c.Name)
		}
	}
	slices.Sort(r.CookieNames)
	r.CookieNames = slices.Compact(r.CookieNames)
	return r
}
