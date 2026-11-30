package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	entropost "github.com/entro314-labs/entropost-go"
	"github.com/spf13/cobra"

	"github.com/entro314-labs/entropost-cli/internal/config"
	"github.com/entro314-labs/entropost-cli/internal/oauth"
	"github.com/entro314-labs/entropost-cli/internal/rest"
)

// ── login ────────────────────────────────────────────────────────────────

func (g *globals) loginCommand() *cobra.Command {
	var noBrowser bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in through the browser to manage domains, keys and webhooks",
		Long: `Sign in through the browser. The CLI registers itself with the API host, you
approve it on the consent screen, and it keeps the login in its config file
(` + "`entropost status`" + ` shows where). The connection is listed under Settings →
Devices → Agent connections, where it can be revoked.

Sending does not need a login: it uses an API key.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			flow := oauth.Flow{BaseURL: g.base()}
			login := cfg.Logins[g.base()]
			if login.ClientID == "" {
				if login.ClientID, err = flow.Register(cmd.Context()); err != nil {
					return err
				}
			}
			errOut := cmd.ErrOrStderr()
			tokens, err := flow.Login(cmd.Context(), login.ClientID, func(authURL string) error {
				fmt.Fprintf(errOut, "Open this page to approve the CLI:\n\n  %s\n\n", authURL)
				if !noBrowser {
					if err := openBrowser(authURL); err != nil {
						fmt.Fprintf(errOut, "(could not open a browser: %v)\n", err)
					}
				}
				fmt.Fprintln(errOut, "Waiting for the browser...")
				return nil
			})
			if err != nil {
				return err
			}
			cfg.Logins[g.base()] = rest.Apply(login, tokens, time.Now())
			if err := cfg.Save(); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Logged in to %s (scope: %s)\n", g.base(), cfg.Logins[g.base()].Scope)
			return nil
		},
	}
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "print the URL instead of opening a browser")
	return cmd
}

func openBrowser(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}

func (g *globals) logoutCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Forget the stored login for this API host",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			login, ok := cfg.Logins[g.base()]
			if !ok || login.AccessToken == "" {
				fmt.Fprintf(cmd.OutOrStdout(), "Not logged in to %s\n", g.base())
				return nil
			}
			// Keep the registered client so the next login reuses it instead
			// of registering another one with the host.
			cfg.Logins[g.base()] = config.Login{ClientID: login.ClientID}
			if err := cfg.Save(); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Logged out of %s. To end the grant itself, revoke \"%s\" in Settings → Devices → Agent connections.\n", g.base(), oauth.ClientName)
			return nil
		},
	}
}

func (g *globals) statusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the API host, the stored login and the API key in use",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			path, err := config.Path()
			if err != nil {
				return err
			}
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "API:     %s\nConfig:  %s\n", g.base(), path)
			if login, ok := cfg.Logins[g.base()]; ok && login.AccessToken != "" {
				state := "valid until " + login.ExpiresAt.Local().Format(time.DateTime)
				if time.Now().After(login.ExpiresAt) {
					state = "access token expired; refreshed on next use"
				}
				fmt.Fprintf(out, "Login:   %s (%s)\n", login.Scope, state)
			} else {
				fmt.Fprintln(out, "Login:   none (entropost login)")
			}
			key := g.apiKey
			if key == "" {
				key = os.Getenv("ENTROPOST_API_KEY")
			}
			if len(key) > 12 {
				fmt.Fprintf(out, "API key: %s…\n", key[:12])
			} else {
				fmt.Fprintln(out, "API key: none (--api-key or ENTROPOST_API_KEY)")
			}
			return nil
		},
	}
}

// ── domains ──────────────────────────────────────────────────────────────

type domain struct {
	ID          string `json:"id"`
	Domain      string `json:"domain"`
	Status      string `json:"status"`
	SendingOnly bool   `json:"sending_only"`
}

// resolveDomain accepts a domain's id or its name.
func resolveDomain(ctx context.Context, client *rest.Client, ref string) (string, error) {
	raw, err := client.Do(ctx, http.MethodGet, "/v1/local/domains", nil)
	if err != nil {
		return "", err
	}
	var body struct {
		Domains []domain `json:"domains"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return "", fmt.Errorf("decode domains: %w", err)
	}
	for _, d := range body.Domains {
		if d.ID == ref || strings.EqualFold(d.Domain, ref) {
			return d.ID, nil
		}
	}
	return "", fmt.Errorf("no domain %q among yours (entropost domains list)", ref)
}

