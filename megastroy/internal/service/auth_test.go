package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/steipete/sweetcookie"
)

func TestBrowserImportAndPrivateStorage(t *testing.T) {
	now := time.Now().UTC()
	expired := now.Add(-time.Hour)
	result := sweetcookie.Result{Cookies: []sweetcookie.Cookie{
		{Name: "__ddg2_", Value: "private-clearance", Domain: ".megastroy.com", Path: "/", Source: sweetcookie.Source{Profile: "Default", StorePath: "profile/Cookies"}},
		{Name: "__ddg8_", Value: "expired", Domain: ".megastroy.com", Path: "/", Expires: &expired},
		{Name: "PHPSESSID", Value: "account-session", Domain: ".megastroy.com", Path: "/"},
		{Name: "__ddg2_", Value: "other-site", Domain: ".example.com", Path: "/"},
	}}
	session, err := sessionFromBrowser(result, Chrome(), "", "", now)
	if err != nil {
		t.Fatal(err)
	}
	store := AuthStore{Path: filepath.Join(t.TempDir(), "megastroy", "auth.json")}
	if err := store.Save(context.Background(), session); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Cookies) != 1 || loaded.Cookies[0].Value != "private-clearance" || loaded.Profile != "Default" {
		t.Fatalf("import included unrelated or expired browser data: %+v", loaded)
	}
	for _, path := range []string{store.Path, filepath.Dir(store.Path)} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatalf("auth storage must be owner-only: %s %v", path, err)
		}
	}
	status, err := store.Status()
	if err != nil {
		t.Fatal(err)
	}
	statusJSON, err := json.Marshal(status)
	if err != nil || strings.Contains(string(statusJSON), "private-clearance") || strings.Contains(string(statusJSON), "account-session") || !status.Imported || status.UsableCookieCount != 1 {
		t.Fatalf("status disclosed secrets or misreported availability: %s %v", statusJSON, err)
	}
	// Failed replacements must leave the usable previous store intact.
	invalid := loaded
	invalid.Cookies = []Cookie{{Name: "PHPSESSID", Value: "account-session", Domain: ".megastroy.com", Path: "/"}}
	if err := store.Save(context.Background(), invalid); err == nil {
		t.Fatal("stored an account cookie")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.Save(canceled, loaded); err == nil {
		t.Fatal("saved after cancellation")
	}
	loaded, err = store.Load()
	if err != nil || len(loaded.Cookies) != 1 || loaded.Cookies[0].Value != "private-clearance" {
		t.Fatalf("failed save lost previous clearance: %+v %v", loaded, err)
	}
	if err := os.WriteFile(store.Path, []byte("{broken json"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); err == nil {
		t.Fatal("accepted a corrupt auth store")
	}
}

func TestImportRejectsMixedProfilesAndEmptyClearance(t *testing.T) {
	for _, cookies := range [][]sweetcookie.Cookie{
		{},
		{
			{Name: "__ddg2_", Value: "one", Domain: ".megastroy.com", Path: "/", Source: sweetcookie.Source{StorePath: "one/Cookies"}},
			{Name: "__ddg5_", Value: "two", Domain: ".megastroy.com", Path: "/", Source: sweetcookie.Source{StorePath: "two/Cookies"}},
		},
	} {
		if _, err := sessionFromBrowser(sweetcookie.Result{Cookies: cookies}, Chrome(), "", "", time.Now()); err == nil {
			t.Fatal("accepted missing clearance or mixed browser identities")
		}
	}
}

func TestCookieDeletionAndExpiration(t *testing.T) {
	now := time.Now()
	expired := now.Add(-time.Second)
	session := Session{Cookies: []Cookie{
		{Name: "__ddg2_", Value: "expired", Domain: ".megastroy.com", Path: "/", Expires: &expired},
		{Name: "__ddg8_", Value: "deleted", Domain: ".megastroy.com", Path: "/"},
		{Name: "__ddg5_", Value: "keep", Domain: ".megastroy.com", Path: "/"},
	}}
	session.Merge([]*http.Cookie{
		{Name: "__ddg8_", Domain: "megastroy.com", Path: "/", MaxAge: -1},
		{Name: "__ddg5_", Value: "wrong-domain", Domain: ".other.com", Path: "/"},
	}, now)
	cookies := session.HTTPCookies(now)
	if len(cookies) != 1 || cookies[0].Name != "__ddg5_" || cookies[0].Value != "keep" {
		t.Fatalf("sent deleted, expired, or foreign cookies: %+v", cookies)
	}
}

func TestRenewPersistsFullAnonymousSetAndPreservesMetadata(t *testing.T) {
	dir := t.TempDir()
	store := AuthStore{Path: filepath.Join(dir, "megastroy", "auth.json")}
	now := time.Now().UTC()
	imported := now.Add(-time.Minute)
	future := now.Add(time.Hour)
	past := now.Add(-time.Hour)
	initial := Session{Version: 1, Browser: "firefox", Profile: "Default", CookieSource: "/browser/Cookies", ImportedAt: imported, UserAgent: "Custom UA", Cookies: []Cookie{
		{Name: "__ddg2_", Value: "stale", Domain: ".megastroy.com", Path: "/"},
		{Name: "__ddg8_", Value: "old-extra", Domain: ".megastroy.com", Path: "/"},
	}}
	if err := store.Save(context.Background(), initial); err != nil {
		t.Fatal(err)
	}
	current, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	fresh := []*http.Cookie{
		{Name: "__ddg1_", Value: "fresh1", Domain: ".megastroy.com", Path: "/", Expires: future, Secure: true, HttpOnly: true}, // #nosec G124 -- Synthetic web-view clearance.
		{Name: "__ddg2_", Value: "fresh2", Domain: ".megastroy.com", Path: "/", MaxAge: 3600, Secure: true, HttpOnly: true},    // #nosec G124 -- Synthetic web-view clearance.
		{Name: "__ddg5_", Value: "fresh5", Domain: "kazan.megastroy.com", Path: "/"},                                           // #nosec G124 -- Synthetic web-view clearance.
		{Name: "__ddg8_", Value: "fresh8", Domain: ".megastroy.com", Path: "/"},                                                // #nosec G124 -- Synthetic web-view clearance.
		{Name: "__ddg9_", Value: "fresh9", Domain: ".megastroy.com", Path: "/"},                                                // #nosec G124 -- Synthetic web-view clearance.
		{Name: "__ddg10_", Value: "fresh10", Domain: ".megastroy.com", Path: "/"},                                              // #nosec G124 -- Synthetic web-view clearance.
		{Name: "__ddgid_", Value: "id-one", Domain: ".megastroy.com", Path: "/"},                                               // #nosec G124 -- Synthetic web-view clearance.
		{Name: "__ddgid_", Value: "id-two", Domain: "kazan.megastroy.com", Path: "/"},                                          // #nosec G124 -- Synthetic web-view clearance.
		{Name: "__ddgmark_", Value: "mark", Domain: ".megastroy.com", Path: "/"},                                               // #nosec G124 -- Synthetic web-view clearance.
		{Name: "__ddg7_", Value: "disallowed", Domain: ".megastroy.com", Path: "/"},                                            // #nosec G124 -- Not in the anonymous allowlist.
		{Name: "PHPSESSID", Value: "private-account", Domain: ".megastroy.com", Path: "/"},                                     // #nosec G124 -- Account cookies must not persist.
		{Name: "__ddg1_", Value: "foreign", Domain: ".example.com", Path: "/"},                                                 // #nosec G124 -- Foreign domain must not persist.
		{Name: "__ddg5_", Value: "wrong-path", Domain: ".megastroy.com", Path: "/other"},                                       // #nosec G124 -- Non-root path must not persist.
		{Name: "__ddg8_", Value: "expired", Domain: ".megastroy.com", Path: "/", Expires: past},                                // #nosec G124 -- Expired cookie must not persist.
		{Name: "__ddg9_", Value: "", Domain: ".megastroy.com", Path: "/"},                                                      // #nosec G124 -- Empty cookie must not persist.
		{Name: "__ddg9_", Value: "deleted", Domain: ".megastroy.com", Path: "/", MaxAge: -1},                                   // #nosec G124 -- Deletion instruction must not persist.
	}
	picked, err := store.Renew(context.Background(), current, fresh)
	if err != nil {
		t.Fatal(err)
	}
	if len(picked) != 9 {
		t.Fatalf("picked %d renewal cookies, want 9: %+v", len(picked), picked)
	}
	updated, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !updated.ImportedAt.Equal(imported) || updated.Browser != "firefox" || updated.Profile != "Default" || updated.CookieSource != "/browser/Cookies" || updated.UserAgent != "Custom UA" {
		t.Fatalf("renewal changed imported metadata: %+v", updated)
	}
	if len(updated.Cookies) != 9 {
		t.Fatalf("renewal did not persist the full anonymous set: %+v", updated.Cookies)
	}
	foundIDs := map[string]bool{}
	for _, c := range updated.Cookies {
		foundIDs[c.Domain+"="+c.Value] = true
	}
	for _, want := range []string{".megastroy.com=fresh1", ".megastroy.com=fresh2", "kazan.megastroy.com=fresh5", ".megastroy.com=id-one", "kazan.megastroy.com=id-two"} {
		if !foundIDs[want] {
			t.Errorf("missing renewed cookie %s in %+v", want, updated.Cookies)
		}
	}
	if cookie := updated.Cookies[0]; cookie.Name != "__ddg1_" || cookie.Expires == nil || !cookie.Expires.Equal(future.Truncate(time.Second)) && time.Until(*cookie.Expires) < 59*time.Minute {
		t.Errorf("renewed expiry lost: %+v", cookie)
	}
	data, err := os.ReadFile(store.Path) // #nosec G304 -- Test temporary auth store.
	if err != nil {
		t.Fatal(err)
	}
	for _, disallowed := range []string{"private-account", "disallowed", "foreign", "wrong-path", "stale", "old-extra", "deleted"} {
		if strings.Contains(string(data), disallowed) {
			t.Errorf("renewal persisted %q", disallowed)
		}
	}
	info, err := os.Stat(store.Path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("renewed store permissions = %v, %v", info, err)
	}
}

func TestRenewRejectsUnusableFreshSetAndPreservesNewerImport(t *testing.T) {
	store := AuthStore{Path: filepath.Join(t.TempDir(), "megastroy", "auth.json")}
	imported := time.Now().UTC().Add(-time.Minute)
	current := Session{Version: 1, Browser: "chrome", ImportedAt: imported, Cookies: []Cookie{
		{Name: "__ddg2_", Value: "old", Domain: ".megastroy.com", Path: "/"},
	}}
	if err := store.Save(context.Background(), current); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(store.Path) // #nosec G304 -- Test temporary auth store.
	if err != nil {
		t.Fatal(err)
	}
	for _, fresh := range [][]*http.Cookie{
		{{Name: "__ddg5_", Value: "no-readiness", Domain: ".megastroy.com", Path: "/"}},                                                                                    // #nosec G124 -- Synthetic incomplete renewal.
		{{Name: "__ddg2_", Value: "challenge-only", Domain: ".megastroy.com", Path: "/"}, {Name: "__ddg5_", Value: "challenge-only", Domain: ".megastroy.com", Path: "/"}}, // #nosec G124 -- Challenge page cookies before __ddg1_ clearance.
		{{Name: "PHPSESSID", Value: "account-session", Domain: ".megastroy.com", Path: "/"}},                                                                               // #nosec G124 -- Synthetic account cookie.
		{{Name: "__ddg1_", Value: "expired", Domain: ".megastroy.com", Path: "/", Expires: time.Now().Add(-time.Hour)}},                                                    // #nosec G124 -- Synthetic expired renewal.
	} {
		if _, err := store.Renew(context.Background(), current, fresh); err == nil || strings.Contains(err.Error(), "account-session") || strings.Contains(err.Error(), "no-readiness") {
			t.Fatalf("unusable renewal accepted or leaked value: %v", err)
		}
	}
	after, err := os.ReadFile(store.Path) // #nosec G304 -- Test temporary auth store.
	if err != nil || string(after) != string(before) {
		t.Fatalf("failed renewal changed the store: %v", err)
	}
	newer := current
	newer.ImportedAt = imported.Add(time.Minute)
	newer.Cookies = []Cookie{{Name: "__ddg2_", Value: "newer-import", Domain: ".megastroy.com", Path: "/"}}
	if err := store.Save(context.Background(), newer); err != nil {
		t.Fatal(err)
	}
	picked, err := store.Renew(context.Background(), current, []*http.Cookie{
		{Name: "__ddg1_", Value: "command-fresh1", Domain: ".megastroy.com", Path: "/"}, // #nosec G124 -- Synthetic renewal for concurrency check.
		{Name: "__ddg2_", Value: "command-fresh2", Domain: ".megastroy.com", Path: "/"}, // #nosec G124 -- Synthetic renewal for concurrency check.
	})
	if err != nil || len(picked) != 2 {
		t.Fatalf("usable renewal lost for current command: %+v %v", picked, err)
	}
	updated, err := store.Load()
	if err != nil || !updated.ImportedAt.Equal(newer.ImportedAt) || len(updated.Cookies) != 1 || updated.Cookies[0].Value != "newer-import" {
		t.Fatalf("older renewal overwrote a newer import: %+v %v", updated, err)
	}
}

func TestSaveIfCurrentAvoidsOverwritingNewerImport(t *testing.T) {
	store := AuthStore{Path: filepath.Join(t.TempDir(), "megastroy", "auth.json")}
	importedAt := time.Now().UTC().Add(-time.Minute)
	imported := Session{Version: 1, Browser: "chrome", ImportedAt: importedAt, Cookies: []Cookie{{Name: "__ddg2_", Value: "old", Domain: ".megastroy.com", Path: "/"}}}
	if err := store.Save(context.Background(), imported); err != nil {
		t.Fatal(err)
	}
	newer := imported
	newer.ImportedAt = importedAt.Add(time.Minute)
	newer.Cookies = []Cookie{{Name: "__ddg2_", Value: "newer", Domain: ".megastroy.com", Path: "/"}}
	if err := store.Save(context.Background(), newer); err != nil {
		t.Fatal(err)
	}
	stale := imported
	stale.Cookies = []Cookie{{Name: "__ddg2_", Value: "stale-command", Domain: ".megastroy.com", Path: "/"}}
	if err := store.SaveIfCurrent(context.Background(), imported, stale); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load()
	if err != nil || len(loaded.Cookies) != 1 || loaded.Cookies[0].Value != "newer" {
		t.Fatalf("older command overwrote newer import: %+v %v", loaded, err)
	}
	updated := newer
	updated.Cookies = []Cookie{{Name: "__ddg2_", Value: "rotated", Domain: ".megastroy.com", Path: "/"}}
	if err := store.SaveIfCurrent(context.Background(), newer, updated); err != nil {
		t.Fatal(err)
	}
	loaded, err = store.Load()
	if err != nil || loaded.Cookies[0].Value != "rotated" {
		t.Fatalf("current command did not save rotation: %+v %v", loaded, err)
	}
}

func verifyFixture(t *testing.T, session Session) (AuthStore, Session) {
	t.Helper()
	store := AuthStore{Path: filepath.Join(t.TempDir(), "megastroy", "auth.json")}
	if err := store.Save(context.Background(), session); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	return store, loaded
}

func TestVerifyUsesOneHomepageRequestAndPersistsRotation(t *testing.T) {
	future := time.Now().Add(time.Hour)
	importedAt := time.Now().UTC().Add(-time.Minute)
	session := Session{Version: 1, Browser: "chrome", Profile: "Default", ImportedAt: importedAt, UserAgent: "Custom UA", Cookies: []Cookie{
		{Name: "__ddg2_", Value: "valid", Domain: ".megastroy.com", Path: "/", Expires: &future},
	}}
	store, loaded := verifyFixture(t, session)
	client, requests := newServedClient(t, loaded, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" || r.URL.RawQuery != "" {
			t.Errorf("status check requested %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		if cookie, err := r.Cookie("__ddg2_"); err != nil || cookie.Value != "valid" {
			t.Errorf("status check missed saved cookie: %v", err)
		}
		if cookie, err := r.Cookie("__ddg8_"); err == nil && cookie.Value != "" {
			t.Errorf("unexpected cookie before response: %v", cookie)
		}
		http.SetCookie(w, &http.Cookie{Name: "__ddg8_", Value: "rotated", Path: "/", MaxAge: 1200}) // #nosec G124 -- Synthetic rotation.
		http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: "account-session", Path: "/"})     // #nosec G124 -- Synthetic account cookie.
		_, _ = w.Write([]byte("<html>home</html>"))
	})
	status, err := store.verify(context.Background(), loaded, client, func(context.Context) ([]*http.Cookie, error) {
		t.Error("valid saved clearance started web view renewal")
		return nil, errors.New("unexpected renewal")
	})
	if err != nil {
		t.Fatal(err)
	}
	if !status.Verified || status.CheckedAt == nil || status.HTTPRequests != 1 || requests.Load() != 1 || len(status.CookieNames) != 2 {
		t.Fatalf("unexpected verify status: %+v requests=%d", status, requests.Load())
	}
	updated, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !updated.ImportedAt.Equal(importedAt) || updated.Browser != "chrome" || updated.Profile != "Default" || updated.UserAgent != "Custom UA" {
		t.Fatalf("status check changed metadata: %+v", updated)
	}
	if len(updated.Cookies) != 2 {
		t.Fatalf("rotated anonymous cookie not saved: %+v", updated.Cookies)
	}
	for _, cookie := range updated.Cookies {
		if cookie.Name == "PHPSESSID" || cookie.Value == "account-session" {
			t.Fatal("status check persisted an account cookie")
		}
	}
}

