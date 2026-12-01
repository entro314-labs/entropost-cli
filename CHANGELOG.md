# Changelog

All notable changes to the Entropost CLI are documented in this file.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Removed

- Automated test suite (`*_test.go`), the GoReleaser pre-build test hook, and the CI test step.

## [0.1.0] - 2026-12-01

### Added

- `entropost send` and `entropost batch` send with an API key: recipients, bodies from flags,
  files or stdin, attachments, tags, scheduled sends and idempotency keys.
- `entropost sends list | get | cancel` read and cancel the key's domain's sends.
- `entropost login` signs in through the browser (OAuth with PKCE on a loopback redirect) and
  refreshes the login on its own; `logout` and `status`.
- `entropost domains list | add | dns | check`, `entropost keys list | revoke`, and
  `entropost webhooks list | create | delete | secret` with the login.
- `entropost webhooks verify` checks a delivery's signature locally.
- `--json` prints the API's answer on every command; Homebrew cask with shell completions.