func (g *globals) domainsCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "domains", Short: "Add and check sending domains (needs login)"}

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List your domains",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := g.account()
			if err != nil {
				return err
			}
			raw, err := client.Do(cmd.Context(), http.MethodGet, "/v1/local/domains", nil)
			if err != nil {
				return err
			}
			if g.json {
				return printRaw(cmd.OutOrStdout(), raw)
			}
			var body struct {
				Domains []domain `json:"domains"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				return fmt.Errorf("decode domains: %w", err)
			}
			rows := make([][]string, 0, len(body.Domains))
			for _, d := range body.Domains {
				kind := "mail"
				if d.SendingOnly {
					kind = "sending-only"
				}
				rows = append(rows, []string{d.ID, d.Domain, d.Status, kind})
			}
			return table(cmd.OutOrStdout(), []string{"ID", "DOMAIN", "STATUS", "KIND"}, rows)
		},
	}

	var sendingOnly bool
	var organization string
	addCmd := &cobra.Command{
		Use:   "add DOMAIN",
		Short: "Add a domain; --sending-only keeps its MX and SPF where they are",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := g.account()
			if err != nil {
				return err
			}
			body := map[string]any{"domain": args[0], "sending_only": sendingOnly}
			if organization != "" {
				body["organization_id"] = organization
			}
			raw, err := client.Do(cmd.Context(), http.MethodPost, "/v1/local/domains", body)
			if err != nil {
				return err
			}
			if g.json {
				return printRaw(cmd.OutOrStdout(), raw)
			}
			var created struct {
				Domain domain `json:"domain"`
			}
			if err := json.Unmarshal(raw, &created); err != nil {
				return fmt.Errorf("decode domain: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Added %s (%s, %s)\nNext: publish its records (entropost domains dns %s), then entropost domains check %s\n",
				created.Domain.Domain, created.Domain.ID, created.Domain.Status, created.Domain.Domain, created.Domain.Domain)
			return nil
		},
	}
	addCmd.Flags().BoolVar(&sendingOnly, "sending-only", false, "send transactional mail only: three TXT records, no MX")
	addCmd.Flags().StringVar(&organization, "organization", "", "organization id to add it under")

	checkCmd := &cobra.Command{
		Use:   "check DOMAIN",
		Short: "Check the domain's DNS and update its status",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := g.account()
			if err != nil {
				return err
			}
			id, err := resolveDomain(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			raw, err := client.Do(cmd.Context(), http.MethodPost, "/v1/local/domains/"+url.PathEscape(id)+"/validate", map[string]any{})
			if err != nil {
				return err
			}
			if g.json {
				return printRaw(cmd.OutOrStdout(), raw)
			}
			var body struct {
				Validation struct {
					DNSChecks []struct {
						Name     string   `json:"name"`
						Status   string   `json:"status"`
						Expected []string `json:"expected"`
						Observed []string `json:"observed"`
						Details  string   `json:"details"`
					} `json:"dns_checks"`
					RecommendedStatus string `json:"recommended_status"`
				} `json:"validation"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				return fmt.Errorf("decode validation: %w", err)
			}
			rows := make([][]string, 0, len(body.Validation.DNSChecks))
			for _, c := range body.Validation.DNSChecks {
				note := c.Details
				if note == "" && c.Status != "pass" && len(c.Expected) > 0 {
					note = "expected " + strings.Join(c.Expected, " | ")
				}
				rows = append(rows, []string{c.Name, c.Status, note})
			}
			if err := table(cmd.OutOrStdout(), []string{"CHECK", "STATUS", "NOTE"}, rows); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "\nStatus: %s\n", body.Validation.RecommendedStatus)
			return nil
		},
	}

	var zoneFile bool
	dnsCmd := &cobra.Command{
		Use:   "dns DOMAIN",
		Short: "Print the DNS records to publish",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := g.account()
			if err != nil {
				return err
			}
			id, err := resolveDomain(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			raw, err := client.Do(cmd.Context(), http.MethodGet, "/v1/local/domains/"+url.PathEscape(id)+"/dns/guide", nil)
			if err != nil {
				return err
			}
			if g.json {
				return printRaw(cmd.OutOrStdout(), raw)
			}
			var body struct {
				Guide struct {
					Records []struct {
						Type     string `json:"type"`
						Name     string `json:"name"`
						Value    string `json:"value"`
						Priority int    `json:"priority"`
					} `json:"records"`
					ZoneFile string `json:"zone_file"`
				} `json:"guide"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				return fmt.Errorf("decode DNS guide: %w", err)
			}
			if zoneFile {
				_, err := io.WriteString(cmd.OutOrStdout(), body.Guide.ZoneFile)
				return err
			}
			rows := make([][]string, 0, len(body.Guide.Records))
			for _, r := range body.Guide.Records {
				value := r.Value
				if r.Priority != 0 {
					value = fmt.Sprintf("%d %s", r.Priority, r.Value)
				}
				rows = append(rows, []string{r.Type, r.Name, value})
			}
			return table(cmd.OutOrStdout(), []string{"TYPE", "NAME", "VALUE"}, rows)
		},
	}
	dnsCmd.Flags().BoolVar(&zoneFile, "zone-file", false, "print the records as a BIND zone file fragment")

	cmd.AddCommand(listCmd, addCmd, checkCmd, dnsCmd)
	return cmd
}

// ── keys ─────────────────────────────────────────────────────────────────

func (g *globals) keysCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "keys",
		Short: "List and revoke API keys (needs login)",
		Long: `List and revoke a domain's API keys. Keys are created in the dashboard
(Settings → Sending API → API keys), or by a self-hosted deployment's operator
with the server binary's ` + "`admin api-key-add`" + `: a login, like any connected app,
never mints credentials.`,
	}

	listCmd := &cobra.Command{
		Use:   "list DOMAIN",
		Short: "List a domain's API keys",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := g.account()
			if err != nil {
				return err
			}
			id, err := resolveDomain(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			raw, err := client.Do(cmd.Context(), http.MethodGet, "/v1/local/domains/"+url.PathEscape(id)+"/api-keys", nil)
			if err != nil {
				return err
			}
			if g.json {
				return printRaw(cmd.OutOrStdout(), raw)
			}
			var body struct {
				Keys []struct {
					ID         string     `json:"id"`
					Name       string     `json:"name"`
					KeyPrefix  string     `json:"key_prefix"`
					Permission string     `json:"permission"`
					Rate       int        `json:"rate_limit_per_minute"`
					Daily      int        `json:"daily_limit"`
					LastUsedAt *time.Time `json:"last_used_at"`
				} `json:"api_keys"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				return fmt.Errorf("decode keys: %w", err)
			}
			rows := make([][]string, 0, len(body.Keys))
			for _, k := range body.Keys {
				used := "never"
				if k.LastUsedAt != nil {
					used = k.LastUsedAt.Local().Format("2006-01-02 15:04")
				}
				rows = append(rows, []string{k.ID, k.Name, k.KeyPrefix + "…", k.Permission, fmt.Sprintf("%d/min, %d/day", k.Rate, k.Daily), used})
			}
			return table(cmd.OutOrStdout(), []string{"ID", "NAME", "KEY", "PERMISSION", "BUDGET", "LAST USED"}, rows)
		},
	}

	revokeCmd := &cobra.Command{
		Use:   "revoke KEY_ID",
		Short: "Revoke an API key; it stops working on its next request",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := g.account()
			if err != nil {
				return err
			}
			raw, err := client.Do(cmd.Context(), http.MethodDelete, "/v1/local/api-keys/"+url.PathEscape(args[0]), nil)
			if err != nil {
				return err
			}
			if g.json {
				return printRaw(cmd.OutOrStdout(), raw)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Revoked %s\n", args[0])
			return nil
		},
	}

	cmd.AddCommand(listCmd, revokeCmd)
	return cmd
}

