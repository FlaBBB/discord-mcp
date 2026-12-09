// Package accounts manages the local credential file. Tokens are written here
// by the CLI, never by the daemon, and never exposed through the HTTP API.
package accounts

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/config"
)

var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)

// Account is one Discord identity. Name is an internal key; new accounts use
// the Discord username or ID, and the CLI never asks the user for it.
type Account struct {
	ID         string      `json:"id,omitempty"`
	Username   string      `json:"username,omitempty"`
	GlobalName string      `json:"global_name,omitempty"`
	Name       string      `json:"name"`
	Mode       config.Mode `json:"mode"`
	Token      string      `json:"token"`
}

// Label is the user-facing identifier: username, then ID, then internal name.
func (a Account) Label() string {
	if a.Username != "" {
		return a.Username
	}
	if a.ID != "" {
		return a.ID
	}
	return a.Name
}

// Data is the on-disk file.
type Data struct {
	Version  int       `json:"version"`
	Default  string    `json:"default,omitempty"`
	Accounts []Account `json:"accounts"`
}

// Registry is a loaded accounts file.
type Registry struct {
	path string
	data Data
}

// DefaultPath returns the accounts file path, optionally overridden by
// DISCORD_ACCOUNTS_FILE.
func DefaultPath() (string, error) {
	if p := os.Getenv("DISCORD_ACCOUNTS_FILE"); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find user config directory: %w", err)
	}
	return filepath.Join(dir, "discord-mcp", "accounts.json"), nil
}

// ValidName reports whether a name may be used for an account.
func ValidName(name string) bool { return namePattern.MatchString(name) }

// Load reads the accounts file. A missing file is an empty registry.
func Load(path string) (*Registry, error) {
	reg := &Registry{path: path, data: Data{Version: 1}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return reg, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read accounts file %s: %w", path, err)
	}
	if err := json.Unmarshal(raw, &reg.data); err != nil {
		return nil, fmt.Errorf("parse accounts file %s: %w", path, err)
	}
	if reg.data.Version == 0 {
		reg.data.Version = 1
	}
	if reg.data.Version > 1 {
		return nil, fmt.Errorf("accounts file version %d is newer than this bridge", reg.data.Version)
	}
	if err := validate(reg.data); err != nil {
		return nil, fmt.Errorf("accounts file %s: %w", path, err)
	}
	return reg, nil
}

// Path returns the file path backing the registry.
func (r *Registry) Path() string { return r.path }

// Default returns the default account name.
func (r *Registry) Default() string { return r.data.Default }

// Accounts returns a sorted copy of the configured accounts.
func (r *Registry) Accounts() []Account {
	out := append([]Account(nil), r.data.Accounts...)
	sort.Slice(out, func(i, j int) bool { return out[i].Label() < out[j].Label() })
	return out
}

// Resolve finds an account by exact ID, username, global name, or internal
// name. A query matching more than one account is an error.
func (r *Registry) Resolve(query string) (Account, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return Account{}, errors.New("account is required")
	}
	var matches []Account
	for _, a := range r.data.Accounts {
		if a.Name == query || a.ID == query ||
			strings.EqualFold(a.Username, query) || strings.EqualFold(a.GlobalName, query) {
			matches = append(matches, a)
		}
	}
	switch len(matches) {
	case 0:
		return Account{}, fmt.Errorf("account %q not found", query)
	case 1:
		return matches[0], nil
	default:
		labels := make([]string, len(matches))
		for i, a := range matches {
			labels[i] = a.Label()
		}
		return Account{}, fmt.Errorf("account %q is ambiguous: %s", query, strings.Join(labels, ", "))
	}
}

// Upsert adds an account, or replaces the existing account with the same ID or
// internal name. It reports whether a new row was added.
func (r *Registry) Upsert(account Account) (bool, error) {
	account.Name = strings.TrimSpace(account.Name)
	account.Token = strings.TrimSpace(account.Token)
	if err := validateAccount(account); err != nil {
		return false, err
	}
	for i, existing := range r.data.Accounts {
		if account.ID != "" && existing.ID == account.ID {
			account.Name = existing.Name // keep the cache scope stable
			r.data.Accounts[i] = account
			return false, nil
		}
		if existing.Name == account.Name {
			r.data.Accounts[i] = account
			return false, nil
		}
	}
	r.data.Accounts = append(r.data.Accounts, account)
	if r.data.Default == "" {
		r.data.Default = account.Name
	}
	return true, nil
}

