package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tlsclient "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
)

const (
	browserUserAgent      = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36"
	browserAcceptLanguage = "en-US,en;q=0.9"
	browserAcceptEncoding = "gzip, deflate, br, zstd"
)

var browserTLSProfile = profiles.Chrome_154

// browserHeaderOrder approximates the order Chrome uses for same-origin
// fetch and navigation requests. tls-client sends headers in this order when
// fhttp.HeaderOrderKey is present.
var browserHeaderOrder = []string{
	"sec-ch-ua",
	"sec-ch-ua-mobile",
	"sec-ch-ua-platform",
	"sec-ch-prefers-color-scheme",
	"upgrade-insecure-requests",
	"user-agent",
	"accept",
	"accept-language",
	"accept-encoding",
	"sec-fetch-site",
	"sec-fetch-mode",
	"sec-fetch-user",
	"sec-fetch-dest",
	"referer",
	"origin",
	"content-type",
	"content-length",
	"priority",
	"x-li-lang",
	"x-restli-protocol-version",
	"csrf-token",
	"x-li-rsc-stream",
	"x-li-traceparent",
	"x-li-application-version",
	"x-li-page-instance-tracking-id",
	"x-li-layout-tree",
	"x-li-actor",
	"x-li-page-instance",
	"x-li-entity-urn",
	"x-li-track",
	"x-li-sdui-synced-flags",
	"x-li-anchor-page-key",
	"x-li-pageforestid",
	"x-li-application-instance",
	"x-li-tracestate",
	"x-li-pem-metadata",
	"cookie",
}

// newLinkedinHTTPClient uses Chrome's TLS and HTTP/2 fingerprint, matching the
// Chromium cookies imported from the browser. A plain net/http transport has a
// distinctive TLS handshake that LinkedIn associates with scripted sessions.
func newLinkedinHTTPClient() (*http.Client, error) {
	origin, err := url.Parse("https://www.linkedin.com/")
	if err != nil {
		return nil, fmt.Errorf("parse LinkedIn origin: %w", err)
	}
	options := []tlsclient.HttpClientOption{
		tlsclient.WithClientProfile(browserTLSProfile),
		tlsclient.WithTimeoutSeconds(30),
		tlsclient.WithDisableHttp3(),
		tlsclient.WithNotFollowRedirects(),
	}
	proxy, err := http.ProxyFromEnvironment(&http.Request{URL: origin})
	if err != nil {
		return nil, fmt.Errorf("resolve LinkedIn proxy settings: %w", err)
	}
	if proxy != nil {
		options = append(options, tlsclient.WithProxyUrl(proxy.String()))
	}
	client, err := tlsclient.NewHttpClient(tlsclient.NewNoopLogger(), options...)
	if err != nil {
		return nil, fmt.Errorf("create browser-compatible LinkedIn HTTP client: %w", err)
	}
	return &http.Client{
		Timeout:       30 * time.Second,
		Transport:     &browserTransport{client: client},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// browserTransport adapts tls-client's fhttp client to net/http while keeping
// the Chrome TLS/HTTP2 handshake and configurable header order.
type browserTransport struct {
	client tlsclient.HttpClient
}

func (t *browserTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body io.Reader
	if req.Body != nil && req.Body != http.NoBody {
		body = req.Body
	}
	freq, err := fhttp.NewRequestWithContext(req.Context(), req.Method, req.URL.String(), body)
	if err != nil {
		return nil, err
	}
	freq.Host = req.Host
	for key, values := range req.Header {
		if key == "Host" {
			continue
		}
		freq.Header[key] = append([]string(nil), values...)
	}
	freq.Header[fhttp.HeaderOrderKey] = append([]string(nil), browserHeaderOrder...)
	if req.ContentLength >= 0 && req.Body != nil && req.Body != http.NoBody {
		freq.ContentLength = req.ContentLength
	}
	fresp, err := t.client.Do(freq)
	if err != nil {
		return nil, err
	}
	resp := &http.Response{
		Status:           fresp.Status,
		StatusCode:       fresp.StatusCode,
		Proto:            fresp.Proto,
		ProtoMajor:       fresp.ProtoMajor,
		ProtoMinor:       fresp.ProtoMinor,
		Header:           http.Header(fresp.Header),
		Body:             fresp.Body,
		ContentLength:    fresp.ContentLength,
		TransferEncoding: fresp.TransferEncoding,
		Close:            fresp.Close,
		Uncompressed:     fresp.Uncompressed,
		Trailer:          http.Header(fresp.Trailer),
		Request:          req,
	}
	if resp.Body == nil {
		resp.Body = http.NoBody
	}
	return resp, nil
}
