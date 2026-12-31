package service

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIdleConnectionBreaksAndBusyOneDoesNot(t *testing.T) {
	const idle = time.Second
	done := make(chan struct{})
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/silent" {
			<-done
			return
		}
		// Reading 32 MB takes longer than idle, and no answer comes meanwhile.
		for range 32 {
			_, _ = io.CopyN(io.Discard, r.Body, 1<<20)
			time.Sleep(50 * time.Millisecond)
		}
	}))
	// Google offers HTTP/2 to whoever says they speak it.
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	defer close(done)
	client := HTTPClient(idle)
	transport := client.Transport.(*http.Transport)
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{}
	}
	transport.TLSClientConfig.RootCAs = server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	response, err := client.Post(server.URL+"/silent", "text/plain", nil)
	if err == nil {
		_ = response.Body.Close()
		t.Error("a connection with nothing moving wasn't broken")
	} else if timeout, ok := errors.AsType[net.Error](err); !ok || !timeout.Timeout() {
		t.Errorf("error = %v, want a timeout", err)
	}
	response, err = client.Post(server.URL+"/busy", "video/mp4", bytes.NewReader(make([]byte, 32<<20)))
	if err != nil {
		t.Fatalf("a slow upload was broken: %v", err)
	}
	_ = response.Body.Close()
}
