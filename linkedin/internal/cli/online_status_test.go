package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVerifyOnlineChecksSessionAndReportsRotations(t *testing.T) {
	store := authStore{dir: t.TempDir()}
	imported := time.Now().UTC().Add(-time.Hour)
	initial := session{
		LIAT: "private-li-at", JSessionID: "ajax:private", Source: "ardia", Profile: "Default", ImportedAt: imported,
		Cookies: []savedCookie{
			{Name: "li_at", Value: "private-li-at", Domain: ".www.linkedin.com", Path: "/", Secure: true, HTTPOnly: true},
			{Name: "JSESSIONID", Value: `"ajax:private"`, Domain: ".www.linkedin.com", Path: "/", Secure: true},
			{Name: "bcookie", Value: "old-browser-id", Domain: ".linkedin.com", Path: "/", Secure: true},
		},
	}
	if err := store.save(initial); err != nil {
		t.Fatal(err)
	}
	client := linkedinClient{session: initial, save: store.save}
	client.http = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://www.linkedin.com/voyager/api/me" || r.Method != http.MethodGet {
			t.Fatalf("unexpected online check request: %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Csrf-Token") != "ajax:private" || !strings.Contains(r.Header.Get("Cookie"), "bcookie=old-browser-id") {
			t.Fatalf("online check headers missing browser session: %#v", r.Header)
		}
		resp := jsonResponse([]byte(`{"miniProfile":{"firstName":"synthetic"}}`))
		resp.Header = http.Header{"Set-Cookie": {"bcookie=rotated-browser-id; Domain=.linkedin.com; Path=/; Secure"}}
		return resp, nil
	})}

	status, err := client.verifyOnline(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !status.Authenticated || status.Verified == nil || !*status.Verified || status.CheckedAt == nil || status.HTTPRequests != 1 {
		t.Fatalf("online status = %+v", status)
	}
	if len(status.CookieUpdates) != 1 || status.CookieUpdates[0] != "bcookie" {
		t.Fatalf("cookie updates = %v; want [bcookie]", status.CookieUpdates)
	}
	encoded := string(mustJSON(status))
	if strings.Contains(encoded, "private") || strings.Contains(encoded, "rotated-browser-id") {
		t.Fatal("online status leaked cookie values")
	}
	loaded, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.ImportedAt.Equal(imported) || loaded.Source != "ardia" {
		t.Fatalf("cookie rotation changed import metadata: %+v", loaded)
	}
	for _, c := range loaded.Cookies {
		if c.Name == "bcookie" && c.Value != "rotated-browser-id" {
			t.Fatalf("rotated cookie was not saved: %+v", loaded.Cookies)
		}
	}
}

func TestVerifyOnlineFailureReturnsStatusAndError(t *testing.T) {
	initial := session{
		LIAT: "private-li-at", JSessionID: "ajax:private", Source: "ardia", ImportedAt: time.Now().UTC(),
		Cookies: []savedCookie{
			{Name: "li_at", Value: "private-li-at", Domain: ".www.linkedin.com", Path: "/", Secure: true, HTTPOnly: true},
			{Name: "JSESSIONID", Value: `"ajax:private"`, Domain: ".www.linkedin.com", Path: "/", Secure: true},
		},
	}
	client := linkedinClient{session: initial}
	client.http = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp := jsonResponse([]byte(`{"message":"session rejected"}`))
		resp.StatusCode = http.StatusUnauthorized
		resp.Header = http.Header{"Content-Type": {"application/json"}, "X-Li-Uuid": {"synthetic-request-id"}}
		return resp, nil
	})}

	status, err := client.verifyOnline(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") || !strings.Contains(err.Error(), "synthetic-request-id") {
		t.Fatalf("online check error = %v", err)
	}
	if status.Verified == nil || *status.Verified || status.CheckedAt == nil || status.HTTPRequests != 1 || len(status.Warnings) == 0 {
		t.Fatalf("failed online status = %+v", status)
	}
	if strings.Contains(err.Error(), "private-li-at") || strings.Contains(err.Error(), "ajax:private") {
		t.Fatal("online check diagnostics leaked cookie values")
	}
}

func TestAuthStatusWithoutCookiesOnlineStaysLocal(t *testing.T) {
	t.Setenv("LINKEDIN_CONFIG_DIR", filepath.Join(t.TempDir(), "config"))
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"auth", "status", "--online"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	var status authStatus
	if err := json.Unmarshal(stdout.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Authenticated || status.Verified == nil || *status.Verified || status.CheckedAt == nil || status.HTTPRequests != 0 || !strings.Contains(status.Reason, "no saved cookies") {
		t.Fatalf("online status without cookies = %+v", status)
	}
}
