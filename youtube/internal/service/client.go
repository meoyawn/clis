package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	tokenURL    = "https://oauth2.googleapis.com/token"
	uploadURL   = "https://www.googleapis.com/upload/youtube/v3"
	maxResponse = 4 << 20
)

// Client talks to YouTube with one signed-in account.
type Client struct {
	http  *http.Client
	waits []time.Duration
	notes io.Writer
	token string
}

// NewClient waits for each of waits in turn after a failure that brought no
// progress, then gives up. Progress goes to notes.
func NewClient(httpClient *http.Client, waits []time.Duration, notes io.Writer) *Client {
	return &Client{http: httpClient, waits: waits, notes: notes}
}

func Waits() []time.Duration {
	return []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second}
}

// HTTPClient has no limit on a whole request, since a video may take hours. It
// breaks a connection on which nothing has moved for idle.
func HTTPClient(idle time.Duration) *http.Client {
	// A clone of http.DefaultTransport would offer HTTP/2 and then not speak it.
	dialer := &net.Dialer{Timeout: 30 * time.Second}
	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		TLSHandshakeTimeout: 30 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			return &idleConn{Conn: conn, idle: idle}, nil
		},
	}
	return &http.Client{
		Transport: transport,
		// YouTube answers 308 for "send the rest", which is no redirect.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type idleConn struct {
	net.Conn
	idle time.Duration
}

func (c *idleConn) Read(p []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(c.idle)); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

// Write also moves the read deadline: the transport waits for the answer all
// the while the video goes out.
func (c *idleConn) Write(p []byte) (int, error) {
	if err := c.SetDeadline(time.Now().Add(c.idle)); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}

type answer struct {
	status int
	header http.Header
	body   []byte
}

func (c *Client) send(ctx context.Context, method, address string, header http.Header, body io.Reader, size int64) (answer, error) {
	request, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return answer{}, withoutURL(err)
	}
	request.ContentLength = size
	request.Header = header.Clone()
	if c.token != "" {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return answer{}, withoutURL(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponse))
	if err != nil {
		return answer{}, err
	}
	return answer{status: response.StatusCode, header: response.Header, body: data}, nil
}

// withoutURL drops the address, since an upload's address is private.
func withoutURL(err error) error {
	if wrapped, ok := errors.AsType[*url.Error](err); ok {
		return wrapped.Err
	}
	return err
}

// why is what Google says went wrong, and nothing that was sent.
func (a answer) why() error {
	var oauth struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if json.Unmarshal(a.body, &oauth) == nil && oauth.Error != "" {
		return fmt.Errorf("HTTP %d, %s: %s", a.status, oauth.Error, oauth.Description)
	}
	var api struct {
		Error struct {
			Message string `json:"message"`
			Errors  []struct {
				Reason string `json:"reason"`
			} `json:"errors"`
		} `json:"error"`
	}
	if json.Unmarshal(a.body, &api) == nil && api.Error.Message != "" {
		var reasons []string
		for _, one := range api.Error.Errors {
			reasons = append(reasons, one.Reason)
		}
		return fmt.Errorf("HTTP %d, %s: %s", a.status, strings.Join(reasons, ", "), api.Error.Message)
	}
	return fmt.Errorf("HTTP %d", a.status)
}
