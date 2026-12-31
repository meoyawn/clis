package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/meoyawn/clis/youtube/internal/domain"
	"github.com/meoyawn/clis/youtube/internal/service"
)

// fakeYouTube follows Google's resumable upload protocol: it refuses bytes that
// don't continue what it has, and makes a video once it has all of them.
type fakeYouTube struct {
	t      *testing.T
	server *httptest.Server

	mu       sync.Mutex
	sessions map[string]*fakeSession
	videos   []*fakeVideo
	sends    []string

	// Each fault is used up once, by the next request it fits.
	signInError string
	dropAfter   []int64
	loseAnswer  bool
	forget      bool
	refuseThumb bool
}

type fakeSession struct {
	resource domain.Resource
	size     int64
	data     []byte
	late     []byte
	video    *fakeVideo
}

type fakeVideo struct {
	id        string
	data      []byte
	resource  domain.Resource
	thumbnail []byte
}

func newFakeYouTube(t *testing.T) *fakeYouTube {
	f := &fakeYouTube{t: t, sessions: map[string]*fakeSession{}}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// client is the real one, with Google's hosts leading to the fake.
func (f *fakeYouTube) client(notes io.Writer) *service.Client {
	target, err := url.Parse(f.server.URL)
	if err != nil {
		f.t.Fatal(err)
	}
	client := service.HTTPClient(5 * time.Second)
	real := client.Transport
	client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.Header.Set("X-Asked-Host", r.URL.Host)
		r.URL.Scheme, r.URL.Host = target.Scheme, target.Host
		return real.RoundTrip(r)
	})
	return service.NewClient(client, []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}, notes)
}

func (f *fakeYouTube) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	where := r.Method + " " + r.Header.Get("X-Asked-Host") + r.URL.Path
	if where == "POST oauth2.googleapis.com/token" {
		f.signIn(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer access-token" {
		f.t.Errorf("%s came without the access token", where)
	}
	switch where {
	case "POST www.googleapis.com/upload/youtube/v3/videos":
		session := &fakeSession{}
		if err := json.NewDecoder(r.Body).Decode(&session.resource); err != nil {
			f.t.Error(err)
		}
		session.size, _ = strconv.ParseInt(r.Header.Get("X-Upload-Content-Length"), 10, 64)
		id := fmt.Sprintf("session-%d", len(f.sessions)+1)
		f.sessions[id] = session
		w.Header().Set("Location", "https://www.googleapis.com/upload/youtube/v3/videos?uploadType=resumable&upload_id="+id)
	case "PUT www.googleapis.com/upload/youtube/v3/videos":
		f.put(w, r)
	case "POST www.googleapis.com/upload/youtube/v3/thumbnails/set":
		if f.refuseThumb {
			f.refuseThumb = false
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":{"code":403,"message":"No custom thumbnails.","errors":[{"reason":"forbidden"}]}}`)
			return
		}
		for _, video := range f.videos {
			if video.id == r.URL.Query().Get("videoId") {
				video.thumbnail, _ = io.ReadAll(r.Body)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	default:
		f.t.Errorf("unexpected request %s", where)
		w.WriteHeader(http.StatusTeapot)
	}
}

func (f *fakeYouTube) signIn(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		f.t.Error(err)
	}
	for field, want := range map[string]string{"client_id": "the-client", "client_secret": "the-secret", "refresh_token": "the-refresh", "grant_type": "refresh_token"} {
		if got := r.PostForm.Get(field); got != want {
			f.t.Errorf("sign-in field %s = %q, want %q", field, got, want)
		}
	}
	if f.signInError != "" {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, f.signInError)
		return
	}
	fmt.Fprint(w, `{"access_token":"access-token","expires_in":3599,"scope":"https://www.googleapis.com/auth/youtube.upload","token_type":"Bearer"}`)
}

func (f *fakeYouTube) put(w http.ResponseWriter, r *http.Request) {
	session := f.sessions[r.URL.Query().Get("upload_id")]
	if session == nil || f.forget {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	asked := r.Header.Get("Content-Range")
	f.sends = append(f.sends, asked)
	if asked != fmt.Sprintf("bytes */%d", session.size) {
		if want := fmt.Sprintf("bytes %d-%d/%d", len(session.data), session.size-1, session.size); asked != want {
			f.t.Errorf("Content-Range = %q, want %q", asked, want)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body := io.Reader(r.Body)
		if len(f.dropAfter) != 0 {
			body = io.LimitReader(r.Body, f.dropAfter[0])
			f.dropAfter = f.dropAfter[1:]
		}
		part, _ := io.ReadAll(body)
		session.data = append(session.data, part...)
		if int64(len(session.data)) < session.size {
			panic(http.ErrAbortHandler)
		}
	}
	if int64(len(session.data)) < session.size {
		if len(session.data) != 0 {
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(session.data)-1))
		}
		w.WriteHeader(http.StatusPermanentRedirect)
		session.data = append(session.data, session.late...)
		session.late = nil
		return
	}
	if session.video == nil {
		session.video = &fakeVideo{id: fmt.Sprintf("newvideo%03d", len(f.videos)+1), data: session.data, resource: session.resource}
		f.videos = append(f.videos, session.video)
	}
	if f.loseAnswer {
		f.loseAnswer = false
		panic(http.ErrAbortHandler)
	}
	fmt.Fprintf(w, `{"id":%q,"snippet":{"channelId":"UCtomatoes"},"status":{"privacyStatus":%q}}`, session.video.id, session.resource.Status.PrivacyStatus)
}

// between looks at or changes the fake between requests.
func (f *fakeYouTube) between(do func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	do()
}

// onlyVideo fails unless exactly one video was ever made.
func (f *fakeYouTube) onlyVideo() *fakeVideo {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.videos) != 1 {
		f.t.Fatalf("YouTube has %d videos, want 1; requests: %s", len(f.videos), strings.Join(f.sends, "; "))
	}
	return f.videos[0]
}

func (f *fakeYouTube) nothingSent() {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sessions) != 0 || len(f.videos) != 0 {
		f.t.Fatalf("%d uploads were started, want none", len(f.sessions))
	}
}
