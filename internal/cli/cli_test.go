package cli

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/entro314-labs/entropost-cli/internal/config"
)

const testKey = "eptx_abababababababababababababababababababababababababababababababab"

// run executes the CLI with args and returns stdout.
func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := NewRoot(BuildInfo{Version: "test"})
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	err := root.ExecuteContext(t.Context())
	return out.String(), err
}

func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("ENTROPOST_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ENTROPOST_API_KEY", "")
	t.Setenv("ENTROPOST_BASE_URL", "")
}

func TestSendPostsTheMessageWithTheKey(t *testing.T) {
	isolate(t)
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/transactional/send" || r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Errorf("request = %s %s auth %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		if r.Header.Get("Idempotency-Key") != "order-42" {
			t.Errorf("idempotency header = %q", r.Header.Get("Idempotency-Key"))
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"id":"0193","status":"sent","subject":"Hi","created_at":"2026-11-30T10:00:00Z"}`)
	}))
	defer srv.Close()

	out, err := run(t, "send", "--base-url", srv.URL, "--api-key", testKey,
		"--from", "Acme <hi@acme.com>", "--to", "ada@example.org,bob@example.org",
		"--subject", "Hi", "--text", "Hello", "--tag", "category=receipt", "--idempotency-key", "order-42")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if strings.TrimSpace(out) != "0193  sent" {
		t.Fatalf("out = %q", out)
	}
	from, _ := got["from"].(map[string]any)
	to, _ := got["to"].([]any)
	if from["email"] != "hi@acme.com" || from["name"] != "Acme" || len(to) != 2 || got["text"] != "Hello" {
		t.Fatalf("body = %v", got)
	}
}

func TestSendRefusesWithoutKeyOrBody(t *testing.T) {
	isolate(t)
	if _, err := run(t, "send", "--from", "a@b.c", "--to", "d@e.f", "--text", "x"); err == nil || !strings.Contains(err.Error(), "no API key") {
		t.Fatalf("missing key error = %v", err)
	}
	if _, err := run(t, "send", "--api-key", testKey, "--from", "a@b.c", "--to", "d@e.f"); err == nil || !strings.Contains(err.Error(), "give a body") {
		t.Fatalf("missing body error = %v", err)
	}
	if _, err := run(t, "send", "--api-key", testKey, "--from", "a@b.c", "--text", "x"); err == nil || !strings.Contains(err.Error(), "--to") {
		t.Fatalf("missing recipient error = %v", err)
	}
	if _, err := run(t, "send", "--api-key", testKey, "--from", "a@b.c", "--to", "d@e.f", "--text", "x", "--tag", "nope"); err == nil {
		t.Fatal("a malformed tag was accepted")
	}
}

func TestBatchReportsFailedMessages(t *testing.T) {
	isolate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 2 {
			t.Errorf("batch body = %v, %v", body, err)
		}
		_, _ = io.WriteString(w, `{"data":[{"index":0,"id":"a","status":"sent","subject":"x","created_at":"2026-11-30T10:00:00Z"},{"index":1,"error":{"code":"invalid_request","message":"bad to"}}]}`)
	}))
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "batch.json")
	if err := os.WriteFile(file, []byte(`[{"from":"hi@acme.com","to":["a@x.org"],"subject":"x","text":"y"},{"from":"hi@acme.com","to":["nope"],"subject":"x","text":"y"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, "batch", file, "--base-url", srv.URL, "--api-key", testKey)
	if err == nil || err.Error() != "1 of 2 messages were not sent" {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out, "invalid_request: bad to") {
		t.Fatalf("out = %q", out)
	}
}

func TestAccountCommandsNeedALogin(t *testing.T) {
	isolate(t)
	if _, err := run(t, "domains", "list"); err == nil || !strings.Contains(err.Error(), "entropost login") {
		t.Fatalf("err = %v", err)
	}
}

func TestDomainsUseTheLoginAndRefreshIt(t *testing.T) {
	isolate(t)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/oauth/token":
			_ = r.ParseForm()
			if r.PostForm.Get("refresh_token") != "rt-old" || r.PostForm.Get("client_id") != "client-1" {
				t.Errorf("refresh form = %v", r.PostForm)
			}
			_, _ = io.WriteString(w, `{"access_token":"at-new","refresh_token":"rt-new","expires_in":3600,"scope":"transactional"}`)
		case r.URL.Path == "/v1/local/domains":
			if r.Header.Get("Authorization") != "Bearer at-new" {
				t.Errorf("auth = %q", r.Header.Get("Authorization"))
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"domains":[{"id":"d1","domain":"acme.com","status":"ready","sending_only":true}]}`)
		case r.URL.Path == "/v1/local/domains/d1/dns/guide":
			_, _ = io.WriteString(w, `{"guide":{"records":[{"type":"TXT","name":"_entropost-challenge.acme.com","value":"tok"}],"zone_file":"zone\n"}}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cfg := &config.File{Logins: map[string]config.Login{srv.URL: {
		ClientID: "client-1", AccessToken: "at-old", RefreshToken: "rt-old", ExpiresAt: time.Now().Add(-time.Hour),
	}}}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}

	out, err := run(t, "domains", "list", "--base-url", srv.URL)
	if err != nil {
		t.Fatalf("domains list: %v", err)
	}
	if !strings.Contains(out, "acme.com") || !strings.Contains(out, "sending-only") {
		t.Fatalf("out = %q", out)
	}
	saved, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := saved.Logins[srv.URL]; got.AccessToken != "at-new" || got.RefreshToken != "rt-new" {
		t.Fatalf("saved login = %+v", got)
	}

	// A domain is named by its name as well as its id.
	out, err = run(t, "domains", "dns", "acme.com", "--base-url", srv.URL)
	if err != nil || !strings.Contains(out, "_entropost-challenge.acme.com") {
		t.Fatalf("domains dns = %q, %v", out, err)
	}

	// Logging out drops the tokens but keeps the registered client, so the
	// next login does not register another one.
	if _, err := run(t, "logout", "--base-url", srv.URL); err != nil {
		t.Fatalf("logout: %v", err)
	}
	saved, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := saved.Logins[srv.URL]; got.ClientID != "client-1" || got.AccessToken != "" || got.RefreshToken != "" {
		t.Fatalf("login after logout = %+v", got)
	}
	if _, err := run(t, "domains", "list", "--base-url", srv.URL); err == nil || !strings.Contains(err.Error(), "entropost login") {
		t.Fatalf("domains list after logout: %v", err)
	}
}

func TestWebhooksVerify(t *testing.T) {
	isolate(t)
	key := []byte("0123456789abcdef0123456789abcdef")
	secret := "whsec_" + base64.StdEncoding.EncodeToString(key)
	payload := `{"type":"email.delivered","created_at":"2026-11-30T10:00:00Z","data":{"email_id":"0193","from":"hi@acme.com","to":["ada@example.org"],"subject":"Hi","created_at":"2026-11-30T10:00:00Z","tags":[]}}`
	id, ts := "msg_1", strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "%s.%s.%s", id, ts, payload)
	signature := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))

	file := filepath.Join(t.TempDir(), "body.json")
	if err := os.WriteFile(file, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"webhooks", "verify", "--secret", secret, "--payload", file,
		"-H", "webhook-id: " + id, "-H", "webhook-timestamp: " + ts}
	out, err := run(t, append(args, "-H", "webhook-signature: "+signature)...)
	if err != nil || !strings.Contains(out, "email.delivered") {
		t.Fatalf("verify = %q, %v", out, err)
	}
	if _, err := run(t, append(args, "-H", "webhook-signature: v1,AAAA")...); err == nil {
		t.Fatal("a wrong signature verified")
	}
}
