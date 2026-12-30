package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/meoyawn/clis/dns-shop/internal/service"
	"github.com/meoyawn/clis/dns-shop/internal/webview"
)

// Main runs the command-line application. The web view's loop starts on the
// main goroutine only when auth login or hidden protection renewal needs it.
func Main() { os.Exit(webview.Run(runMain)) }

func runMain() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := Run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, service.Name+":", err)
		return 1
	}
	return 0
}