// Get returns one account by exact name.
func (r *Registry) Get(name string) (Account, bool) {
	for _, a := range r.data.Accounts {
		if a.Name == name {
			return a, true
		}
	}
	return Account{}, false
}

// Add inserts an account, replacing it only when force is true. The first
// account becomes the default.
func (r *Registry) Add(account Account, force bool) error {
	account.Name = strings.TrimSpace(account.Name)
	account.Token = strings.TrimSpace(account.Token)
	if err := validateAccount(account); err != nil {
		return err
	}
	for i, existing := range r.data.Accounts {
		if existing.Name == account.Name {
			if !force {
				return fmt.Errorf("account %q already exists; use --force to replace it", account.Name)
			}
			r.data.Accounts[i] = account
			return nil
		}
	}
	r.data.Accounts = append(r.data.Accounts, account)
	if r.data.Default == "" {
		r.data.Default = account.Name
	}
	return nil
}

// Remove deletes an account. A removed default falls back to the first
// remaining account.
func (r *Registry) Remove(name string) (Account, error) {
	for i, a := range r.data.Accounts {
		if a.Name != name {
			continue
		}
		r.data.Accounts = append(r.data.Accounts[:i], r.data.Accounts[i+1:]...)
		if r.data.Default == name {
			r.data.Default = ""
			if len(r.data.Accounts) > 0 {
				r.data.Default = r.data.Accounts[0].Name
			}
		}
		return a, nil
	}
	return Account{}, fmt.Errorf("account %q not found", name)
}

// SetDefault selects the default account.
func (r *Registry) SetDefault(name string) error {
	if _, ok := r.Get(name); !ok {
		return fmt.Errorf("account %q not found", name)
	}
	r.data.Default = name
	return nil
}

// Save writes the file atomically with owner-only permissions.
func (r *Registry) Save() error {
	if err := validate(r.data); err != nil {
		return err
	}
	dir := filepath.Dir(r.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create accounts directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".accounts-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary accounts file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	enc := json.NewEncoder(tmp)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r.data); err != nil {
		tmp.Close()
		return fmt.Errorf("write accounts file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, r.path); err != nil {
		return fmt.Errorf("replace accounts file: %w", err)
	}
	return nil
}

func validate(data Data) error {
	names := make(map[string]bool, len(data.Accounts))
	ids := make(map[string]bool, len(data.Accounts))
	usernames := make(map[string]bool, len(data.Accounts))
	for _, a := range data.Accounts {
		if err := validateAccount(a); err != nil {
			return err
		}
		if names[a.Name] {
			return fmt.Errorf("duplicate account key %q", a.Name)
		}
		names[a.Name] = true
		if a.ID != "" {
			if ids[a.ID] {
				return fmt.Errorf("duplicate Discord ID %q", a.ID)
			}
			ids[a.ID] = true
		}
		if a.Username != "" {
			u := strings.ToLower(a.Username)
			if usernames[u] {
				return fmt.Errorf("duplicate Discord username %q", a.Username)
			}
			usernames[u] = true
		}
	}
	if data.Default != "" && !names[data.Default] {
		return fmt.Errorf("default account %q is not configured", data.Default)
	}
	return nil
}

func validateAccount(a Account) error {
	if !namePattern.MatchString(a.Name) {
		return fmt.Errorf("account name must match %s", namePattern)
	}
	switch a.Mode {
	case config.ModeBot, config.ModeUser:
	default:
		return fmt.Errorf("account %q has invalid mode %q", a.Name, a.Mode)
	}
	if a.Token == "" {
		return fmt.Errorf("account %q has an empty token", a.Name)
	}
	if strings.ContainsAny(a.Token, " \t\r\n") {
		return fmt.Errorf("account %q has a token containing whitespace", a.Name)
	}
	if strings.HasPrefix(strings.ToLower(a.Token), "bot ") || strings.HasPrefix(strings.ToLower(a.Token), "bearer ") {
		return fmt.Errorf("account %q token must not include a 'Bot ' or 'Bearer ' prefix", a.Name)
	}
	return nil
}