func TestVerifyRenewsThroughCallbackAndRetriesOnce(t *testing.T) {
	importedAt := time.Now().UTC().Add(-time.Minute)
	session := Session{Version: 1, Browser: "chrome", Profile: "Default", ImportedAt: importedAt, Cookies: []Cookie{
		{Name: "__ddg2_", Value: "stale", Domain: ".megastroy.com", Path: "/"},
		{Name: "__ddg8_", Value: "old-extra", Domain: ".megastroy.com", Path: "/"},
	}}
	store, loaded := verifyFixture(t, session)
	var renewals atomic.Int32
	client, requests := newServedClient(t, loaded, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" || r.URL.RawQuery != "" {
			t.Errorf("status check requested %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		if cookie, err := r.Cookie("__ddg2_"); err != nil || cookie.Value != "fresh2" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		for name, want := range map[string]string{"__ddg1_": "fresh1", "__ddg5_": "fresh5"} {
			if cookie, err := r.Cookie(name); err != nil || cookie.Value != want {
				t.Errorf("renewed cookie %s = %v, %v; want %q", name, cookie, err, want)
			}
		}
		_, _ = w.Write([]byte("<html>home</html>"))
	})
	status, err := store.verify(context.Background(), loaded, client, func(context.Context) ([]*http.Cookie, error) {
		if renewals.Add(1) > 1 {
			t.Error("status check renewed more than once")
		}
		return []*http.Cookie{
			{Name: "__ddg1_", Value: "fresh1", Domain: ".megastroy.com", Path: "/"}, // #nosec G124 -- Synthetic renewal cookie.
			{Name: "__ddg2_", Value: "fresh2", Domain: ".megastroy.com", Path: "/"}, // #nosec G124 -- Synthetic renewal cookie.
			{Name: "__ddg5_", Value: "fresh5", Domain: ".megastroy.com", Path: "/"}, // #nosec G124 -- Synthetic renewal cookie.
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !status.Verified || status.CheckedAt == nil || status.HTTPRequests != 2 || requests.Load() != 2 || renewals.Load() != 1 {
		t.Fatalf("unexpected verify status: %+v requests=%d renewals=%d", status, requests.Load(), renewals.Load())
	}
	updated, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !updated.ImportedAt.Equal(importedAt) || len(updated.Cookies) != 3 {
		t.Fatalf("status renewal did not persist full fresh set: %+v", updated)
	}
	for _, cookie := range updated.Cookies {
		if cookie.Value == "stale" || cookie.Value == "old-extra" {
			t.Fatalf("stale cookie survived renewal: %+v", cookie)
		}
	}
}

func TestVerifyFailureDoesNotChangeStoreOrRetry(t *testing.T) {
	importedAt := time.Now().UTC().Add(-time.Minute)
	session := Session{Version: 1, Browser: "firefox", ImportedAt: importedAt, Cookies: []Cookie{
		{Name: "__ddg2_", Value: "stale", Domain: ".megastroy.com", Path: "/"},
	}}
	store, loaded := verifyFixture(t, session)
	before, err := os.ReadFile(store.Path) // #nosec G304 -- Test temporary auth store.
	if err != nil {
		t.Fatal(err)
	}
	client, requests := newServedClient(t, loaded, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	var renewals atomic.Int32
	status, err := store.verify(context.Background(), loaded, client, func(context.Context) ([]*http.Cookie, error) {
		if renewals.Add(1) > 1 {
			t.Error("failed renewal was retried")
		}
		return nil, errors.New("web view unavailable")
	})
	if err == nil || !strings.Contains(err.Error(), "megastroy auth import --browser firefox") || !strings.Contains(err.Error(), "web view unavailable") || strings.Contains(err.Error(), "ardia") {
		t.Fatalf("renewal failure was not actionable: %v", err)
	}
	var blocked *DDoSGuardError
	if !errors.As(err, &blocked) {
		t.Fatalf("renewal failure lost DDoS-Guard classification: %v", err)
	}
	if status == nil || status.Verified || status.CheckedAt == nil || status.HTTPRequests != 1 || len(status.Warnings) == 0 || !strings.Contains(status.Warnings[0], "Online clearance check failed:") {
		t.Fatalf("unexpected failed status: %+v", status)
	}
	if requests.Load() != 1 || client.requests != 1 || renewals.Load() != 1 {
		t.Fatalf("failed status retried or reran web view: requests=%d client=%d renewals=%d", requests.Load(), client.requests, renewals.Load())
	}
	after, readErr := os.ReadFile(store.Path) // #nosec G304 -- Test temporary auth store.
	if readErr != nil || string(after) != string(before) {
		t.Fatalf("failed status changed the store: %v", readErr)
	}
}

func TestVerifyRejectedRenewalFailsOnceAndReportsRenewed(t *testing.T) {
	importedAt := time.Now().UTC().Add(-time.Minute)
	session := Session{Version: 1, Browser: "chrome", ImportedAt: importedAt, Cookies: []Cookie{
		{Name: "__ddg2_", Value: "stale", Domain: ".megastroy.com", Path: "/"},
	}}
	store, loaded := verifyFixture(t, session)
	var renewals atomic.Int32
	client, requests := newServedClient(t, loaded, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	status, err := store.verify(context.Background(), loaded, client, func(context.Context) ([]*http.Cookie, error) {
		if renewals.Add(1) > 1 {
			t.Error("renewal ran more than once")
		}
		return []*http.Cookie{
			{Name: "__ddg1_", Value: "fresh1", Domain: ".megastroy.com", Path: "/"}, // #nosec G124 -- Synthetic renewed clearance cookie.
			{Name: "__ddg2_", Value: "fresh", Domain: ".megastroy.com", Path: "/"},  // #nosec G124 -- Synthetic renewal cookie.
		}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "renewed DDoS-Guard cookies were rejected too") || status == nil || status.Verified || status.HTTPRequests != 2 {
		t.Fatalf("renewed rejection handling wrong: status=%+v err=%v", status, err)
	}
	if requests.Load() != 2 || client.requests != 2 || renewals.Load() != 1 {
		t.Fatalf("requests=%d client=%d renewals=%d", requests.Load(), client.requests, renewals.Load())
	}
	updated, loadErr := store.Load()
	if loadErr != nil || len(updated.Cookies) != 2 {
		t.Fatalf("successful renewal was not persisted before retry rejection: %+v %v", updated, loadErr)
	}
}

func TestVerifyWithoutUsableCookiesFailsBeforeNetwork(t *testing.T) {
	for _, tt := range []struct {
		name    string
		session *Session
		browser string
	}{
		{"missing store", nil, "<browser>"},
		{"expired cookies", &Session{Version: 1, Browser: "firefox", ImportedAt: time.Now().UTC(), Cookies: []Cookie{
			{Name: "__ddg2_", Value: "expired", Domain: ".megastroy.com", Path: "/", Expires: func() *time.Time { t := time.Now().Add(-time.Hour); return &t }()},
		}}, "firefox"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := AuthStore{Path: filepath.Join(t.TempDir(), "megastroy", "auth.json")}
			if tt.session != nil {
				if err := store.Save(context.Background(), *tt.session); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			status, err := store.Verify(context.Background(), func(context.Context) ([]*http.Cookie, error) {
				calls++
				return nil, errors.New("unexpected web view")
			})
			if err == nil || status != nil || calls != 0 || !strings.Contains(err.Error(), "no usable saved DDoS-Guard cookies") || !strings.Contains(err.Error(), "megastroy auth import --browser "+tt.browser) {
				t.Fatalf("unusable status handling wrong: status=%+v calls=%d err=%v", status, calls, err)
			}
		})
	}
}
