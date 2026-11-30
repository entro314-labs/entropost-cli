// Package cli is the entropost command tree.
//
// Two credentials, as the API has them. Sending and the send log use an API
// key (eptx_..., from --api-key or ENTROPOST_API_KEY): a key is scoped to one
// domain and carries its own budget. Domains, keys and webhooks are account
// routes: `entropost login` signs in through the browser and the CLI keeps
// that OAuth login in its config file.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	entropost "github.com/entro314-labs/entropost-go"
	"github.com/spf13/cobra"

	"github.com/entro314-labs/entropost-cli/internal/config"
	"github.com/entro314-labs/entropost-cli/internal/rest"
)

// BuildInfo is stamped by the release build.
type BuildInfo struct {
	Version string
	Commit  string
	Date    string
}

type globals struct {
	baseURL string
	apiKey  string
	json    bool
	build   BuildInfo
}

// NewRoot builds the command tree.
func NewRoot(build BuildInfo) *cobra.Command {
	g := &globals{build: build}
	root := &cobra.Command{
		Use:           "entropost",
		Short:         "Send email and manage sending domains on Entropost",
		Version:       fmt.Sprintf("%s (%s, %s)", build.Version, build.Commit, build.Date),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringVar(&g.baseURL, "base-url", envOr("ENTROPOST_BASE_URL", config.DefaultBaseURL), "API base URL (env ENTROPOST_BASE_URL)")
	root.PersistentFlags().StringVar(&g.apiKey, "api-key", "", "API key for sending and the send log (env ENTROPOST_API_KEY)")
	root.PersistentFlags().BoolVar(&g.json, "json", false, "print the API's JSON answer")

	root.AddCommand(
		g.loginCommand(),
		g.logoutCommand(),
		g.statusCommand(),
		g.sendCommand(),
		g.batchCommand(),
		g.sendsCommand(),
		g.domainsCommand(),
		g.keysCommand(),
		g.webhooksCommand(),
	)
	return root
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func (g *globals) base() string { return strings.TrimRight(g.baseURL, "/") }

// sdk returns the API-key client.
func (g *globals) sdk() (*entropost.Client, error) {
	key := g.apiKey
	if key == "" {
		key = os.Getenv("ENTROPOST_API_KEY")
	}
	if key == "" {
		return nil, errors.New("no API key: pass --api-key or set ENTROPOST_API_KEY (create one in Settings → Sending API)")
	}
	return entropost.NewClient(key, entropost.WithBaseURL(g.base())), nil
}

// account returns the logged-in client.
func (g *globals) account() (*rest.Client, error) {
	return rest.New(g.base())
}

// printJSON writes v indented.
func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// printRaw re-indents a raw JSON answer.
func printRaw(w io.Writer, raw json.RawMessage) error {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return fmt.Errorf("decode answer: %w", err)
	}
	return printJSON(w, v)
}

// table writes rows under a header, tab-aligned.
func table(w io.Writer, header []string, rows [][]string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(header, "\t"))
	for _, row := range rows {
		fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	return tw.Flush()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
