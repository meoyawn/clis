package cli

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/meoyawn/clis/megastroy/internal/webview"
)

// Main runs the command-line application. The system web view's loop starts
// on the main goroutine only if a command needs to renew DDoS-Guard clearance.
func Main() {
	os.Exit(webview.Run(runMain))
}

func runMain() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := Run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		reportError(err, os.Stderr)
		return 1
	}
	return 0
}
