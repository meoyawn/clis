package cli

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestRedirectSaysWhenLinkedInEndedTheSession(t *testing.T) {
	for _, scenario := range []struct{ name, setCookie, want string }{
		{"session deleted", "li_at=delete me; Max-Age=0; Path=/", "ended this session"},
		{"other redirect", "lidc=synthetic-route; Path=/", "redirected the request"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			requests := 0
			client := linkedinClient{session: session{LIAT: "synthetic", JSessionID: "ajax:synthetic"}}
			client.http = &http.Client{
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					requests++
					resp := jsonResponse(nil)
					resp.StatusCode = http.StatusFound
					resp.Header = http.Header{"Location": {r.URL.String()}, "Set-Cookie": {scenario.setCookie}}
					return resp, nil
				}),
			}
			_, err := client.mailbox(context.Background())
			if err == nil || !strings.Contains(err.Error(), scenario.want) || strings.Contains(err.Error(), "synthetic-route") {
				t.Fatalf("expected %q without cookie values, got %v", scenario.want, err)
			}
			if requests != 1 {
				t.Fatalf("got %d requests, want no retry", requests)
			}
		})
	}
}
