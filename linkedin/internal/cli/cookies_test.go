package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRequestUsesBrowserCookiesAndHeaders(t *testing.T) {
	s := session{
		LIAT: "token-value", JSessionID: "ajax:csrf",
		Cookies: []savedCookie{
			{Name: "li_at", Value: "token-value", Domain: ".www.linkedin.com", Path: "/", Secure: true, HTTPOnly: true},
			{Name: "JSESSIONID", Value: `"ajax:csrf"`, Domain: ".www.linkedin.com", Path: "/", Secure: true},
			{Name: "bcookie", Value: "browser-id", Domain: ".linkedin.com", Path: "/", Secure: true},
			{Name: "dfpfpt", Value: "device-fp", Domain: ".linkedin.com", Path: "/", Secure: true, HTTPOnly: true},
			{Name: "other", Value: "not-sent", Domain: "example.com", Path: "/"},
		},
	}
	var got *http.Request
	client := linkedinClient{session: s}
	client.http = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		got = r.Clone(context.Background())
		return jsonResponse([]byte(`{"ok":true}`)), nil
	})}
	var result map[string]any
	if err := client.getJSON(context.Background(), "/voyager/api/me", &result); err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("request was not sent")
	}
	if got.Header.Get("User-Agent") != browserUserAgent || got.Header.Get("Accept-Language") != browserAcceptLanguage ||
		got.Header.Get("Accept-Encoding") != browserAcceptEncoding || got.Header.Get("Sec-Fetch-Site") != "same-origin" ||
		got.Header.Get("Sec-Fetch-Mode") != "cors" || got.Header.Get("Sec-Fetch-Dest") != "empty" ||
		got.Header.Get("Referer") != browserPreloadReferer || got.Header.Get("Sec-Ch-Ua-Platform") != `"macOS"` ||
		got.Header.Get("Sec-Ch-Prefers-Color-Scheme") != "light" ||
		got.Header.Get("Sec-Ch-Ua") != `"Google Chrome";v="159", "Not/A)Brand";v="8", "Chromium";v="159"` ||
		got.Header.Get("Csrf-Token") != "ajax:csrf" || got.Header.Get("X-Restli-Protocol-Version") != "2.0.0" ||
		!strings.HasPrefix(got.Header.Get("X-Li-Page-Instance"), "urn:li:page:d_flagship3_preload;") ||
		got.Header.Get("X-Li-Track") == "" {
		t.Fatalf("request headers differ from browser shape: %#v", got.Header)
	}
	cookie := got.Header.Get("Cookie")
	for _, want := range []string{`li_at=token-value`, `JSESSIONID="ajax:csrf"`, "bcookie=browser-id", "dfpfpt=device-fp"} {
		if !strings.Contains(cookie, want) {
			t.Errorf("cookie header %q missing %q", cookie, want)
		}
	}
	if strings.Contains(cookie, "not-sent") || strings.Contains(cookie, "other=") {
		t.Errorf("cookie header leaked unrelated cookie: %q", cookie)
	}

	// HTML navigation uses document fetch metadata and keeps caller headers.
	client.lastRequestAt = time.Time{}
	client.http = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		got = r.Clone(context.Background())
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/html"}}, Body: http.NoBody}, nil
	})}
	resp, err := client.get(context.Background(), "/in/example-person/", http.Header{"Accept": {"text/html"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got.Header.Get("Sec-Fetch-Mode") != "navigate" || got.Header.Get("Sec-Fetch-Dest") != "document" ||
		got.Header.Get("Sec-Fetch-User") != "?1" || got.Header.Get("Upgrade-Insecure-Requests") != "1" ||
		got.Header.Get("Referer") != "" || got.Header.Get("Origin") != "" || got.Header.Get("Csrf-Token") != "" {
		t.Fatalf("document headers are not browser-like: %#v", got.Header)
	}

	// Mutating requests default Origin to LinkedIn while preserving caller headers.
	client.lastRequestAt = time.Time{}
	client.http = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		got = r.Clone(context.Background())
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: http.NoBody}, nil
	})}
	resp, err = client.request(context.Background(), http.MethodPost, "/voyager/api/example", strings.NewReader("{}"),
		http.Header{"Content-Type": {"application/json"}, "Referer": {"https://www.linkedin.com/in/example-person/"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got.Header.Get("Origin") != "https://www.linkedin.com" || got.Header.Get("Referer") != "https://www.linkedin.com/in/example-person/" {
		t.Fatalf("POST headers are not browser-like: %#v", got.Header)
	}
}

func TestResponseCookieRotationPersists(t *testing.T) {
	dir := t.TempDir()
	store := authStore{dir: dir}
	initial := session{
		LIAT: "token-1", JSessionID: "ajax:1", Source: "aria-test", ImportedAt: time.Now().UTC().Add(-time.Hour),
		Cookies: []savedCookie{
			{Name: "li_at", Value: "token-1", Domain: ".www.linkedin.com", Path: "/", Secure: true, HTTPOnly: true},
			{Name: "JSESSIONID", Value: `"ajax:1"`, Domain: ".www.linkedin.com", Path: "/", Secure: true},
			{Name: "bcookie", Value: "old-bc", Domain: ".linkedin.com", Path: "/", Secure: true},
			{Name: "dfpfpt", Value: "old-dfp", Domain: ".linkedin.com", Path: "/", Secure: true, HTTPOnly: true},
		},
	}
	if err := store.save(initial); err != nil {
		t.Fatal(err)
	}
	client := linkedinClient{session: initial, save: store.save}
	client.http = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp := jsonResponse([]byte(`{"data":{}}`))
		resp.Header = http.Header{"Set-Cookie": {
			"li_at=token-2; Domain=.www.linkedin.com; Path=/; Secure; HttpOnly; Max-Age=3600",
			`JSESSIONID="ajax:2"; Domain=.www.linkedin.com; Path=/; Secure`,
			"bcookie=new-bc; Domain=.linkedin.com; Path=/; Secure",
			"dfpfpt=gone; Domain=.linkedin.com; Path=/; Max-Age=0",
		}}
		return resp, nil
	})}
	var out map[string]any
	if err := client.getJSON(context.Background(), "/voyager/api/me", &out); err != nil {
		t.Fatal(err)
	}
	if client.session.LIAT != "token-2" || client.session.JSessionID != "ajax:2" {
		t.Fatalf("client session did not take rotated auth: %+v", client.session)
	}
	loaded, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.LIAT != "token-2" || loaded.JSessionID != "ajax:2" {
		t.Fatalf("saved session did not keep rotated auth: %+v", loaded)
	}
	if loaded.Source != "aria-test" || !loaded.ImportedAt.Equal(initial.ImportedAt) {
		t.Fatalf("rotation changed import metadata: %+v", loaded)
	}
	cookies := map[string]savedCookie{}
	for _, c := range loaded.Cookies {
		cookies[c.Name] = c
	}
	if cookies["li_at"].Value != "token-2" || cookies["JSESSIONID"].Value != `"ajax:2"` || cookies["bcookie"].Value != "new-bc" {
		t.Fatalf("rotated cookies were not saved: %+v", cookies)
	}
	if _, ok := cookies["dfpfpt"]; ok {
		t.Fatal("deleted cookie was retained")
	}
	info, err := os.Stat(store.path())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("rotated cookie file permissions = %o; want 600", info.Mode().Perm())
	}
}

