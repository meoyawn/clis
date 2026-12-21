package cli

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/meoyawn/clis/planeta-zdorovo/internal/webview"
)

// webviewProtection is the slow path, used only when Qrator rejects the saved
// clearance: the system web engine loads the catalog and runs Qrator's own
// check there. Ordinary requests never start the web view.
func webviewProtection(ctx context.Context) ([]*http.Cookie, error) {
	ctx, cancel := context.WithTimeout(ctx, webview.Timeout)
	defer cancel()
	return webview.Cookies(ctx, siteOrigin+"/", "qrator_jsid2")
}

func protectWith(session *authSession, fetch func(context.Context) ([]*http.Cookie, error)) func(context.Context) ([]*http.Cookie, error) {
	return func(ctx context.Context) ([]*http.Cookie, error) {
		fresh, err := fetch(ctx)
		if err != nil {
			return nil, err
		}
		return session.renewProtection(fresh)
	}
}

func protectionRenewer(session *authSession) func(context.Context) ([]*http.Cookie, error) {
	return protectWith(session, webviewProtection)
}

// verifyStoredClearance checks saved cookies with one protected search page.
// A challenge is renewed once through the hidden web view, using the same
// client path as search and id.
func verifyStoredClearance(ctx context.Context, paths appPaths, store *authStore) (*authResult, error) {
	session := &authSession{path: paths.auth, store: store}
	client, err := newClient(siteOrigin, defaultUserAgent, store.httpCookies())
	if err != nil {
		return nil, err
	}
	defer client.http.CloseIdleConnections()
	return verifyClearance(ctx, client, session, webviewProtection)
}

func verifyClearance(ctx context.Context, client *client, session *authSession, fetchProtection func(context.Context) ([]*http.Cookie, error)) (*authResult, error) {
	clearanceOnly := func(cookies []*http.Cookie) error {
		// Verification must not change the imported city selection.
		clearance := make([]*http.Cookie, 0, len(cookies))
		for _, cookie := range cookies {
			if isClearanceCookie(cookie.Name) {
				clearance = append(clearance, cookie)
			}
		}
		return session.saveCookies(clearance)
	}
	client.saveCookies = clearanceOnly
	if session.store != nil {
		client.browser = session.store.Browser
	}
	client.renewProtection = protectWith(session, fetchProtection)
	// Search is protected even without city cookies and never redirects
	// because of a stale city selection.
	_, checkErr := client.get(ctx, client.base.ResolveReference(&url.URL{Path: "/search/", RawQuery: "q="}))
	updated, loadErr := loadAuth(session.path)
	if loadErr != nil {
		if checkErr != nil {
			return nil, checkErr
		}
		return nil, loadErr
	}
	now := time.Now().UTC()
	result := updated.summary(session.path)
	result.CheckedAt = &now
	result.HTTPRequests = client.requests
	if checkErr != nil {
		result.Warnings = append(result.Warnings, "Online clearance check failed: "+checkErr.Error())
		return result, checkErr
	}
	result.Verified = true
	return result, nil
}
