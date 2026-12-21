package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/steipete/sweetcookie"
)

func browserCookie(value string, expires time.Time) sweetcookie.Cookie {
	return sweetcookie.Cookie{Name: "qrator_jsid2", Value: value, Domain: "planetazdorovo.ru", Path: "/", Expires: &expires,
		Source: sweetcookie.Source{Browser: sweetcookie.BrowserChrome, Profile: "Your Chrome", StorePath: "/browser/Default/Cookies"}}
}

func TestFailedImportReturnsInstructionsWithoutPolling(t *testing.T) {
	t.Parallel()
	browser, err := NewBrowserFromValue("chrome")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "auth.json")
	previous := []byte("previous store")
	if err := os.WriteFile(path, previous, 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	_, err = importBrowserCookies(t.Context(), browser, "", path, func(_ context.Context, opts sweetcookie.Options) (sweetcookie.Result, error) {
		calls++
		if calls > 2 {
			t.Fatal("failed import polled the browser instead of returning")
		}
		if opts.IncludeExpired != (calls == 2) {
			t.Fatal("expected one import read and one expiry diagnostic read")
		}
		return sweetcookie.Result{Cookies: []sweetcookie.Cookie{browserCookie("expired-secret", time.Now().Add(-time.Hour))}}, nil
	})
	if err == nil || calls != 2 {
		t.Fatalf("unexpected import result: calls=%d err=%v", calls, err)
	}
	for _, expected := range []string{"expired at", "Reload", "planeta-zdorovo auth import --browser chrome"} {
		if !strings.Contains(err.Error(), expected) {
			t.Errorf("missing guidance %q: %v", expected, err)
		}
	}
	if strings.Contains(err.Error(), "wait") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("error suggests waiting or exposes a cookie: %v", err)
	}
	data, readErr := os.ReadFile(path) // #nosec G304 -- This is the test's temporary auth store.
	if readErr != nil || !bytes.Equal(data, previous) {
		t.Fatalf("failed import changed saved authentication: %v", readErr)
	}
}

func TestExpiredAuthLoadsForWebviewRenewal(t *testing.T) {
	t.Parallel()
	for _, browser := range []string{"chrome", "firefox"} {
		t.Run(browser, func(t *testing.T) {
			t.Parallel()
			paths := appPaths{auth: filepath.Join(t.TempDir(), "auth.json"), legacy: t.TempDir()}
			past := time.Now().Add(-time.Hour)
			old := authStore{Browser: browser, Profile: "Default", ImportedAt: past,
				Cookies: []storedCookie{{Name: "qrator_jsid2", Value: "expired-secret", Domain: "planetazdorovo.ru", Path: "/", Expires: &past}}}
			if err := atomicJSON(paths.auth, old); err != nil {
				t.Fatal(err)
			}
			session, cookies, err := loadAuthSession(paths, "")
			if err != nil || session == nil || session.store == nil || len(cookies) != 1 || cookies[0].Name != "qrator_jsid2" {
				t.Fatalf("expired auth did not load for an online challenge: session=%v cookies=%v err=%v", session, cookies, err)
			}
			stored, err := loadAuth(paths.auth)
			if err != nil || !stored.ImportedAt.Equal(past) {
				t.Fatalf("expired auth was changed before a challenge: %v", err)
			}
		})
	}
}

func TestValidAuthLoadsSavedCookies(t *testing.T) {
	t.Parallel()
	paths := appPaths{auth: filepath.Join(t.TempDir(), "auth.json"), legacy: t.TempDir()}
	future := time.Now().Add(time.Hour)
	store := authStore{Browser: "chrome", Cookies: []storedCookie{
		{Name: "qrator_jsid2", Value: "valid", Domain: "planetazdorovo.ru", Path: "/", Expires: &future},
	}}
	if err := atomicJSON(paths.auth, store); err != nil {
		t.Fatal(err)
	}
	session, cookies, err := loadAuthSession(paths, "")
	if err != nil || session == nil || len(cookies) != 1 || cookies[0].Value != "valid" {
		t.Fatalf("saved auth was not loaded: %v", err)
	}
}

func TestLegacyOverrideDoesNotLoadManagedAuth(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cookies")
	writeTestCookieFile(t, path)
	session, cookies, err := loadAuthSession(appPaths{}, path)
	if err != nil || session != nil || len(cookies) != 1 {
		t.Fatalf("legacy override was not preserved: %v", err)
	}
}

