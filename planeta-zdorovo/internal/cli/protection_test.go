package cli

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVerifyClearanceUsesSavedCookiesAndKeepsCityCookies(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	imported := time.Now().Add(-time.Minute).UTC()
	future := time.Now().Add(time.Hour)
	store := authStore{Browser: "chrome", ImportedAt: imported, Cookies: []storedCookie{
		{Name: "qrator_jsid2", Value: "valid", Domain: "planetazdorovo.ru", Path: "/", Expires: &future},
		{Name: "city_id", Value: "37", Domain: "planetazdorovo.ru", Path: "/"},
		{Name: "city_code", Value: "preserved-city", Domain: "planetazdorovo.ru", Path: "/"},
		{Name: "region_id", Value: "16", Domain: "planetazdorovo.ru", Path: "/"},
	}}
	if err := atomicJSON(path, store); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/search/" {
			t.Errorf("unexpected status check path: %s", r.URL)
		}
		if _, ok := r.URL.Query()["q"]; !ok {
			t.Errorf("status check query missing: %s", r.URL)
		}
		if cookie, err := r.Cookie("qrator_jsid2"); err != nil || cookie.Value != "valid" {
			t.Errorf("status check did not use saved clearance: %v", err)
		}
		if cookie, err := r.Cookie("city_code"); err != nil || cookie.Value != "preserved-city" {
			t.Errorf("status check did not send saved city: %v", err)
		}
		http.SetCookie(w, &http.Cookie{Name: "qrator_jsid2", Value: "rotated", Path: "/", Expires: future}) // #nosec G124 -- Synthetic clearance renewal from the test server.
		http.SetCookie(w, &http.Cookie{Name: "city_code", Value: "server-default", Path: "/"})              // #nosec G124 -- Synthetic city cookie that status must not persist.
		writeTestResponse(t, w, "<html>ok</html>")
	})
	c.http.Jar.SetCookies(c.base, []*http.Cookie{
		{Name: "qrator_jsid2", Value: "valid", Path: "/", Expires: future}, // #nosec G124 -- Saved clearance seeded into the test client.
		{Name: "city_id", Value: "37", Path: "/"},                          // #nosec G124 -- Saved city seeded into the test client.
		{Name: "city_code", Value: "preserved-city", Path: "/"},            // #nosec G124 -- Saved city seeded into the test client.
		{Name: "region_id", Value: "16", Path: "/"},                        // #nosec G124 -- Saved region seeded into the test client.
	})
	session := &authSession{path: path, store: &store}
	result, err := verifyClearance(t.Context(), c, session, func(context.Context) ([]*http.Cookie, error) {
		t.Error("valid clearance started web view renewal")
		return nil, errors.New("unexpected web view")
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Verified || result.CheckedAt == nil || result.HTTPRequests != 1 || requests.Load() != 1 {
		t.Fatalf("unexpected status result: %+v requests=%d", result, requests.Load())
	}
	updated, err := loadAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Cookies) != 4 || !updated.ImportedAt.Equal(imported) {
		t.Fatalf("unexpected stored cookie set after status: %+v", updated.Cookies)
	}
	if got, ok := findStoredCookie(updated.Cookies, "qrator_jsid2"); !ok || got.Value != "rotated" {
		t.Fatalf("renewed clearance was not saved: %+v", got)
	}
	if got, ok := findStoredCookie(updated.Cookies, "city_code"); !ok || got.Value != "preserved-city" {
		t.Fatalf("status overwrote the saved city cookie: %+v", got)
	}
}

