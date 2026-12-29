package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func ardiaSuccess(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{
		"success": true,
		"data":    map[string]any{"value": value, "logs": []any{}},
		"error":   nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func decodeArdiaRequest(t *testing.T, script string) ardiaBridgeRequest {
	t.Helper()
	const prefix = "const __req = "
	if !strings.HasPrefix(script, prefix) {
		t.Fatal("Ardia script does not begin with the serialized request")
	}
	var request ardiaBridgeRequest
	if err := json.NewDecoder(strings.NewReader(script[len(prefix):])).Decode(&request); err != nil {
		t.Fatalf("decode Ardia script request: %v", err)
	}
	return request
}

func browserTransportClient(s session, run ardiaScriptRunner) *linkedinClient {
	return &linkedinClient{
		http: &http.Client{
			Transport:     &ardiaTransport{run: run},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		session:       s,
		browserBacked: true,
		save: func(session) error {
			return errors.New("browser-backed requests must not write local cookies")
		},
	}
}

func testBrowserSession() session {
	return session{
		LIAT: "private-li-at", JSessionID: "ajax:private", Source: "ardia", ImportedAt: time.Now().UTC().Add(-time.Hour),
		Cookies: []savedCookie{
			{Name: "li_at", Value: "private-li-at", Domain: ".www.linkedin.com", Path: "/", Secure: true, HTTPOnly: true},
			{Name: "JSESSIONID", Value: `"ajax:private"`, Domain: ".www.linkedin.com", Path: "/", Secure: true},
		},
	}
}

func TestNewLinkedinClientSelectsTransportBySource(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		browser      bool
	}{{"ardia", "ardia", true}, {"inline snapshot", "inline", false}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store := authStore{dir: dir}
			initial := testBrowserSession()
			initial.Source = tc.source
			if err := store.save(initial); err != nil {
				t.Fatal(err)
			}
			client, err := newLinkedinClient(store)
			if err != nil {
				t.Fatal(err)
			}
			if client.browserBacked != tc.browser {
				t.Fatalf("browserBacked = %v, want %v", client.browserBacked, tc.browser)
			}
			_, ardia := client.http.Transport.(*ardiaTransport)
			if ardia != tc.browser {
				t.Fatalf("Ardia transport = %v, want %v", ardia, tc.browser)
			}
			if client.external == nil {
				t.Fatal("external client was not initialized")
			}
			if !tc.browser {
				if client.http != client.external {
					t.Fatal("non-Ardia session did not use the imported-cookie transport")
				}
				return
			}
			if client.http == client.external {
				t.Fatal("Ardia session reused the imported-cookie transport")
			}
			var captured string
			client.http.Transport.(*ardiaTransport).run = func(_ context.Context, script string) ([]byte, error) {
				captured = script
				return ardiaSuccess(t, ardiaBridgeResponse{
					Status: 200, StatusText: "OK", Encoding: "utf8",
					Headers: map[string]string{"content-type": "application/json", "set-cookie": "li_at=rotated; Path=/"},
					Body:    `{"ok":true}`,
				}), nil
			}
			client.save = func(session) error {
				t.Fatal("Ardia-backed request persisted local cookies")
				return nil
			}
			var result map[string]any
			if err := client.getJSON(context.Background(), "/voyager/api/me", &result); err != nil {
				t.Fatal(err)
			}
			if result["ok"] != true || client.requests != 1 {
				t.Fatalf("result=%v requests=%d", result, client.requests)
			}
			if strings.Contains(captured, "private-li-at") || strings.Contains(captured, "ajax:private") {
				t.Fatal("Ardia browser script embedded saved cookie values")
			}
			bridge := decodeArdiaRequest(t, captured)
			if bridge.URL != "https://www.linkedin.com/voyager/api/me" || bridge.Method != http.MethodGet ||
				!bridge.CSRF || bridge.Referrer != browserPreloadReferer {
				t.Fatalf("unexpected browser request: %+v", bridge)
			}
			for _, forbidden := range []string{"cookie", "csrf-token", "user-agent", "origin", "referer"} {
				if _, ok := bridge.Headers[forbidden]; ok {
					t.Fatalf("browser request forwarded %q header: %+v", forbidden, bridge.Headers)
				}
			}
			if len(client.lastCookieUpdates) != 0 || client.session.LIAT != initial.LIAT {
				t.Fatalf("browser request changed local cookie state: updates=%v session=%+v", client.lastCookieUpdates, client.session)
			}
			loaded, err := store.load()
			if err != nil {
				t.Fatal(err)
			}
			if loaded.LIAT != initial.LIAT || loaded.JSessionID != initial.JSessionID {
				t.Fatal("Ardia-backed request overwrote the saved snapshot")
			}
		})
	}
}

