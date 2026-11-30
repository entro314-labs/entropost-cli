package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"

	entropost "github.com/entro314-labs/entropost-go"
	"github.com/spf13/cobra"
)

type sendFlags struct {
	from, replyTo, subject string
	to, cc, bcc            []string
	text, textFile         string
	html, htmlFile         string
	attach, tags           []string
	at, idempotencyKey     string
}

func (g *globals) sendCommand() *cobra.Command {
	var f sendFlags
	cmd := &cobra.Command{
		Use:   "send",
		Short: "Send one email with an API key",
		Example: `  entropost send --from "Acme <receipts@acme.com>" --to ada@example.org \
    --subject "Your receipt" --html-file receipt.html --tag category=receipt`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			params, err := f.params()
			if err != nil {
				return err
			}
			client, err := g.sdk()
			if err != nil {
				return err
			}
			var opts []entropost.SendOption
			if f.idempotencyKey != "" {
				opts = append(opts, entropost.WithIdempotencyKey(f.idempotencyKey))
			}
			result, err := client.Emails.Send(cmd.Context(), params, opts...)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if g.json {
				return printJSON(out, result)
			}
			fmt.Fprintf(out, "%s  %s\n", result.ID, result.Status)
			if result.Warning != "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s (do not send it again)\n", result.Warning)
			}
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.from, "from", "", `sender, "Name <address>" or an address on the key's domain (required)`)
	fl.StringSliceVar(&f.to, "to", nil, "recipient (repeat or comma-separate)")
	fl.StringSliceVar(&f.cc, "cc", nil, "copy recipient")
	fl.StringSliceVar(&f.bcc, "bcc", nil, "blind copy recipient")
	fl.StringVar(&f.replyTo, "reply-to", "", "Reply-To address")
	fl.StringVar(&f.subject, "subject", "", "subject")
	fl.StringVar(&f.text, "text", "", "plain-text body")
	fl.StringVar(&f.textFile, "text-file", "", "read the plain-text body from a file (- for stdin)")
	fl.StringVar(&f.html, "html", "", "HTML body")
	fl.StringVar(&f.htmlFile, "html-file", "", "read the HTML body from a file (- for stdin)")
	fl.StringArrayVar(&f.attach, "attach", nil, "attach a file (repeat)")
	fl.StringArrayVar(&f.tags, "tag", nil, "tag as name=value (repeat, up to 10)")
	fl.StringVar(&f.at, "at", "", "send later: RFC 3339 time, at most 30 days ahead")
	fl.StringVar(&f.idempotencyKey, "idempotency-key", "", "the same key within 24 hours sends once")
	_ = cmd.MarkFlagRequired("from")
	return cmd
}

func (f sendFlags) params() (entropost.SendParams, error) {
	p := entropost.SendParams{
		From:    entropost.ParseAddress(f.from),
		To:      addresses(f.to),
		CC:      addresses(f.cc),
		BCC:     addresses(f.bcc),
		Subject: f.subject,
	}
	if f.replyTo != "" {
		a := entropost.ParseAddress(f.replyTo)
		p.ReplyTo = &a
	}
	if len(p.To)+len(p.CC)+len(p.BCC) == 0 {
		return p, errors.New("give at least one of --to, --cc or --bcc")
	}
	var err error
	if p.Text, err = bodyFrom(f.text, f.textFile, "text"); err != nil {
		return p, err
	}
	if p.HTML, err = bodyFrom(f.html, f.htmlFile, "html"); err != nil {
		return p, err
	}
	if p.Text == "" && p.HTML == "" {
		return p, errors.New("give a body: --text, --text-file, --html or --html-file")
	}
	for _, path := range f.attach {
		content, err := os.ReadFile(path)
		if err != nil {
			return p, fmt.Errorf("attach %s: %w", path, err)
		}
		p.Attachments = append(p.Attachments, entropost.Attachment{
			Filename:    filepath.Base(path),
			Content:     content,
			ContentType: mime.TypeByExtension(filepath.Ext(path)),
		})
	}
	if p.Tags, err = parseTags(f.tags); err != nil {
		return p, err
	}
	if f.at != "" {
		at, err := time.Parse(time.RFC3339, f.at)
		if err != nil {
			return p, fmt.Errorf("--at must be an RFC 3339 time such as 2026-12-01T09:00:00Z: %w", err)
		}
		p.ScheduledAt = &at
	}
	return p, nil
}

