# Entropost CLI

Send email and manage sending domains on [Entropost](https://entropost.com) from a shell.

```sh
brew install entro314-labs/tap/entropost
# or
go install github.com/entro314-labs/entropost-cli/cmd/entropost@latest
```

Prebuilt archives for macOS, Linux and Windows are on the
[releases page](https://github.com/entro314-labs/entropost-cli/releases).

## Two credentials

The API has two doors, and so does the CLI:

- **An API key** (`eptx_…`) sends mail and reads the send log. A key belongs to one domain and has
  its own budget. Pass it with `--api-key` or set `ENTROPOST_API_KEY`. Create keys in the dashboard
  under Settings → Sending API → API keys.
- **A login** manages domains, keys and webhooks. `entropost login` opens the browser, you approve
  the CLI, and it keeps the login in its config file (`entropost status` shows where). The
  connection appears under Settings → Devices → Agent connections, where you can revoke it.

A login cannot create API keys: no connected app can mint credentials. List and revoke them here,
create them in the dashboard.

## Sending

```sh
export ENTROPOST_API_KEY=eptx_…

entropost send --from "Acme <receipts@acme.com>" --to ada@example.org \
  --subject "Your receipt" --html-file receipt.html --text "Thanks for your order." \
  --tag category=receipt --idempotency-key order-1042

# Later, at most 30 days ahead; cancel with `entropost sends cancel ID`
entropost send … --at 2026-12-01T09:00:00Z

# Up to 100 at once from a JSON array (- reads stdin)
entropost batch messages.json
```

`batch` reads the API's field names: `from`, `to`, `cc`, `bcc`, `reply_to`, `subject`, `text`,
`html`, `tags` (`[{"name", "value"}]`) and `scheduled_at`.

## The send log

A full-access key reads every send of its domain:

```sh
entropost sends list --last-event email.bounced --tag category=receipt -q ada
entropost sends get 0193…
entropost sends cancel 0193…
```

## Domains, keys and webhooks

```sh
entropost login

entropost domains add acme.com --sending-only   # MX and SPF stay where they are
entropost domains dns acme.com                  # the records to publish (--zone-file for BIND)
entropost domains check acme.com                # check DNS, update the status

entropost keys list acme.com
entropost keys revoke KEY_ID

entropost webhooks create acme.com --url https://acme.com/hooks/entropost --event email.delivered,email.bounced
entropost webhooks list acme.com
entropost webhooks secret WEBHOOK_ID [--rotate]
entropost webhooks delete WEBHOOK_ID
```

Domains are named by their name or their id.

## Checking a webhook delivery

`webhooks verify` checks a saved delivery's signature locally (Standard Webhooks) and prints the
event:

```sh
entropost webhooks verify --secret "$ENTROPOST_WEBHOOK_SECRET" --payload body.json \
  -H "webhook-id: msg_…" -H "webhook-timestamp: 1764540000" -H "webhook-signature: v1,…"
```

## Options

| Flag         | Environment          | Default                     |
| ------------ | -------------------- | --------------------------- |
| `--base-url` | `ENTROPOST_BASE_URL` | `https://api.entropost.com` |
| `--api-key`  | `ENTROPOST_API_KEY`  |                             |
| `--json`     |                      | print the API's JSON answer |
|              | `ENTROPOST_CONFIG`   | the user config directory   |

A self-hosted deployment works the same way with `--base-url`; logins are kept per API host.

## Related

- SDKs: [Node](https://github.com/entro314-labs/entropost-node),
  [Go](https://github.com/entro314-labs/entropost-go),
  [Python](https://github.com/entro314-labs/entropost-python),
  [PHP](https://github.com/entro314-labs/entropost-php)

## License

MIT