func TestArdiaSessionAllowsExpiredLocalSnapshot(t *testing.T) {
	dir := t.TempDir()
	expired := time.Now().UTC().Add(-time.Hour)
	initial := testBrowserSession()
	initial.ExpiresAt = &expired
	encoded, err := json.Marshal(initial)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cookies.json"), encoded, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := (authStore{dir}).load()
	if err != nil {
		t.Fatalf("expired Ardia snapshot blocked live browser session: %v", err)
	}
	if loaded.LIAT != initial.LIAT {
		t.Fatalf("loaded snapshot differs: %+v", loaded)
	}
	inline := initial
	inline.Source = "inline"
	if err := (authStore{dir}).save(inline); err == nil {
		t.Fatal("expected expired snapshot save to be rejected")
	}
	encoded, err = json.Marshal(inline)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cookies.json"), encoded, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := (authStore{dir}).load(); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired inline snapshot error = %v; want expired rejection", err)
	}
}

func TestBrowserBackedRequestShapes(t *testing.T) {
	t.Run("API GET", func(t *testing.T) {
		client := browserTransportClient(testBrowserSession(), func(_ context.Context, script string) ([]byte, error) {
			bridge := decodeArdiaRequest(t, script)
			if bridge.URL != "https://www.linkedin.com/voyager/api/me" || bridge.Method != http.MethodGet || !bridge.CSRF ||
				bridge.Referrer != browserPreloadReferer || bridge.Headers["accept"] == "" {
				t.Errorf("unexpected bridge request: %+v", bridge)
			}
			for _, key := range []string{"cookie", "csrf-token", "origin", "referer", "user-agent", "sec-fetch-site"} {
				if _, ok := bridge.Headers[key]; ok {
					t.Errorf("bridge forwarded forbidden header %q", key)
				}
			}
			return ardiaSuccess(t, ardiaBridgeResponse{
				Status: 200, Encoding: "utf8",
				Headers: map[string]string{"content-type": "application/json", "set-cookie": "li_at=rotated; Path=/"},
				Body:    `{"ok":true}`,
			}), nil
		})
		var out map[string]any
		if err := client.getJSON(context.Background(), "/voyager/api/me", &out); err != nil {
			t.Fatal(err)
		}
		if out["ok"] != true {
			t.Fatalf("result = %v", out)
		}
	})

	t.Run("document GET", func(t *testing.T) {
		client := browserTransportClient(testBrowserSession(), func(_ context.Context, script string) ([]byte, error) {
			bridge := decodeArdiaRequest(t, script)
			if bridge.URL != "https://www.linkedin.com/in/example-person/" || bridge.Method != http.MethodGet || bridge.CSRF ||
				bridge.Referrer != "" || bridge.Headers["accept"] != "text/html" {
				t.Errorf("unexpected document bridge request: %+v", bridge)
			}
			if _, ok := bridge.Headers["cookie"]; ok {
				t.Error("document request forwarded a Cookie header")
			}
			return ardiaSuccess(t, ardiaBridgeResponse{
				Status: 200, Encoding: "utf8", Headers: map[string]string{"content-type": "text/html"},
				Body: "<html><body>Example</body></html>",
			}), nil
		})
		resp, err := client.get(context.Background(), "/in/example-person/", http.Header{"Accept": {"text/html"}})
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || string(body) != "<html><body>Example</body></html>" {
			t.Fatalf("document response body = %q, err = %v", body, err)
		}
	})

	t.Run("JSON POST", func(t *testing.T) {
		const payload = `{"text":"approved text"}`
		client := browserTransportClient(testBrowserSession(), func(_ context.Context, script string) ([]byte, error) {
			bridge := decodeArdiaRequest(t, script)
			if bridge.Method != http.MethodPost || !bridge.CSRF || bridge.Referrer != browserPreloadReferer {
				t.Errorf("unexpected POST bridge request: %+v", bridge)
			}
			if bridge.Headers["content-type"] != "application/json" || bridge.Headers["x-restli-protocol-version"] != "2.0.0" {
				t.Errorf("POST headers lost application headers: %+v", bridge.Headers)
			}
			decoded, err := base64.StdEncoding.DecodeString(bridge.BodyBase64)
			if err != nil || string(decoded) != payload {
				t.Errorf("POST body = %q (err %v); want %q", decoded, err, payload)
			}
			return ardiaSuccess(t, ardiaBridgeResponse{Status: 200, Encoding: "utf8", Headers: map[string]string{"content-type": "application/json"}, Body: `{"ok":true}`}), nil
		})
		resp, err := client.request(context.Background(), http.MethodPost, "/voyager/api/example", strings.NewReader(payload), http.Header{"Content-Type": {"application/json"}})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	})

	t.Run("upload file body", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "clip.mp4")
		if err := os.WriteFile(path, []byte("0123456789"), 0600); err != nil {
			t.Fatal(err)
		}
		client := browserTransportClient(testBrowserSession(), func(_ context.Context, script string) ([]byte, error) {
			bridge := decodeArdiaRequest(t, script)
			abs, err := filepath.Abs(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bridge.HasFile || bridge.FilePath != abs || bridge.FileFirst != 2 || bridge.FileLast != 5 || bridge.BodyBase64 != "" {
				t.Errorf("upload bridge request = %+v", bridge)
			}
			if bridge.Headers["content-type"] != "video/mp4" || bridge.Headers["content-range"] != "bytes 2-5/10" {
				t.Errorf("upload headers = %+v", bridge.Headers)
			}
			return ardiaSuccess(t, ardiaBridgeResponse{Status: 200, Encoding: "utf8", Body: ""}), nil
		})
		body := &requestFileBody{reader: failingReader{}, path: path, first: 2, last: 5}
		resp, err := client.request(context.Background(), http.MethodPut, "/dms-uploads/asset/file", body, http.Header{
			"Content-Type": {"video/mp4"}, "Content-Range": {"bytes 2-5/10"},
		})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	})
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("upload body was read instead of sliced from disk")
}