func TestResponseCookieDeletionFailsClosed(t *testing.T) {
	store := authStore{dir: t.TempDir()}
	initial := session{
		LIAT: "token-1", JSessionID: "ajax:1", Source: "inline", ImportedAt: time.Now().UTC(),
		Cookies: []savedCookie{
			{Name: "li_at", Value: "token-1", Domain: ".www.linkedin.com", Path: "/", Secure: true, HTTPOnly: true},
			{Name: "JSESSIONID", Value: `"ajax:1"`, Domain: ".www.linkedin.com", Path: "/", Secure: true},
		},
	}
	if err := store.save(initial); err != nil {
		t.Fatal(err)
	}
	client := linkedinClient{session: initial, save: store.save}
	client.http = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp := jsonResponse([]byte(`{"data":{}}`))
		resp.Header = http.Header{"Set-Cookie": {"li_at=deleted; Domain=.www.linkedin.com; Path=/; Max-Age=0"}}
		return resp, nil
	})}
	var out map[string]any
	err := client.getJSON(context.Background(), "/voyager/api/me", &out)
	if err == nil || !strings.Contains(err.Error(), "rotated its session cookies") {
		t.Fatalf("expected rotated-cookie error, got %v", err)
	}
	loaded, loadErr := store.load()
	if loadErr != nil || loaded.LIAT != "token-1" {
		t.Fatalf("failed rotation overwrote the saved session: %+v, %v", loaded, loadErr)
	}
}

func TestLegacySessionStillReplaysBothCookies(t *testing.T) {
	s := session{LIAT: "legacy-token", JSessionID: "ajax:legacy"}
	target, err := url.Parse("https://www.linkedin.com/voyager/api/graphql")
	if err != nil {
		t.Fatal(err)
	}
	header := s.cookieHeader(target)
	if !strings.Contains(header, "li_at=legacy-token") || !strings.Contains(header, `JSESSIONID="ajax:legacy"`) {
		t.Fatalf("legacy cookie header = %q", header)
	}
	encoded, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var decoded session
	if err := json.Unmarshal(encoded, &decoded); err != nil || len(decoded.Cookies) != 0 {
		t.Fatalf("legacy session did not round-trip: %+v, %v", decoded, err)
	}
	if err := decoded.validate(); err != nil {
		t.Fatalf("legacy session rejected: %v", err)
	}
}
