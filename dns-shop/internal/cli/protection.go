package cli

import (
	"context"
	"net/http"

	"github.com/meoyawn/clis/dns-shop/internal/service"
	"github.com/meoyawn/clis/dns-shop/internal/webview"
)

// webviewProtection is the slow path, used only when the saved Qrator
// clearance is missing or rejected: the system web engine loads the storefront
// and runs Qrator's own check there.
func webviewProtection(ctx context.Context) ([]*http.Cookie, error) {
	ctx, cancel := context.WithTimeout(ctx, webview.Timeout)
	defer cancel()
	return webview.Cookies(ctx, service.Origin+"/", service.ProtectionCookie)
}

// renewFunc passes the site's check in a real browser engine and returns the
// cookies that engine then holds.
type renewFunc func(ctx context.Context) ([]*http.Cookie, error)