func TestPrepareArdiaRequestRejectsUnsafeInputs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "upload.bin")
	if err := os.WriteFile(path, []byte("0123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	valid := func(t *testing.T, first, last int64) *http.Request {
		t.Helper()
		body := &requestFileBody{reader: failingReader{}, path: path, first: first, last: last}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, "https://www.linkedin.com/dms-uploads/asset/file", body)
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	for _, tc := range []struct {
		name string
		req  *http.Request
	}{
		{"http URL", func() *http.Request { req := valid(t, 0, 9); req.URL.Scheme = "http"; return req }()},
		{"foreign host", func() *http.Request { req := valid(t, 0, 9); req.URL.Host = "example.com"; return req }()},
		{"URL with user info", func() *http.Request { req := valid(t, 0, 9); req.URL.User = urlUser("user"); return req }()},
		{"port override", func() *http.Request { req := valid(t, 0, 9); req.URL.Host = "www.linkedin.com:443"; return req }()},
		{"foreign referrer", func() *http.Request {
			req := valid(t, 0, 9)
			req.Header.Set("Referer", "https://example.com/")
			return req
		}()},
		{"negative range", valid(t, -1, 5)},
		{"inverted range", valid(t, 6, 5)},
		{"past EOF", valid(t, 0, 10)},
		{"directory path", func() *http.Request {
			req := valid(t, 0, 9)
			req.Body = &requestFileBody{reader: failingReader{}, path: dir, first: 0, last: 0}
			return req
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := prepareArdiaRequest(tc.req); err == nil {
				t.Fatal("unsafe Ardia request was accepted")
			}
		})
	}
}

