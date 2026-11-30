// Package rest calls the Entropost API's account routes (/v1/local/...) with
// the CLI's OAuth login, refreshing the access token when it has expired.
package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/entro314-labs/entropost-cli/internal/config"
	"github.com/entro314-labs/entropost-cli/internal/oauth"
)

// ErrNotLoggedIn is returned when no login is stored for the host.
var ErrNotLoggedIn = errors.New("not logged in: run `entropost login`")

// Client is a signed-in API host.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client
	cfg        *config.File
	now        func() time.Time
}

// New loads the stored login for baseURL.
func New(baseURL string) (*Client, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	// A login without tokens is a logged-out host that keeps its client id.
	if login, ok := cfg.Logins[baseURL]; !ok || login.AccessToken == "" {
		return nil, ErrNotLoggedIn
	}
	return &Client{BaseURL: baseURL, HTTPClient: http.DefaultClient, cfg: cfg, now: time.Now}, nil
}

// Do sends a request and returns the raw JSON answer. A non-2xx answer is an
// error carrying the API's message.
func (c *Client) Do(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	token, err := c.accessToken(ctx)
	if err != nil {
		return nil, err
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("%s %s: read answer: %w", method, path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, apiError(resp.StatusCode, data)
	}
	return data, nil
}

func apiError(status int, data []byte) error {
	var body struct {
		Error string `json:"error"`
	}
	message := strings.TrimSpace(string(data))
	if json.Unmarshal(data, &body) == nil && body.Error != "" {
		message = body.Error
	}
	switch status {
	case http.StatusUnauthorized:
		return fmt.Errorf("%s (HTTP 401): run `entropost login` again", message)
	default:
		return fmt.Errorf("%s (HTTP %d)", message, status)
	}
}

// accessToken returns the stored token, refreshing it first when it expires
// within a minute.
func (c *Client) accessToken(ctx context.Context) (string, error) {
	login, ok := c.cfg.Logins[c.BaseURL]
	if !ok {
		return "", ErrNotLoggedIn
	}
	if c.now().Add(time.Minute).Before(login.ExpiresAt) {
		return login.AccessToken, nil
	}
	if login.RefreshToken == "" {
		return "", fmt.Errorf("the login has expired: run `entropost login`")
	}
	flow := oauth.Flow{BaseURL: c.BaseURL, HTTPClient: c.HTTPClient}
	tokens, err := flow.Refresh(ctx, login.ClientID, login.RefreshToken)
	if err != nil {
		return "", fmt.Errorf("refresh the login (run `entropost login` if this persists): %w", err)
	}
	c.cfg.Logins[c.BaseURL] = Apply(login, tokens, c.now())
	if err := c.cfg.Save(); err != nil {
		return "", err
	}
	return tokens.AccessToken, nil
}

// Apply stores fresh tokens on a login.
func Apply(login config.Login, tokens oauth.Tokens, now time.Time) config.Login {
	login.AccessToken = tokens.AccessToken
	if tokens.RefreshToken != "" {
		login.RefreshToken = tokens.RefreshToken
	}
	login.ExpiresAt = now.Add(time.Duration(tokens.ExpiresIn) * time.Second)
	if tokens.Scope != "" {
		login.Scope = tokens.Scope
	}
	return login
}
