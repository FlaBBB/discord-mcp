package bridge

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/accounts"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/config"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/store"
)

var (
	// ErrNoAccounts means the accounts file has no entries.
	ErrNoAccounts = errors.New("no accounts configured; add one with: discord-bridge account add <name> --mode bot")
	// ErrAccountSelection means multiple accounts exist and none was chosen.
	ErrAccountSelection = errors.New("account is required")
	// ErrUnknownAccount means the requested name is not configured.
	ErrUnknownAccount = errors.New("unknown account")
)

// AccountStatus is the public, token-free view of one configured account.
type AccountStatus struct {
	ID            string      `json:"id,omitempty"`
	Username      string      `json:"username,omitempty"`
	GlobalName    string      `json:"global_name,omitempty"`
	Mode          string      `json:"mode"`
	Default       bool        `json:"default"`
	Authenticated bool        `json:"authenticated"`
	Account       *store.User `json:"account,omitempty"`
	Error         string      `json:"error,omitempty"`
}

type entry struct {
	account     accounts.Account
	bridge      *Bridge
	err         error
	lastAttempt time.Time
}

type fileStamp struct {
	exists bool
	mod    int64
	size   int64
}

// Manager owns one Bridge per configured account and reloads the accounts file
// when it changes.
type Manager struct {
	path  string
	cfg   config.Config
	store *store.Store
	log   *slog.Logger

	mu          sync.RWMutex
	entries     map[string]*entry
	defaultName string
	stamp       fileStamp

	done      chan struct{}
	closeOnce sync.Once
	maintWG   sync.WaitGroup
}

// NewManager loads the accounts file, authenticates each account, and starts
// cache maintenance. One invalid account does not prevent the others from
// serving.
func NewManager(path string, cfg config.Config, st *store.Store, log *slog.Logger) (*Manager, error) {
	if path == "" {
		return nil, errors.New("accounts file path is empty")
	}
	m := &Manager{
		path:    path,
		cfg:     cfg,
		store:   st,
		log:     log,
		entries: map[string]*entry{},
		done:    make(chan struct{}),
	}
	if err := m.Refresh(); err != nil {
		return nil, err
	}
	m.maintWG.Add(1)
	go m.maintain()
	return m, nil
}

// Refresh reloads the accounts file if it changed. Failed authentications are
// retried at most once per minute.
func (m *Manager) Refresh() error {
	stamp, err := statFile(m.path)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if stamp == m.stamp {
		m.retryFailedLocked()
		return nil
	}

	reg, err := accounts.Load(m.path)
	if err != nil {
		return err
	}
	next := make(map[string]*entry, len(reg.Accounts()))
	for _, acct := range reg.Accounts() {
		if old, ok := m.entries[acct.Name]; ok &&
			old.account.Mode == acct.Mode && old.account.Token == acct.Token {
			next[acct.Name] = old
			continue
		}
		if acct.Mode == config.ModeUser {
			m.log.Warn("USER TOKEN MODE: automating a normal Discord account violates Discord's Terms of Service and can get the account terminated.", "account", acct.Name)
		}
		br, err := New(m.cfg, acct, m.store, m.log)
		if err != nil {
			next[acct.Name] = &entry{account: acct, err: err, lastAttempt: time.Now()}
			m.log.Error("load account", "account", acct.Label(), "err", err)
			continue
		}
		authErr := br.Authenticate()
		if authErr != nil {
			m.log.Warn("account authentication failed", "account", acct.Label(), "err", authErr)
		} else {
			m.log.Info("account ready", "account", acct.Label(), "mode", acct.Mode)
		}
		next[acct.Name] = &entry{account: acct, bridge: br, err: authErr, lastAttempt: time.Now()}
	}
	for name := range m.entries {
		if _, ok := next[name]; !ok {
			m.log.Info("account removed", "account", name)
		}
	}
	m.entries = next
	m.defaultName = reg.Default()
	m.stamp = stamp
	return nil
}

func (m *Manager) retryFailedLocked() {
	now := time.Now()
	for name, e := range m.entries {
		if e.err == nil || now.Sub(e.lastAttempt) < time.Minute {
			continue
		}
		e.lastAttempt = now
		if e.bridge == nil {
			br, err := New(m.cfg, e.account, m.store, m.log)
			if err != nil {
				e.err = err
				continue
			}
			e.bridge = br
		}
		if err := e.bridge.Authenticate(); err != nil {
			e.err = err
			m.log.Warn("account authentication retry failed", "account", name, "err", err)
		} else {
			e.err = nil
			m.log.Info("account authenticated", "account", name)
		}
	}
}