func urlUser(value string) *url.Userinfo { return url.User(value) }

func TestArdiaTransportMapsResponsesAndErrors(t *testing.T) {
	request := func(t *testing.T) *http.Request {
		t.Helper()
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://www.linkedin.com/voyager/api/me", nil)
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	for _, tc := range []struct {
		name       string
		output     []byte
		runErr     error
		wantStatus int
		wantBody   []byte
		wantCT     string
		wantErr    string
	}{
		{
			name: "utf8 response strips set-cookie and fixes length",
			output: ardiaSuccess(t, ardiaBridgeResponse{
				Status: 200, StatusText: "OK", Encoding: "utf8",
				Headers: map[string]string{"content-type": "application/json", "set-cookie": "li_at=rotated", "content-length": "999"},
				Body:    `{"ok":true}`,
			}),
			wantStatus: 200, wantBody: []byte(`{"ok":true}`), wantCT: "application/json",
		},
		{
			name: "base64 response preserves binary bytes",
			output: ardiaSuccess(t, ardiaBridgeResponse{
				Status: 200, Encoding: "base64",
				Headers: map[string]string{"content-type": "application/octet-stream"},
				Body:    base64.StdEncoding.EncodeToString([]byte{0xff, 0x00, 'a'}),
			}),
			wantStatus: 200, wantBody: []byte{0xff, 0x00, 'a'}, wantCT: "application/octet-stream",
		},
		{
			name:       "redirect is an opaque 302",
			output:     ardiaSuccess(t, ardiaBridgeResponse{Redirected: true}),
			wantStatus: http.StatusFound, wantBody: []byte{},
		},
		{
			name:    "error envelope",
			output:  []byte(`{"success":false,"error":"checkpoint required"}`),
			wantErr: "LinkedIn browser request failed: checkpoint required",
		},
		{
			name: "runner failure", runErr: errors.New("browser stopped"),
			wantErr: "browser stopped",
		},
		{
			name: "invalid envelope", output: []byte("not json"),
			wantErr: "invalid script response",
		},
		{
			name: "missing data", output: []byte(`{"success":true,"data":{}}`),
			wantErr: "no LinkedIn response data",
		},
		{
			name:    "invalid status",
			output:  ardiaSuccess(t, ardiaBridgeResponse{Status: 99, Encoding: "utf8"}),
			wantErr: "invalid LinkedIn HTTP status",
		},
		{
			name:    "invalid encoding",
			output:  ardiaSuccess(t, ardiaBridgeResponse{Status: 200, Encoding: "gzip", Body: "abc"}),
			wantErr: "invalid body encoding",
		},
		{
			name:    "invalid base64",
			output:  ardiaSuccess(t, ardiaBridgeResponse{Status: 200, Encoding: "base64", Body: "%%%"}),
			wantErr: "invalid base64",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &ardiaTransport{run: func(context.Context, string) ([]byte, error) {
				if tc.runErr != nil {
					return nil, tc.runErr
				}
				return tc.output, nil
			}}
			resp, err := transport.RoundTrip(request(t))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v; want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tc.wantStatus || !bytes.Equal(body, tc.wantBody) {
				t.Fatalf("response status=%d body=%q; want %d %q", resp.StatusCode, body, tc.wantStatus, tc.wantBody)
			}
			if tc.wantCT != "" && resp.Header.Get("Content-Type") != tc.wantCT {
				t.Fatalf("content type = %q; want %q", resp.Header.Get("Content-Type"), tc.wantCT)
			}
			if resp.Header.Get("Set-Cookie") != "" {
				t.Fatal("Ardia response exposed Set-Cookie")
			}
			if tc.name == "utf8 response strips set-cookie and fixes length" && resp.Header.Get("Content-Length") != strconv.Itoa(len(tc.wantBody)) {
				t.Fatalf("content length = %q; want %d", resp.Header.Get("Content-Length"), len(tc.wantBody))
			}
		})
	}
}

