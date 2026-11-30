// Package oauth signs the CLI in to an Entropost API host as a public OAuth
// 2.1 client: it registers itself (RFC 7591), opens the consent page in the
// browser, receives the code on a loopback redirect, and trades it for
// tokens with PKCE (S256). The host's own authorization server issues the
// tokens; the grant shows up in Settings → Devices → Agent connections and is
// revoked there.
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Scope is what the CLI asks for: sending domains, API keys, webhooks and
// the send log of domains the person administers.
const Scope = "transactional"

// ClientName is how the grant is named on the consent screen and in
// Settings.
const ClientName = "Entropost CLI"

// Tokens is what the token endpoint answers.
type Tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
}

// Flow carries one host's endpoints.
type Flow struct {
	BaseURL    string
	HTTPClient *http.Client
}

// Register registers the CLI as a public client whose redirect is the
// loopback callback. The host ignores the port when matching loopback
// redirects, so one registration serves every later login.
func (f Flow) Register(ctx context.Context) (string, error) {
	body, err := json.Marshal(map[string]any{
		"client_name":                ClientName,
		"redirect_uris":              []string{"http://127.0.0.1/callback"},
		"application_type":           "native",
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code", "refresh_token"},
	})
	if err != nil {
		return "", fmt.Errorf("encode registration: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.BaseURL+"/oauth/register", strings.NewReader(string(body)))
	if err != nil {
		return "", fmt.Errorf("register client: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	var out struct {
		ClientID string `json:"client_id"`
	}
	if err := f.do(req, http.StatusCreated, &out); err != nil {
		return "", fmt.Errorf("register client: %w", err)
	}
	if out.ClientID == "" {
		return "", errors.New("register client: the host answered without a client_id")
	}
	return out.ClientID, nil
}

// Login runs the browser half: it listens on a loopback port, hands the
// authorization URL to open, waits for the redirect and exchanges the code.
func (f Flow) Login(ctx context.Context, clientID string, open func(authURL string) error) (Tokens, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Tokens{}, fmt.Errorf("listen for the browser's redirect: %w", err)
	}
	defer listener.Close()
	redirectURI := fmt.Sprintf("http://%s/callback", listener.Addr().String())

	verifier := randomString(32)
	state := randomString(16)
	challenge := sha256.Sum256([]byte(verifier))
	query := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {Scope},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}
	authURL := f.BaseURL + "/oauth/authorize?" + query.Encode()

	type result struct {
		code string
		err  error
	}
	results := make(chan result, 1)
	server := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/callback" {
				http.NotFound(w, r)
				return
			}
			q := r.URL.Query()
			var res result
			switch {
			case q.Get("state") != state:
				res.err = errors.New("the redirect's state does not match; start the login again")
			case q.Get("error") != "":
				res.err = fmt.Errorf("authorization refused: %s %s", q.Get("error"), q.Get("error_description"))
			case q.Get("code") == "":
				res.err = errors.New("the redirect carried no code")
			default:
				res.code = q.Get("code")
			}
			message := "Signed in. You can close this tab and return to the terminal."
			if res.err != nil {
				message = "Sign-in failed: " + res.err.Error()
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, "<!doctype html><title>Entropost CLI</title><p>%s</p>", html.EscapeString(message))
			select {
			case results <- res:
			default:
			}
		}),
	}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	if err := open(authURL); err != nil {
		return Tokens{}, err
	}

	var res result
	select {
	case <-ctx.Done():
		return Tokens{}, ctx.Err()
	case <-time.After(10 * time.Minute):
		return Tokens{}, errors.New("no answer from the browser within 10 minutes")
	case res = <-results:
	}
	if res.err != nil {
		return Tokens{}, res.err
	}
	return f.token(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {res.code},
		"code_verifier": {verifier},
		"client_id":     {clientID},
		"redirect_uri":  {redirectURI},
	})
}

// Refresh trades a refresh token for new tokens. The host rotates refresh
// tokens: the old one stops working.
func (f Flow) Refresh(ctx context.Context, clientID, refreshToken string) (Tokens, error) {
	return f.token(ctx, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
	})
}

func (f Flow) token(ctx context.Context, form url.Values) (Tokens, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.BaseURL+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return Tokens{}, fmt.Errorf("token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var tokens Tokens
	if err := f.do(req, http.StatusOK, &tokens); err != nil {
		return Tokens{}, fmt.Errorf("token request: %w", err)
	}
	if tokens.AccessToken == "" {
		return Tokens{}, errors.New("token request: the host answered without an access token")
	}
	return tokens, nil
}

func (f Flow) do(req *http.Request, want int, out any) error {
	client := f.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read answer: %w", err)
	}
	if resp.StatusCode != want {
		var oauthErr struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		if json.Unmarshal(data, &oauthErr) == nil && oauthErr.Error != "" {
			return fmt.Errorf("%s: %s", oauthErr.Error, oauthErr.Description)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode answer: %w", err)
	}
	return nil
}

func randomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error.
	return base64.RawURLEncoding.EncodeToString(b)
}
