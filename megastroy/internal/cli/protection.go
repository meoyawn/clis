package cli

import (
	"context"
	"net/http"

	megastroy "github.com/meoyawn/clis/megastroy/internal/service"
	"github.com/meoyawn/clis/megastroy/internal/webview"
)

// webviewProtection is the slow path, used only when DDoS-Guard rejects the
// saved anonymous cookies: the system web engine loads the catalog and runs
// DDoS-Guard's own check there. ddg_last_challenge is written only after the
// challenge script finishes, so reloading when it appears gets the storefront
// instead of restarting an unfinished check. Ordinary requests never start the
// web view.
func webviewProtection(ctx context.Context) ([]*http.Cookie, error) {
	ctx, cancel := context.WithTimeout(ctx, webview.Timeout)
	defer cancel()
	return webview.Cookies(ctx, megastroy.Origin+"/", "ddg_last_challenge")
}
