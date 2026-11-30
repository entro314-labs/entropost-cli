package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// fakeHost is an authorization server that approves every request and checks
// PKCE the way the real one does.
func fakeHost(t *testing.T) *httptest.Server {
	t.Helper()
	challenges := map[string]string{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth/register", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ClientName   string   `json:"client_name"`
			RedirectURIs []string `json:"redirect_uris"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ClientName != ClientName || len(body.RedirectURIs) != 1 {
			http.Error(w, `{"error":"invalid_client_metadata"}`, http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"client_id": "client-1"})
	})
	mux.HandleFunc("GET /oauth/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("client_id") != "client-1" || q.Get("scope") != Scope || q.Get("code_challenge_method") != "S256" {
			t.Errorf("authorize query = %v", q)
		}
		challenges["code-1"] = q.Get("code_challenge")
		redirect, _ := url.Parse(q.Get("redirect_uri"))
		redirect.RawQuery = url.Values{"code": {"code-1"}, "state": {q.Get("state")}}.Encode()
		http.Redirect(w, r, redirect.String(), http.StatusFound)
	})
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != challenges[r.PostForm.Get("code")] {
				http.Error(w, `{"error":"invalid_grant","error_description":"PKCE mismatch"}`, http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(Tokens{AccessToken: "at-1", RefreshToken: "rt-1", ExpiresIn: 3600, Scope: Scope})
		case "refresh_token":
			if r.PostForm.Get("refresh_token") != "rt-1" || r.PostForm.Get("client_id") != "client-1" {
				http.Error(w, `{"error":"invalid_grant","error_description":"bad refresh"}`, http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(Tokens{AccessToken: "at-2", RefreshToken: "rt-2", ExpiresIn: 3600, Scope: Scope})
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestRegisterLoginRefresh(t *testing.T) {
	srv := fakeHost(t)
	flow := Flow{BaseURL: srv.URL}
	ctx := t.Context()

	clientID, err := flow.Register(ctx)
	if err != nil || clientID != "client-1" {
		t.Fatalf("Register = %q, %v", clientID, err)
	}

	// The "browser" follows the authorize redirect to the loopback callback.
	tokens, err := flow.Login(ctx, clientID, func(authURL string) error {
		go func() {
			resp, err := http.Get(authURL)
			if err != nil {
				t.Errorf("browser: %v", err)
				return
			}
			resp.Body.Close()
		}()
		return nil
	})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if tokens.AccessToken != "at-1" || tokens.RefreshToken != "rt-1" {
		t.Fatalf("tokens = %+v", tokens)
	}

	refreshed, err := flow.Refresh(ctx, clientID, tokens.RefreshToken)
	if err != nil || refreshed.AccessToken != "at-2" {
		t.Fatalf("Refresh = %+v, %v", refreshed, err)
	}
	if _, err := flow.Refresh(ctx, clientID, "stale"); err == nil || err.Error() != "token request: invalid_grant: bad refresh" {
		t.Fatalf("stale refresh error = %v", err)
	}
}

func TestLoginRefusesForeignState(t *testing.T) {
	flow := Flow{BaseURL: "http://127.0.0.1:1"}
	_, err := flow.Login(t.Context(), "client-1", func(authURL string) error {
		u, _ := url.Parse(authURL)
		redirect, _ := url.Parse(u.Query().Get("redirect_uri"))
		redirect.RawQuery = url.Values{"code": {"x"}, "state": {"forged"}}.Encode()
		go func() {
			resp, err := http.Get(redirect.String())
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	})
	if err == nil {
		t.Fatal("a forged state was accepted")
	}
}
