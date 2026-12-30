// Package webview uses the system web engine (WKWebView on macOS, WebView2 on
// Windows, WebKitGTK on Linux) to show the storefront for an explicit login and
// to let Qrator's own script run unmodified in a hidden window when the saved
// clearance is missing or stale. The CLI only reads the cookies the engine
// received; it never computes or forges the check.
package webview

import (
	"context"
	"errors"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
)

// gate starts the application loop the first time a command needs it.
var gate struct {
	once    sync.Once
	request chan struct{}
	ready   chan struct{}
	mu      sync.Mutex
	err     error
}

var errUnavailable = errors.New("no system web view is available on this machine")

// Run runs command and, only if it asks for the web view, the native
// application loop on the calling goroutine, which must be the main one.
// It returns command's exit code.
func Run(command func() int) int {
	gate.request, gate.ready = make(chan struct{}), make(chan struct{})
	done := make(chan int, 1)
	go func() { done <- command() }()
	select {
	case code := <-done:
		return code
	case <-gate.request:
	}
	if !mygo.WebViewAvailable() {
		gate.mu.Lock()
		gate.err = errUnavailable
		gate.mu.Unlock()
		close(gate.ready)
		return <-done
	}
	go func() { os.Exit(<-done) }()
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	var readyOnce sync.Once
	mygo.App.WhenReady(func() { readyOnce.Do(func() { close(gate.ready) }) })
	err := mygo.App.Run()
	if err == nil {
		err = errors.New("the web view application loop ended")
	}
	gate.mu.Lock()
	gate.err = err
	gate.mu.Unlock()
	readyOnce.Do(func() { close(gate.ready) })
	return <-done
}

func start(ctx context.Context) error {
	if gate.request == nil {
		return errors.New("web view used outside webview.Run")
	}
	gate.once.Do(func() { close(gate.request) })
	select {
	case <-gate.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	gate.mu.Lock()
	defer gate.mu.Unlock()
	return gate.err
}

// Cookies loads origin in a hidden web view with a fresh in-memory session
// and returns that session's cookies for origin once the site has served a
// page to a load that already carried the cookie named ready. A challenge
// page, served before that cookie exists, never counts, so the result does
// not depend on how the site names or versions its scripts.
// Nothing is written to disk.
func Cookies(ctx context.Context, origin, ready string) ([]*http.Cookie, error) {
	if err := start(ctx); err != nil {
		return nil, err
	}
	session := mygo.NewEphemeralSession()
	wake := make(chan struct{}, 1)
	notify := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	var initialSettled, reloading, reloadCompleted atomic.Bool
	failed := make(chan error, 1)
	var w *mygo.Window
	mygo.RunOnMain(func() {
		w = mygo.NewWindow(mygo.WindowOptions{Width: 1024, Height: 768, Hidden: true, SkipTaskbar: true,
			Page: mygo.PageOptions{Untrusted: true, Session: session}})
		page := w.Page()
		// A challenge page's script can set its clearance cookie after the
		// document parsed without starting a navigation mygo reports. Once
		// the first page is ready and the cookie exists, load origin once
		// more; then wait for that page to commit or be DOM-ready. A finished
		// load is not required: storefront analytics and beacons can keep the
		// hidden page loading indefinitely.
		page.OnDidNavigate(func(string) {
			if reloading.Load() {
				reloadCompleted.Store(true)
			}
			notify()
		})
		page.OnDOMReady(func() {
			initialSettled.Store(true)
			if reloading.Load() {
				reloadCompleted.Store(true)
			}
			notify()
		})
		page.OnDidFinishLoad(func() {
			initialSettled.Store(true)
			notify()
		})
		page.OnDidFailLoad(func(e *mygo.LoadError) {
			select {
			case failed <- e:
			default:
			}
		})
		if err := page.LoadURL(origin); err != nil {
			select {
			case failed <- err:
			default:
			}
		}
	})
	defer mygo.RunOnMain(func() { w.Close() })
	hasReady := func(list []mygo.Cookie) bool {
		for _, c := range list {
			if c.Name == ready && c.Value != "" {
				return true
			}
		}
		return false
	}
	listCookies := func() ([]*http.Cookie, bool, error) {
		list, err := session.Cookies.List(mygo.CookieFilter{URL: origin})
		if err != nil {
			return nil, false, err
		}
		if !hasReady(list) {
			return nil, false, nil
		}
		cookies := make([]*http.Cookie, 0, len(list))
		for _, c := range list {
			cookies = append(cookies, &http.Cookie{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path, Expires: c.Expires, Secure: c.Secure, HttpOnly: c.HTTPOnly})
		}
		return cookies, true, nil
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case err := <-failed:
			return nil, err
		case <-wake:
		case <-ticker.C:
		}
		cookies, has, err := listCookies()
		if err != nil {
			return nil, err
		}
		if !reloading.Load() {
			if initialSettled.Load() && has {
				reloading.Store(true)
				if err := w.Page().LoadURL(origin); err != nil {
					return nil, err
				}
			}
			continue
		}
		if reloadCompleted.Load() && has {
			return cookies, nil
		}
	}
}

// Timeout bounds one renewal; the site's check normally finishes in seconds.
const Timeout = 30 * time.Second

// Visit is what the engine holds when the person closes the window.
type Visit struct {
	UserAgent string
	Cookies   []*http.Cookie
}

// Login shows origin in a window with a fresh in-memory session, waits for the
// person to close it, and returns that session's cookies for origin. Nothing
// is written to disk.
func Login(ctx context.Context, title, origin string) (Visit, error) {
	if err := start(ctx); err != nil {
		return Visit{}, err
	}
	session := mygo.NewEphemeralSession()
	closing := make(chan struct{}, 1)
	failed := make(chan error, 1)
	var w *mygo.Window
	mygo.RunOnMain(func() {
		mygo.App.SetActivationPolicy(mygo.ActivationPolicyRegular)
		w = mygo.NewWindow(mygo.WindowOptions{Title: title, Width: 1100, Height: 800,
			Page: mygo.PageOptions{Untrusted: true, Session: session}})
		// Keep the engine alive until its cookies are read.
		w.OnClose(func(e *mygo.CloseEvent) {
			e.PreventDefault()
			select {
			case closing <- struct{}{}:
			default:
			}
		})
		if err := w.Page().LoadURL(origin); err != nil {
			failed <- err
		}
	})
	defer mygo.RunOnMain(func() { w.Destroy() })
	select {
	case <-ctx.Done():
		return Visit{}, ctx.Err()
	case err := <-failed:
		return Visit{}, err
	case <-closing:
	}
	list, err := session.Cookies.List(mygo.CookieFilter{URL: origin})
	if err != nil {
		return Visit{}, err
	}
	var visit Visit
	agent, err := w.Page().EvalContext(ctx, "navigator.userAgent")
	if err != nil {
		return Visit{}, err
	}
	visit.UserAgent, _ = agent.(string)
	for _, c := range list {
		visit.Cookies = append(visit.Cookies, &http.Cookie{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path, Expires: c.Expires, Secure: c.Secure, HttpOnly: c.HTTPOnly})
	}
	return visit, nil
}
