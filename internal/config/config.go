// Package config keeps the CLI's logins between runs: the OAuth client it
// registered with an API host and the tokens it holds there, in a file only
// the user can read.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// DefaultBaseURL is the hosted API.
const DefaultBaseURL = "https://api.entropost.com"

// Login is one signed-in API host.
type Login struct {
	// ClientID is the OAuth client the CLI registered with this host.
	ClientID     string    `json:"client_id"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
	Scope        string    `json:"scope"`
}

// File is the whole config file: logins keyed by API base URL, so a
// self-hosted deployment and the hosted service do not overwrite each other.
type File struct {
	Logins map[string]Login `json:"logins"`
}

// Path is where the file lives: $ENTROPOST_CONFIG, or entropost/config.json
// under the user's config directory.
func Path() (string, error) {
	if p := os.Getenv("ENTROPOST_CONFIG"); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find the config directory: %w", err)
	}
	return filepath.Join(dir, "entropost", "config.json"), nil
}

// Load reads the file; a missing file is an empty config.
func Load() (*File, error) {
	path, err := Path()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &File{Logins: map[string]Login{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if f.Logins == nil {
		f.Logins = map[string]Login{}
	}
	return &f, nil
}

// Save writes the file with mode 0600, replacing the old one atomically.
func (f *File) Save() error {
	path, err := Path()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.json")
	if err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := writeAll(tmp, append(data, '\n')); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	return nil
}

func writeAll(f *os.File, data []byte) error {
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