func addresses(values []string) []entropost.Address {
	out := make([]entropost.Address, 0, len(values))
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			out = append(out, entropost.ParseAddress(v))
		}
	}
	return out
}

func bodyFrom(inline, path, name string) (string, error) {
	if inline != "" && path != "" {
		return "", fmt.Errorf("give --%s or --%s-file, not both", name, name)
	}
	if path == "" {
		return inline, nil
	}
	var data []byte
	var err error
	if path == "-" {
		data, err = readAllStdin()
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return "", fmt.Errorf("read --%s-file: %w", name, err)
	}
	return string(data), nil
}

func readAllStdin() ([]byte, error) {
	return io.ReadAll(os.Stdin)
}

func parseTags(values []string) ([]entropost.Tag, error) {
	tags := make([]entropost.Tag, 0, len(values))
	for _, v := range values {
		name, value, ok := strings.Cut(v, "=")
		if !ok || name == "" || value == "" {
			return nil, fmt.Errorf("tag %q must be name=value", v)
		}
		tags = append(tags, entropost.Tag{Name: name, Value: value})
	}
	return tags, nil
}

// batchMessage is one message of a batch file, in the API's field names.
// Addresses are "Name <address>" strings or bare addresses.
type batchMessage struct {
	From        string          `json:"from"`
	To          []string        `json:"to"`
	CC          []string        `json:"cc"`
	BCC         []string        `json:"bcc"`
	ReplyTo     string          `json:"reply_to"`
	Subject     string          `json:"subject"`
	Text        string          `json:"text"`
	HTML        string          `json:"html"`
	Tags        []entropost.Tag `json:"tags"`
	ScheduledAt *time.Time      `json:"scheduled_at"`
}