func TestCookieChallengeStopsWithImportInstructions(t *testing.T) {
	t.Parallel()
	for _, challengePath := range []string{"/test-city/", "/search/", "/test-city/catalog/test-1/"} {
		t.Run(challengePath, func(t *testing.T) {
			t.Parallel()
			requests := 0
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.URL.Path == challengePath {
					w.WriteHeader(http.StatusUnauthorized)
					writeTestResponse(t, w, `<script src="/__qrator/ldr.js"></script>`)
					return
				}
				if !selectMockCity(t, w, r) {
					t.Errorf("unexpected request: %s", r.URL.Path)
				}
			})
			var err error
			if strings.Contains(challengePath, "/catalog/") {
				_, err = c.Detail(t.Context(), "1", "test-city", c.base.String()+challengePath)
			} else {
				_, err = c.Search(t.Context(), "кора осины", "test-city", 1)
			}
			wantRequests := 2
			if challengePath == "/test-city/" {
				wantRequests = 1
			}
			if !errors.Is(err, errBrowserCheck) || requests != wantRequests || c.requests != wantRequests {
				t.Fatalf("challenge did not stop immediately: requests=%d err=%v", requests, err)
			}
			if !strings.Contains(err.Error(), "planeta-zdorovo auth import --browser <browser>") || strings.Contains(err.Error(), "wait") {
				t.Fatalf("challenge instructions are not actionable: %v", err)
			}
		})
	}
}

func TestResponseCookiesPersistOnlyAnonymousRenewals(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "auth.json")
	store, warnings, err := readBrowserAuth(t.Context(), Browser{value: sweetcookie.BrowserChrome}, "", func(context.Context, sweetcookie.Options) (sweetcookie.Result, error) {
		return sweetcookie.Result{Cookies: []sweetcookie.Cookie{browserCookie("old", time.Now().Add(time.Minute))}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := saveBrowserAuth(path, store, warnings); err != nil {
		t.Fatal(err)
	}
	session := &authSession{path: path, store: store}
	past := time.Now().Add(-time.Hour)
	if err := session.saveCookies([]*http.Cookie{
		{Name: "qrator_jsid2", Value: "renewed", Path: "/", Expires: past, MaxAge: 3600}, // #nosec G124 -- Synthetic response cookies exercise persistence and filtering.
		{Name: "PHPSESSID", Value: "private-account", Path: "/"},                         // #nosec G124 -- Verify that account cookies are excluded regardless of flags.
		{Name: "qrator_jsid", Value: "other-host", Domain: "other.example", Path: "/"},   // #nosec G124 -- Verify that unrelated domains are excluded regardless of flags.
	}); err != nil {
		t.Fatal(err)
	}
	updated, err := loadAuth(path)
	if err != nil || len(updated.Cookies) != 1 || updated.Cookies[0].Value != "renewed" || !updated.Cookies[0].Expires.After(time.Now().Add(59*time.Minute)) {
		t.Fatalf("renewal was lost or private cookies persisted: %v", err)
	}
	if err := session.saveCookies([]*http.Cookie{{Name: "qrator_jsid2", Path: "/", MaxAge: -1}}); err != nil { // #nosec G124 -- Synthetic deletion instruction for the local cookie store.
		t.Fatal(err)
	}
	updated, err = loadAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	if updated.hasClearance(time.Now()) {
		t.Fatal("cookie deletion was not persisted")
	}
	updated.ImportedAt = updated.ImportedAt.Add(time.Hour)
	if err := atomicJSON(path, updated); err != nil {
		t.Fatal(err)
	}
	if err := session.saveCookies([]*http.Cookie{{Name: "qrator_jsid2", Value: "stale-command", Path: "/"}}); err != nil { // #nosec G124 -- Synthetic renewal from an older local command.
		t.Fatal(err)
	}
	updated, err = loadAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Cookies) != 0 {
		t.Fatal("an older command overwrote a newer import")
	}
}

func TestImportDoesNotCombineClearanceFromDifferentProfiles(t *testing.T) {
	t.Parallel()
	store, _, err := readBrowserAuth(t.Context(), Browser{value: sweetcookie.BrowserChrome}, "", func(context.Context, sweetcookie.Options) (sweetcookie.Result, error) {
		primary := browserCookie("primary", time.Now().Add(time.Hour))
		other := browserCookie("other-profile", time.Now().Add(time.Hour))
		other.Source.StorePath, other.Name = "/browser/Profile 1/Cookies", "qrator_jsid"
		return sweetcookie.Result{Cookies: []sweetcookie.Cookie{primary, other}}, nil
	})
	if err != nil || len(store.Cookies) != 1 || store.Cookies[0].Value != "primary" {
		t.Fatalf("clearance from unrelated profiles was mixed: %v", err)
	}
}

func findStoredCookie(cookies []storedCookie, name string) (storedCookie, bool) {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return cookie, true
		}
	}
	return storedCookie{}, false
}

