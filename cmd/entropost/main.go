// Command entropost works the Entropost transactional email API from a shell:
// send mail, read the send log, and manage sending domains, API keys and
// webhooks.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/entro314-labs/entropost-cli/internal/cli"
)

// Set by the release build.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	root := cli.NewRoot(cli.BuildInfo{Version: version, Commit: commit, Date: date})
	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "entropost:", err)
		os.Exit(1)
	}
}