func TestVerifyClearanceRenewsThroughWebviewOnce(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	past := time.Now().Add(-time.Hour)
	imported := time.Now().Add(-time.Minute).UTC()
	store := authStore{Browser: "chrome", ImportedAt: imported, Cookies: []storedCookie{
		{Name: "qrator_jsid2", Value: "stale", Domain: "planetazdorovo.ru", Path: "/", Expires: &past},
		{Name: "city_code", Value: "preserved-city", Domain: "planetazdorovo.ru", Path: "/"},
	}}
	if err := atomicJSON(path, store); err != nil {
		t.Fatal(err)
	}
	var requests, renewals atomic.Int32
	future := time.Now().Add(time.Hour)
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if cookie, err := r.Cookie("qrator_jsid2"); err != nil || cookie.Value != "fresh" {
			w.WriteHeader(http.StatusUnauthorized)
			writeTestResponse(t, w, `<script src="/__qrator/ldr.js"></script>`)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "qrator_jsid2", Value: "rotated", Path: "/", Expires: future}) // #nosec G124 -- Synthetic clearance renewal from the test server.
		http.SetCookie(w, &http.Cookie{Name: "city_code", Value: "server-default", Path: "/"})              // #nosec G124 -- Synthetic city cookie that status must not persist.
		writeTestResponse(t, w, "<html>ok</html>")
	})
	c.http.Jar.SetCookies(c.base, []*http.Cookie{ // #nosec G124 -- Saved city seeded into the test client.
		{Name: "city_code", Value: "preserved-city", Path: "/"},
	})
	session := &authSession{path: path, store: &store}
	result, err := verifyClearance(t.Context(), c, session, func(context.Context) ([]*http.Cookie, error) {
		if renewals.Add(1) > 1 {
			t.Error("status check renewed more than once")
		}
		return []*http.Cookie{ // #nosec G124 -- Synthetic web-view clearance cookies for the plain HTTP test server.
			{Name: "qrator_jsid2", Value: "fresh", Domain: ".planetazdorovo.ru", Path: "/", Expires: future, Secure: true, HttpOnly: true},
			{Name: "qrator_jsid", Value: "fresh-jsid", Domain: "planetazdorovo.ru", Path: "/", Expires: future},
			{Name: "qrator_jsr", Value: "challenge-seed", Domain: ".planetazdorovo.ru", Path: "/"},
			{Name: "city_code", Value: "webview-default", Domain: ".planetazdorovo.ru", Path: "/"},
			{Name: "PHPSESSID", Value: "private-account", Domain: ".planetazdorovo.ru", Path: "/"},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Verified || result.HTTPRequests != 2 || requests.Load() != 2 || renewals.Load() != 1 {
		t.Fatalf("unexpected status result: %+v requests=%d renewals=%d", result, requests.Load(), renewals.Load())
	}
	updated, err := loadAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Cookies) != 3 || !updated.ImportedAt.Equal(imported) {
		t.Fatalf("unexpected stored cookies after renewal: %+v", updated.Cookies)
	}
	for name, want := range map[string]string{"qrator_jsid2": "rotated", "qrator_jsid": "fresh-jsid", "city_code": "preserved-city"} {
		got, ok := findStoredCookie(updated.Cookies, name)
		if !ok || got.Value != want {
			t.Fatalf("cookie %s = %+v (ok=%t), want %q", name, got, ok, want)
		}
	}
	data, err := os.ReadFile(path) // #nosec G304 -- This is the test's temporary auth store.
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"challenge-seed", "webview-default", "private-account", "server-default"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("status persisted disallowed cookie %q", secret)
		}
	}
}

func TestVerifyClearanceReportsRenewalFailureWithoutChangingStore(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	past := time.Now().Add(-time.Hour)
	imported := time.Now().Add(-time.Minute).UTC()
	store := authStore{Browser: "chrome", ImportedAt: imported, Cookies: []storedCookie{
		{Name: "qrator_jsid2", Value: "stale", Domain: "planetazdorovo.ru", Path: "/", Expires: &past},
		{Name: "city_code", Value: "preserved-city", Domain: "planetazdorovo.ru", Path: "/"},
	}}
	if err := atomicJSON(path, store); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path) // #nosec G304 -- This is the test's temporary auth store.
	if err != nil {
		t.Fatal(err)
	}
	var requests, renewals atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		writeTestResponse(t, w, `<script src="/__qrator/ldr.js"></script>`)
	})
	session := &authSession{path: path, store: &store}
	result, err := verifyClearance(t.Context(), c, session, func(context.Context) ([]*http.Cookie, error) {
		renewals.Add(1)
		return nil, errors.New("web view unavailable")
	})
	if err == nil || !errors.Is(err, errBrowserCheck) || !strings.Contains(err.Error(), "web view unavailable") {
		t.Fatalf("renewal failure was not actionable: %v", err)
	}
	if result == nil || result.Verified || result.CheckedAt == nil || result.HTTPRequests != 1 || len(result.Warnings) == 0 ||
		!strings.Contains(result.Warnings[0], "Online clearance check failed:") {
		t.Fatalf("unexpected failed status result: %+v", result)
	}
	if requests.Load() != 1 || renewals.Load() != 1 {
		t.Fatalf("failed status retried or reran the web view: requests=%d renewals=%d", requests.Load(), renewals.Load())
	}
	after, readErr := os.ReadFile(path) // #nosec G304 -- This is the test's temporary auth store.
	if readErr != nil || string(after) != string(before) {
		t.Fatalf("failed status changed the auth store: %v", readErr)
	}
}