func (g *globals) batchCommand() *cobra.Command {
	var idempotencyKey string
	cmd := &cobra.Command{
		Use:   "batch FILE",
		Short: "Send up to 100 emails from a JSON array (- reads stdin)",
		Long: `Send up to 100 emails in one request. FILE holds a JSON array of messages:

  [{"from": "Acme <hi@acme.com>", "to": ["ada@example.org"], "subject": "Hi", "text": "..."}]

Fields: from, to, cc, bcc, reply_to, subject, text, html, tags ([{"name","value"}]),
scheduled_at (RFC 3339). Each message succeeds or fails on its own.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var data []byte
			var err error
			if args[0] == "-" {
				data, err = readAllStdin()
			} else {
				data, err = os.ReadFile(args[0])
			}
			if err != nil {
				return fmt.Errorf("read %s: %w", args[0], err)
			}
			var messages []batchMessage
			if err := json.Unmarshal(data, &messages); err != nil {
				return fmt.Errorf("%s must be a JSON array of messages: %w", args[0], err)
			}
			params := make([]entropost.SendParams, 0, len(messages))
			for _, m := range messages {
				p := entropost.SendParams{
					From: entropost.ParseAddress(m.From), To: addresses(m.To), CC: addresses(m.CC), BCC: addresses(m.BCC),
					Subject: m.Subject, Text: m.Text, HTML: m.HTML, Tags: m.Tags, ScheduledAt: m.ScheduledAt,
				}
				if m.ReplyTo != "" {
					a := entropost.ParseAddress(m.ReplyTo)
					p.ReplyTo = &a
				}
				params = append(params, p)
			}
			client, err := g.sdk()
			if err != nil {
				return err
			}
			var opts []entropost.SendOption
			if idempotencyKey != "" {
				opts = append(opts, entropost.WithIdempotencyKey(idempotencyKey))
			}
			result, err := client.Emails.Batch(cmd.Context(), params, opts...)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if g.json {
				return printJSON(out, result)
			}
			rows := make([][]string, 0, len(result.Data))
			failed := 0
			for _, item := range result.Data {
				switch {
				case item.Error != nil:
					failed++
					rows = append(rows, []string{fmt.Sprint(item.Index), "-", "error", item.Error.Code + ": " + item.Error.Message})
				case item.Result != nil:
					rows = append(rows, []string{fmt.Sprint(item.Index), item.Result.ID, string(item.Result.Status), item.Result.Warning})
				}
			}
			if err := table(out, []string{"INDEX", "ID", "STATUS", "NOTE"}, rows); err != nil {
				return err
			}
			if failed > 0 {
				return fmt.Errorf("%d of %d messages were not sent", failed, len(result.Data))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "the same key within 24 hours sends the batch once")
	return cmd
}

func (g *globals) sendsCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "sends", Short: "Read and cancel sends (needs a full-access API key)"}

	var list entropost.ListParams
	var tag string
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List the key's domain's sends, newest first",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if tag != "" {
				tags, err := parseTags([]string{tag})
				if err != nil {
					return err
				}
				list.Tag = &tags[0]
			}
			client, err := g.sdk()
			if err != nil {
				return err
			}
			page, err := client.Emails.List(cmd.Context(), list)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if g.json {
				return printJSON(out, page)
			}
			rows := make([][]string, 0, len(page.Sends))
			for _, s := range page.Sends {
				rows = append(rows, []string{s.ID, s.CreatedAt.Local().Format("2006-01-02 15:04"), string(s.Status), orDash(string(s.LastEvent)), strings.Join(s.To, ","), s.Subject})
			}
			if err := table(out, []string{"ID", "CREATED", "STATUS", "LAST EVENT", "TO", "SUBJECT"}, rows); err != nil {
				return err
			}
			if page.NextCursor != "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "more: --cursor %s\n", page.NextCursor)
			}
			return nil
		},
	}
	lf := listCmd.Flags()
	lf.StringVar((*string)(&list.LastEvent), "last-event", "", "keep sends whose latest event is this type (none: no event yet)")
	lf.StringVar(&list.KeyID, "key-id", "", "keep sends made with this key")
	lf.StringVar(&tag, "tag", "", "keep sends with this tag (name=value)")
	lf.StringVarP(&list.Q, "query", "q", "", "match subject, From or any recipient")
	lf.IntVar(&list.Limit, "limit", 0, "page size, 1 to 100 (default 50)")
	lf.StringVar(&list.Cursor, "cursor", "", "next page's cursor")

	getCmd := &cobra.Command{
		Use:   "get ID",
		Short: "Show one send with its timeline and deliveries",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := g.sdk()
			if err != nil {
				return err
			}
			send, err := client.Emails.Get(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if g.json {
				return printJSON(out, send)
			}
			fmt.Fprintf(out, "%s  %s\nFrom:    %s\nTo:      %s\nSubject: %s\nKey:     %s\n\n", send.ID, send.Status, send.From, strings.Join(send.To, ", "), send.Subject, send.KeyName)
			rows := make([][]string, 0, len(send.Events))
			for _, e := range send.Events {
				rows = append(rows, []string{e.OccurredAt.Local().Format("2006-01-02 15:04:05"), string(e.Type), orDash(e.Recipient), e.Detail})
			}
			return table(out, []string{"WHEN", "EVENT", "RECIPIENT", "DETAIL"}, rows)
		},
	}

	cancelCmd := &cobra.Command{
		Use:   "cancel ID",
		Short: "Cancel a scheduled send",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := g.sdk()
			if err != nil {
				return err
			}
			send, err := client.Emails.Cancel(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), send)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s  %s\n", send.ID, send.Status)
			return nil
		},
	}

	cmd.AddCommand(listCmd, getCmd, cancelCmd)
	return cmd
}