func TestArdiaRequestStopsOnAuthwallAndErrors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		run       ardiaScriptRunner
		wantError string
	}{
		{
			name: "redirect to authwall",
			run: func(context.Context, string) ([]byte, error) {
				return ardiaSuccess(t, ardiaBridgeResponse{Redirected: true}), nil
			},
			wantError: "Ardia browser",
		},
		{
			name: "checkpoint 403",
			run: func(context.Context, string) ([]byte, error) {
				return ardiaSuccess(t, ardiaBridgeResponse{Status: 403, Encoding: "utf8", Headers: map[string]string{"content-type": "text/html"}, Body: "<html>checkpoint</html>"}), nil
			},
			wantError: "HTTP 403",
		},
		{
			name: "challenge 999",
			run: func(context.Context, string) ([]byte, error) {
				return ardiaSuccess(t, ardiaBridgeResponse{Status: 999, Encoding: "utf8", Body: ""}), nil
			},
			wantError: "HTTP 999",
		},
		{
			name: "error envelope redacts credentials",
			run: func(context.Context, string) ([]byte, error) {
				return []byte(`{"success":false,"error":"failed for private-li-at and ajax:private"}`), nil
			},
			wantError: "LinkedIn browser request failed",
		},
		{
			name: "browser unavailable",
			run: func(context.Context, string) ([]byte, error) {
				return nil, errors.New("Ardia browser unavailable for the saved Ardia session")
			},
			wantError: "Ardia browser unavailable",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := browserTransportClient(testBrowserSession(), func(ctx context.Context, script string) ([]byte, error) {
				calls++
				return tc.run(ctx, script)
			})
			client.external = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("browser-backed failure fell back to the imported-cookie transport")
				return nil, errors.New("unexpected fallback")
			})}
			_, err := client.get(context.Background(), "/voyager/api/me", http.Header{"Accept": {"application/json"}})
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("error = %v; want containing %q", err, tc.wantError)
			}
			if calls != 1 {
				t.Fatalf("browser calls = %d; want one attempt without retries", calls)
			}
			if strings.Contains(err.Error(), "private-li-at") || strings.Contains(err.Error(), "ajax:private") {
				t.Fatalf("browser failure diagnostics leaked credentials: %s", err)
			}
			if tc.name == "redirect to authwall" && (!strings.Contains(err.Error(), "redirected") || strings.Contains(err.Error(), "auth login")) {
				t.Fatalf("redirect error = %v; want browser-session stop message", err)
			}
			if tc.name == "checkpoint 403" && (!strings.Contains(err.Error(), "Ardia browser") || !strings.Contains(err.Error(), "checkpoint")) {
				t.Fatalf("checkpoint error = %v", err)
			}
		})
	}
}

func TestBrowserBackedInvalidJSONMentionsArdiaBrowser(t *testing.T) {
	client := browserTransportClient(testBrowserSession(), func(context.Context, string) ([]byte, error) {
		return ardiaSuccess(t, ardiaBridgeResponse{Status: 200, Encoding: "utf8", Headers: map[string]string{"content-type": "application/json"}, Body: "<html>Sign in</html>"}), nil
	})
	var result map[string]any
	err := client.getJSON(context.Background(), "/voyager/api/me", &result)
	if err == nil || !strings.Contains(err.Error(), "valid API JSON") || !strings.Contains(err.Error(), "Ardia browser") {
		t.Fatalf("invalid JSON error = %v", err)
	}
}

