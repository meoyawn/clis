package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/meoyawn/clis/dns-shop/internal/service"
)

func TestHelpAndValidationDoNotRequireBrowserSession(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"search", "кабель", "--help"}, {"details", "--help"}, {"auth", "import", "--help"}} {
		var out bytes.Buffer
		if err := Run(context.Background(), args, &out, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "review_count") {
			t.Fatalf("incomplete help: %s", out.String())
		}
	}
	missing := filepath.Join(t.TempDir(), "missing")
	for _, args := range [][]string{
		{"search", "x", "--sort", "bogus"}, {"search", "x", "--page", "0"}, {"search", "x", "--filter", "broken"},
		{"search", "x", "--filter", "order=price-asc"}, {"search", "x", "--city", "Казань"}, {"details"}, {"auth", "erase"},
		// No imported city cookie: refuse before any request.
		{"search", "x", "--session-file", missing},
	} {
		var out bytes.Buffer
		if err := Run(context.Background(), args, &out, &out); err == nil {
			t.Fatalf("accepted invalid arguments %v", args)
		}
	}
	var out bytes.Buffer
	err := Run(context.Background(), []string{"auth", "status", "--session-file", missing}, &out, &out)
	if err != nil || !strings.Contains(out.String(), `"imported": false`) {
		t.Fatalf("status err=%v output=%s", err, out.String())
	}
}

// Cancel the command context so the request stops before any network traffic:
// renewal and persistence happen before the catalog request.
func TestRunRenewsStaleProtectionBeforeRequestAndKeepsCity(t *testing.T) {
	signed := "deadbeef" + url.QueryEscape(`a:2:{i:0;s:12:"current_path";i:1;s:96:"{\"city\":\"55506b55-0565-11df-9cf0-00151716f9f5\",\"cityName\":\"Казань\",\"method\":\"manual\"}";}`)
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Minute)
	for _, tc := range []struct {
		name         string
		expires      *time.Time
		initial      string
		want         string
		wantRenewals int
	}{
		{"stale", &past, "stale", "renewed", 1},
		{"fresh", &future, "valid", "valid", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.json")
			session := service.Session{
				UserAgent: service.BrowserUserAgent, ImportedAt: time.Now().UTC(),
				Cookies: []service.SavedCookie{
					{Name: "current_path", Value: signed, Domain: ".dns-shop.ru", Path: "/", Expires: &future},
					{Name: "city_path", Value: "kazan", Domain: ".dns-shop.ru", Path: "/"},
					{Name: service.ProtectionCookie, Value: tc.initial, Domain: ".dns-shop.ru", Path: "/", Expires: tc.expires},
				},
			}
			if err := service.SaveSession(path, session); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			renewals := 0
			renew := func(context.Context) ([]*http.Cookie, error) {
				renewals++
				return []*http.Cookie{{Name: service.ProtectionCookie, Value: "renewed", Domain: ".dns-shop.ru", Path: "/", Expires: future}}, nil
			}
			var out bytes.Buffer
			err := run(ctx, []string{"search", "x", "--city", "kazan", "--session-file", path}, &out, &out, renew)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err=%v", err)
			}
			if renewals != tc.wantRenewals {
				t.Fatalf("renewals=%d, want %d", renewals, tc.wantRenewals)
			}
			saved, err := service.LoadSession(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := service.FreshProtection(saved, service.ProtectionMargin); got != tc.want {
				t.Fatalf("saved protection=%q, want %q", got, tc.want)
			}
			if service.SessionCity(saved).Slug != "kazan" || len(saved.Cookies) != 3 {
				t.Fatalf("saved city cookies changed: %+v", saved.Cookies)
			}
			foundCity := false
			for _, c := range saved.Cookies {
				if c.Name == "current_path" {
					foundCity = c.Value == signed
				}
			}
			if !foundCity {
				t.Fatalf("signed city cookie was not preserved: %+v", saved.Cookies)
			}
		})
	}
}