// ── webhooks ─────────────────────────────────────────────────────────────

func (g *globals) webhooksCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "webhooks", Short: "Manage webhooks (needs login) and verify deliveries"}

	listCmd := &cobra.Command{
		Use:   "list DOMAIN",
		Short: "List a domain's webhooks",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := g.account()
			if err != nil {
				return err
			}
			id, err := resolveDomain(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			raw, err := client.Do(cmd.Context(), http.MethodGet, "/v1/local/domains/"+url.PathEscape(id)+"/webhooks", nil)
			if err != nil {
				return err
			}
			if g.json {
				return printRaw(cmd.OutOrStdout(), raw)
			}
			var body struct {
				Webhooks []struct {
					ID      string   `json:"id"`
					URL     string   `json:"url"`
					Events  []string `json:"events"`
					Enabled bool     `json:"enabled"`
				} `json:"webhooks"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				return fmt.Errorf("decode webhooks: %w", err)
			}
			rows := make([][]string, 0, len(body.Webhooks))
			for _, w := range body.Webhooks {
				state := "enabled"
				if !w.Enabled {
					state = "disabled"
				}
				rows = append(rows, []string{w.ID, w.URL, state, strings.Join(w.Events, ",")})
			}
			return table(cmd.OutOrStdout(), []string{"ID", "URL", "STATE", "EVENTS"}, rows)
		},
	}

	var hookURL string
	var events []string
	createCmd := &cobra.Command{
		Use:   "create DOMAIN",
		Short: "Add a webhook and print its signing secret",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(events) == 0 {
				return errors.New("give at least one --event, such as email.delivered")
			}
			client, err := g.account()
			if err != nil {
				return err
			}
			id, err := resolveDomain(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			raw, err := client.Do(cmd.Context(), http.MethodPost, "/v1/local/domains/"+url.PathEscape(id)+"/webhooks",
				map[string]any{"url": hookURL, "events": events, "enabled": true})
			if err != nil {
				return err
			}
			if g.json {
				return printRaw(cmd.OutOrStdout(), raw)
			}
			var body struct {
				Webhook struct {
					ID string `json:"id"`
				} `json:"webhook"`
				Secret string `json:"secret"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				return fmt.Errorf("decode webhook: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Created %s\nSigning secret: %s\n", body.Webhook.ID, body.Secret)
			return nil
		},
	}
	createCmd.Flags().StringVar(&hookURL, "url", "", "HTTPS endpoint to deliver to (required)")
	createCmd.Flags().StringSliceVar(&events, "event", nil, "event type to deliver (repeat or comma-separate)")
	_ = createCmd.MarkFlagRequired("url")

	deleteCmd := &cobra.Command{
		Use:   "delete WEBHOOK_ID",
		Short: "Delete a webhook",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := g.account()
			if err != nil {
				return err
			}
			raw, err := client.Do(cmd.Context(), http.MethodDelete, "/v1/local/webhooks/"+url.PathEscape(args[0]), nil)
			if err != nil {
				return err
			}
			if g.json {
				return printRaw(cmd.OutOrStdout(), raw)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted %s\n", args[0])
			return nil
		},
	}

	var rotate bool
	secretCmd := &cobra.Command{
		Use:   "secret WEBHOOK_ID",
		Short: "Print a webhook's signing secret; --rotate replaces it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := g.account()
			if err != nil {
				return err
			}
			method, path := http.MethodGet, "/v1/local/webhooks/"+url.PathEscape(args[0])+"/secret"
			if rotate {
				method, path = http.MethodPost, path+"/rotate"
			}
			raw, err := client.Do(cmd.Context(), method, path, nil)
			if err != nil {
				return err
			}
			return printRaw(cmd.OutOrStdout(), raw)
		},
	}
	secretCmd.Flags().BoolVar(&rotate, "rotate", false, "issue a new secret")

	var secret, payloadFile string
	var headers []string
	verifyCmd := &cobra.Command{
		Use:   "verify",
		Short: "Check a delivery's signature locally and print the event",
		Example: `  entropost webhooks verify --secret "$ENTROPOST_WEBHOOK_SECRET" --payload body.json \
    -H "webhook-id: msg_..." -H "webhook-timestamp: 1764540000" -H "webhook-signature: v1,..."`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if secret == "" {
				secret = os.Getenv("ENTROPOST_WEBHOOK_SECRET")
			}
			if secret == "" {
				return errors.New("give --secret or set ENTROPOST_WEBHOOK_SECRET")
			}
			var payload []byte
			var err error
			if payloadFile == "-" {
				payload, err = io.ReadAll(cmd.InOrStdin())
			} else {
				payload, err = os.ReadFile(payloadFile)
			}
			if err != nil {
				return fmt.Errorf("read payload: %w", err)
			}
			h := http.Header{}
			for _, line := range headers {
				name, value, ok := strings.Cut(line, ":")
				if !ok {
					return fmt.Errorf("header %q must be Name: value", line)
				}
				h.Add(strings.TrimSpace(name), strings.TrimSpace(value))
			}
			event, err := entropost.VerifyWebhook(payload, h, secret)
			if err != nil {
				return err
			}
			return printJSON(cmd.OutOrStdout(), event)
		},
	}
	verifyCmd.Flags().StringVar(&secret, "secret", "", "signing secret, whsec_... (env ENTROPOST_WEBHOOK_SECRET)")
	verifyCmd.Flags().StringVar(&payloadFile, "payload", "-", "file holding the exact request body (- for stdin)")
	verifyCmd.Flags().StringArrayVarP(&headers, "header", "H", nil, "a delivery header, Name: value (repeat)")

	cmd.AddCommand(listCmd, createCmd, deleteCmd, secretCmd, verifyCmd)
	return cmd
}
