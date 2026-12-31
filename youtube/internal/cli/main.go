package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/meoyawn/clis/youtube/internal/service"
)

func Main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	client := service.NewClient(service.HTTPClient(2*time.Minute), service.Waits(), os.Stderr)
	if err := run(ctx, os.Args[1:], client, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "youtube:", err)
		os.Exit(1)
	}
}
