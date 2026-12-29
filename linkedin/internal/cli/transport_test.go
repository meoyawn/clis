package cli

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tlsclient "github.com/bogdanfinn/tls-client"
)

func TestBrowserTransportSpeaksHTTP2AndDecompresses(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/echo":
			if r.ProtoMajor != 2 || r.Method != http.MethodPost || r.Header.Get("X-Test") != "yes" {
				http.Error(w, "unexpected request", http.StatusBadRequest)
				return
			}
			body, _ := io.ReadAll(r.Body)
			if string(body) != "hello" {
				http.Error(w, "unexpected body", http.StatusBadRequest)
				return
			}
			w.Header().Set("X-Reply", "ok")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("world"))
		case "/gzip":
			if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") || r.Header.Get("User-Agent") != browserUserAgent {
				http.Error(w, "unexpected headers", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Type", "application/json")
			gz := gzip.NewWriter(w)
			_, _ = gz.Write([]byte(`{"compressed":true}`))
			_ = gz.Close()
		default:
			http.NotFound(w, r)
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()

	tc, err := tlsclient.NewHttpClient(tlsclient.NewNoopLogger(),
		tlsclient.WithClientProfile(browserTLSProfile),
		tlsclient.WithTimeoutSeconds(5),
		tlsclient.WithDisableHttp3(),
		tlsclient.WithNotFollowRedirects(),
		tlsclient.WithInsecureSkipVerify(),
	)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &browserTransport{client: tc}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	req, err := http.NewRequest(http.MethodPost, server.URL+"/echo", strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Test", "yes")
	req.Header.Set("Accept-Encoding", browserAcceptEncoding)
	req.Header.Set("User-Agent", browserUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.ProtoMajor != 2 || resp.StatusCode != http.StatusCreated || resp.Header.Get("X-Reply") != "ok" || string(body) != "world" {
		t.Fatalf("echo response = status %d proto %d header %q body %q err %v", resp.StatusCode, resp.ProtoMajor, resp.Header.Get("X-Reply"), body, err)
	}

	req, err = http.NewRequest(http.MethodGet, server.URL+"/gzip", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept-Encoding", browserAcceptEncoding)
	req.Header.Set("User-Agent", browserUserAgent)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err = io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || string(body) != `{"compressed":true}` {
		t.Fatalf("gzip response body = %q err %v", body, err)
	}
}