func TestArdiaScriptUsesLiveBrowserSession(t *testing.T) {
	body := base64.StdEncoding.EncodeToString([]byte(`{"text":"approved"}`))
	request := ardiaBridgeRequest{
		URL: "https://www.linkedin.com/voyager/api/graphql?variables=(query:\"quoted\")", Method: http.MethodPost,
		Headers:  map[string]string{"content-type": "application/json", "x-li-lang": "en_US"},
		Referrer: "https://www.linkedin.com/feed/foryou/", BodyBase64: body, CSRF: true,
	}
	script, err := buildArdiaScript(request)
	if err != nil {
		t.Fatal(err)
	}
	if decoded := decodeArdiaRequest(t, script); decoded.URL != request.URL || decoded.Method != request.Method ||
		decoded.BodyBase64 != body || !decoded.CSRF || decoded.Referrer != request.Referrer || decoded.Headers["x-li-lang"] != "en_US" {
		t.Fatalf("serialized request changed: %+v", decoded)
	}
	for _, want := range []string{
		`withTab("https://www.linkedin.com/robots.txt"`, "{ background: true }",
		`credentials: "include"`, `redirect: "manual"`, `cache: "no-store"`,
		`cookieValue("JSESSIONID")`, `headers["csrf-token"] = session`,
		`decodeBase64(req.bodyBase64)`, `response.type === "opaqueredirect"`,
		`TextDecoder("utf-8", { fatal: true })`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("Ardia script missing live-session invariant %q", want)
		}
	}
	fileScript, err := buildArdiaScript(ardiaBridgeRequest{
		URL: "https://www.linkedin.com/dms-uploads/asset/file", Method: http.MethodPut,
		Headers: map[string]string{"content-type": "video/mp4"}, HasFile: true,
		FilePath: "/private/tmp/clip.mp4", FileFirst: 2, FileLast: 5, CSRF: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`p.setInputFiles("#__linkedin_cli_upload", __req.filePath)`,
		`file.slice(req.fileFirst, req.fileLast + 1)`,
	} {
		if !strings.Contains(fileScript, want) {
			t.Errorf("Ardia file upload script missing %q", want)
		}
	}
}

func TestBrowserBackedVerifyOnlineUsesLiveBrowser(t *testing.T) {
	expired := time.Now().UTC().Add(-time.Hour)
	s := testBrowserSession()
	s.ExpiresAt = &expired
	captured := false
	client := browserTransportClient(s, func(_ context.Context, script string) ([]byte, error) {
		captured = true
		bridge := decodeArdiaRequest(t, script)
		if bridge.URL != "https://www.linkedin.com/voyager/api/me" || !bridge.CSRF {
			t.Errorf("unexpected online check request: %+v", bridge)
		}
		return ardiaSuccess(t, ardiaBridgeResponse{
			Status: 200, Encoding: "utf8", Headers: map[string]string{"content-type": "application/json"},
			Body: `{"data":{"miniProfile":{"firstName":"Synthetic"}}}`,
		}), nil
	})
	status, err := client.verifyOnline(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !captured || !status.Authenticated || status.Verified == nil || !*status.Verified || status.HTTPRequests != 1 || len(status.CookieUpdates) != 0 {
		t.Fatalf("online status = %+v", status)
	}
	if len(status.Warnings) != 1 || !strings.Contains(status.Warnings[0], "snapshot expired") {
		t.Fatalf("warnings = %v", status.Warnings)
	}
	if encoded := string(mustJSON(status)); strings.Contains(encoded, "private-li-at") || strings.Contains(encoded, "ajax:private") {
		t.Fatal("online status leaked cookie values")
	}
}

func TestBrowserBackedClientResolvesShortLinksWithExternalClient(t *testing.T) {
	client := linkedinClient{browserBacked: true, session: session{LIAT: "private-li-at", JSessionID: "ajax:private"}}
	client.http = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("browser transport received short-link or unauthenticated request: %s", r.URL)
		return nil, errors.New("unexpected browser request")
	})}
	externalCalls := 0
	client.external = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		externalCalls++
		if r.URL.String() != "https://lnkd.in/p/example" || r.Header.Get("Cookie") != "" || r.Header.Get("Csrf-Token") != "" {
			t.Fatalf("short-link request = %s headers=%v", r.URL, r.Header)
		}
		resp := jsonResponse(nil)
		resp.StatusCode = http.StatusFound
		resp.Header.Set("Location", postPermalink)
		return resp, nil
	})}
	ref, err := client.resolvePost(context.Background(), "https://lnkd.in/p/example")
	if err != nil || externalCalls != 1 || ref.URL() != postPermalink {
		t.Fatalf("short link resolution: ref=%v calls=%d err=%v", ref, externalCalls, err)
	}
}