func TestRenewProtectionPersistsOnlyClearanceAndKeepsCityCookies(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "config", "auth.json")
	future := time.Now().Add(time.Hour)
	imported := time.Now().Add(-time.Minute).UTC()
	store := authStore{Browser: "chrome", Profile: "Default", ImportedAt: imported, Cookies: []storedCookie{
		{Name: "qrator_jsid", Value: "old-jsid", Domain: "planetazdorovo.ru", Path: "/", Expires: &future},
		{Name: "qrator_jsid2", Value: "old-jsid2", Domain: "planetazdorovo.ru", Path: "/", Expires: &future},
		{Name: "city_id", Value: "37", Domain: "planetazdorovo.ru", Path: "/"},
		{Name: "city_code", Value: "test-city", Domain: "planetazdorovo.ru", Path: "/"},
		{Name: "region_id", Value: "16", Domain: "planetazdorovo.ru", Path: "/"},
	}}
	if err := atomicJSON(path, store); err != nil {
		t.Fatal(err)
	}
	session := &authSession{path: path, store: &store}
	expires := time.Now().Add(time.Hour)
	picked, err := session.renewProtection([]*http.Cookie{ // #nosec G124 -- Synthetic web-view clearance cookies for persistence tests.
		{Name: "qrator_jsid2", Value: "new-jsid2", Domain: ".planetazdorovo.ru", Path: "/", Expires: expires, Secure: true, HttpOnly: true},
		{Name: "qrator_jsid", Value: "new-jsid", Domain: "planetazdorovo.ru", Path: "/", Expires: expires},
		{Name: "qrator_jsr", Value: "challenge-seed", Domain: ".planetazdorovo.ru", Path: "/"},
		{Name: "city_code", Value: "webview-city", Domain: ".planetazdorovo.ru", Path: "/"},
		{Name: "PHPSESSID", Value: "private-account", Domain: ".planetazdorovo.ru", Path: "/"},
		{Name: "qrator_jsid2", Value: "other-site", Domain: "other.example", Path: "/"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(picked) != 2 || picked[0].Name != "qrator_jsid2" || picked[0].Value != "new-jsid2" ||
		!picked[0].Secure || !picked[0].HttpOnly || picked[1].Name != "qrator_jsid" || picked[1].Value != "new-jsid" {
		t.Fatalf("wrong renewal cookies returned: %+v", picked)
	}
	updated, err := loadAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Cookies) != 5 || !updated.ImportedAt.Equal(imported) {
		t.Fatalf("unexpected saved cookie set: %+v", updated.Cookies)
	}
	for name, want := range map[string]string{"qrator_jsid2": "new-jsid2", "qrator_jsid": "new-jsid", "city_id": "37", "city_code": "test-city", "region_id": "16"} {
		got, ok := findStoredCookie(updated.Cookies, name)
		if !ok || got.Value != want || got.Domain != "planetazdorovo.ru" || got.Path != "/" {
			t.Fatalf("cookie %s = %+v (ok=%t), want value %q", name, got, ok, want)
		}
	}
	if got, ok := findStoredCookie(updated.Cookies, "qrator_jsid2"); !ok || got.Expires == nil || !got.Expires.After(time.Now()) {
		t.Fatalf("renewed expiry missing: %+v", got)
	}
	data, err := os.ReadFile(path) // #nosec G304 -- This is the test's temporary auth store.
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "private-account") || strings.Contains(string(data), "challenge-seed") || strings.Contains(string(data), "webview-city") {
		t.Fatal("renewal persisted account, challenge, or web-view city cookies")
	}
	for p, mode := range map[string]os.FileMode{path: 0600, filepath.Dir(path): 0700} {
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm() != mode {
			t.Fatalf("wrong permissions on %s: %v, %v", p, info, err)
		}
	}
}