// Accounts returns the token-free status of every configured account.
func (m *Manager) Accounts() ([]AccountStatus, error) {
	if err := m.Refresh(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	names := make([]string, 0, len(m.entries))
	for name := range m.entries {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]AccountStatus, 0, len(names))
	for _, name := range names {
		e := m.entries[name]
		status := AccountStatus{
			ID:         e.account.ID,
			Username:   e.account.Username,
			GlobalName: e.account.GlobalName,
			Mode:       string(e.account.Mode),
			Default:    name == m.defaultName,
		}
		if e.bridge != nil {
			bs := e.bridge.Status()
			status.Authenticated = bs.Authenticated
			status.Account = bs.Account
			if bs.Account != nil {
				status.ID = bs.Account.ID
				status.Username = bs.Account.Username
				status.GlobalName = bs.Account.GlobalName
			}
		}
		if e.err != nil {
			status.Error = e.err.Error()
		}
		out = append(out, status)
	}
	return out, nil
}

// Get resolves an account name and returns its Bridge. An empty name uses the
// configured default, or the only configured account.
func (m *Manager) Get(name string) (*Bridge, error) {
	if err := m.Refresh(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	if len(m.entries) == 0 {
		return nil, ErrNoAccounts
	}
	if name == "" {
		switch {
		case m.defaultName != "":
			name = m.defaultName
		case len(m.entries) == 1:
			for n := range m.entries {
				name = n
			}
		default:
			return nil, fmt.Errorf("%w: available accounts: %s", ErrAccountSelection, m.namesLocked())
		}
	}
	e, ok := m.entries[name]
	if !ok {
		e, ok = m.findLocked(name)
	}
	if !ok {
		return nil, fmt.Errorf("%w: %q; available accounts: %s", ErrUnknownAccount, name, m.namesLocked())
	}
	if e.err != nil {
		return nil, fmt.Errorf("account %q is unavailable: %w", name, e.err)
	}
	return e.bridge, nil
}

// findLocked resolves a username, global name, or Discord ID in addition to the
// internal key. Identity from the authenticated session wins over the file, so
// older accounts without stored identity still resolve.
func (m *Manager) findLocked(query string) (*entry, bool) {
	var match *entry
	for _, e := range m.entries {
		if e.matches(query) {
			if match != nil && match != e {
				return nil, false
			}
			match = e
		}
	}
	return match, match != nil
}

func (e *entry) matches(query string) bool {
	candidates := []string{e.account.ID, e.account.Username, e.account.GlobalName, e.account.Name}
	if e.bridge != nil {
		if user := e.bridge.Status().Account; user != nil {
			candidates = append(candidates, user.ID, user.Username, user.GlobalName)
		}
	}
	for _, candidate := range candidates {
		if candidate != "" && strings.EqualFold(candidate, query) {
			return true
		}
	}
	return false
}

// DefaultName returns the configured default account.
func (m *Manager) DefaultName() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.defaultName
}

func (m *Manager) namesLocked() string {
	names := make([]string, 0, len(m.entries))
	for _, e := range m.entries {
		names = append(names, e.account.Label())
	}
	sort.Strings(names)
	return fmt.Sprint(names)
}

// Close stops cache maintenance.
func (m *Manager) Close() {
	m.closeOnce.Do(func() { close(m.done) })
	m.maintWG.Wait()
}

func (m *Manager) maintain() {
	defer m.maintWG.Done()
	m.pruneAll()
	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-m.done:
			return
		case <-ticker.C:
			if err := m.Refresh(); err != nil {
				m.log.Error("reload accounts", "err", err)
			}
			m.pruneAll()
		}
	}
}

func (m *Manager) pruneAll() {
	m.mu.RLock()
	names := make([]string, 0, len(m.entries))
	for name, e := range m.entries {
		if e.bridge != nil {
			names = append(names, name)
		}
	}
	m.mu.RUnlock()

	for _, name := range names {
		result, err := m.store.Prune(name, store.PrunePolicy{
			RetentionDays: m.cfg.CacheRetentionDays,
			MaxPerChannel: m.cfg.CacheMaxPerChannel,
			MaxTotal:      m.cfg.CacheMaxMessages,
		})
		if err != nil {
			m.log.Error("prune cache", "account", name, "err", err)
			continue
		}
		if result.Deleted > 0 {
			m.log.Info("pruned cache", "account", name, "deleted", result.Deleted,
				"by_age", result.ByAge, "by_channel", result.ByChannel, "by_total", result.ByTotal)
		}
	}
}

func statFile(path string) (fileStamp, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return fileStamp{}, nil
	}
	if err != nil {
		return fileStamp{}, fmt.Errorf("stat accounts file: %w", err)
	}
	return fileStamp{exists: true, mod: info.ModTime().UnixNano(), size: info.Size()}, nil
}
