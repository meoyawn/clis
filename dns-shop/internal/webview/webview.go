// Package webview shows the storefront in a window of the system web engine
// (WKWebView on macOS, WebView2 on Windows, WebKitGTK on Linux) so that a
// person can complete the site's check and choose a city without an external
// browser. It opens only for an explicit login and never passes a check itself.
package webview

import (
	"context"
	"errors"
	"net/http"
	"os"
	"sync"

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