func TestRenewProtectionRequiresFreshClearanceAndPreservesNewerImport(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	imported := time.Now().Add(-time.Minute).UTC()
	future := time.Now().Add(time.Hour)
	store := authStore{Browser: "chrome", ImportedAt: imported, Cookies: []storedCookie{
		{Name: "qrator_jsid2", Value: "old", Domain: "planetazdorovo.ru", Path: "/", Expires: &future},
	}}
	if err := atomicJSON(path, store); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path) // #nosec G304 -- This is the test's temporary auth store.
	if err != nil {
		t.Fatal(err)
	}
	session := &authSession{path: path, store: &store}
	past := time.Now().Add(-time.Minute)
	for _, fresh := range [][]*http.Cookie{
		{{Name: "qrator_jsid", Value: "only-old-name", Path: "/"}},                          // #nosec G124 -- Synthetic incomplete web-view clearance.
		{{Name: "qrator_jsid2", Value: "expired", Path: "/", Expires: past}},                // #nosec G124 -- Synthetic expired web-view clearance.
		{{Name: "qrator_jsid2", Value: "wrong-domain", Domain: "other.example", Path: "/"}}, // #nosec G124 -- Synthetic foreign-domain web-view clearance.
	} {
		if _, err := session.renewProtection(fresh); err == nil || strings.Contains(err.Error(), "only-old-name") || strings.Contains(err.Error(), "wrong-domain") {
			t.Fatalf("invalid web-view clearance accepted or value exposed: %v", err)
		}
	}
	after, err := os.ReadFile(path) // #nosec G304 -- This is the test's temporary auth store.
	if err != nil || string(after) != string(before) {
		t.Fatalf("failed renewal changed the auth store: %v", err)
	}
	newer := store
	newer.ImportedAt = imported.Add(time.Minute)
	newer.Cookies = []storedCookie{{Name: "qrator_jsid2", Value: "newer-import", Domain: "planetazdorovo.ru", Path: "/", Expires: &future}}
	if err := atomicJSON(path, newer); err != nil {
		t.Fatal(err)
	}
	picked, err := session.renewProtection([]*http.Cookie{{Name: "qrator_jsid2", Value: "command-fresh", Domain: "planetazdorovo.ru", Path: "/"}}) // #nosec G124 -- Synthetic web-view clearance for concurrency check.
	if err != nil || len(picked) != 1 || picked[0].Value != "command-fresh" {
		t.Fatalf("renewal usable for current command was lost: %+v, %v", picked, err)
	}
	updated, err := loadAuth(path)
	if err != nil || !updated.ImportedAt.Equal(newer.ImportedAt) || len(updated.Cookies) != 1 || updated.Cookies[0].Value != "newer-import" {
		t.Fatalf("older renewal overwrote a newer import: %+v, %v", updated, err)
	}
}

func TestRenewProtectionWithoutManagedStoreDoesNotWriteFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "missing", "auth.json")
	session := &authSession{path: path}
	fresh := []*http.Cookie{{Name: "qrator_jsid2", Value: "fresh", Domain: ".planetazdorovo.ru", Path: "/"}} // #nosec G124 -- Synthetic web-view clearance without a managed store.
	for _, s := range []*authSession{nil, session} {
		picked, err := s.renewProtection(fresh)
		if err != nil || len(picked) != 1 || picked[0].Name != "qrator_jsid2" || picked[0].Value != "fresh" {
			t.Fatalf("fresh cookies were not returned: %+v, %v", picked, err)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("renewal created an auth store without a previous import: %v", err)
	}
}

func TestRemovedAuthWaitFlagsFailWithoutBrowserAccess(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"auth", "import", "--browser", "chrome", "--wait", "2m"}, {"search", "test", "--auth-wait", "2m"}, {"search", "test", "--page", "0"}} {
		var output bytes.Buffer
		if err := run(t.Context(), args, &output, &output); err == nil {
			t.Fatalf("invalid flags accepted: %v", args)
		}
	}
}
