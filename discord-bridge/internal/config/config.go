// Package config holds the bridge's server settings. Discord credentials are
// not configuration: they live in the accounts file managed by the CLI.
package config

import (
	"fmt"
	"log/slog"
	"net"
	"strings"
)

// Mode selects which Discord account type an account uses.
type Mode string

const (
	// ModeBot uses a bot token and the official Bot API.
	ModeBot Mode = "bot"
	// ModeUser uses a user token. This is account automation ("self-botting")
	// and violates Discord's Terms of Service. Use at your own risk.
	ModeUser Mode = "user"
)

// Config is the complete server configuration.
type Config struct {
	Addr               string
	APIToken           string
	DBPath             string
	DownloadDir        string
	MaxDownloadMB      int
	CacheRetentionDays int
	CacheMaxPerChannel int
	CacheMaxMessages   int
	LogLevel           slog.Level
}

// Default returns the documented defaults.
func Default() Config {
	return Config{
		Addr:               "127.0.0.1:8765",
		DBPath:             "store/cache.db",
		DownloadDir:        "store/downloads",
		MaxDownloadMB:      100,
		CacheRetentionDays: 7,
		CacheMaxPerChannel: 200,
		CacheMaxMessages:   50_000,
		LogLevel:           slog.LevelInfo,
	}
}

// Validate checks the server settings.
func (c *Config) Validate() error {
	if c.Addr == "" {
		c.Addr = "127.0.0.1:8765"
	}
	if _, _, err := net.SplitHostPort(c.Addr); err != nil {
		return fmt.Errorf("addr must be host:port: %w", err)
	}
	if strings.TrimSpace(c.DBPath) == "" {
		return fmt.Errorf("db path is empty")
	}
	if strings.TrimSpace(c.DownloadDir) == "" {
		return fmt.Errorf("download directory is empty")
	}
	if c.MaxDownloadMB < 1 || c.MaxDownloadMB > 500 {
		return fmt.Errorf("max download MB must be between 1 and 500")
	}
	if c.CacheRetentionDays < 0 || c.CacheRetentionDays > 3650 {
		return fmt.Errorf("cache retention days must be between 0 (forever) and 3650")
	}
	if c.CacheMaxPerChannel < 0 || c.CacheMaxPerChannel > 100_000 {
		return fmt.Errorf("cache max per channel must be between 0 (unlimited) and 100000")
	}
	if c.CacheMaxMessages < 0 || c.CacheMaxMessages > 5_000_000 {
		return fmt.Errorf("cache max messages must be between 0 (unlimited) and 5000000")
	}
	return nil
}

// IsLoopback reports whether addr binds only to the local machine.
func IsLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	switch host {
	case "localhost", "":
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ParseLevel parses a log level name.
func ParseLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("log level must be debug, info, warn or error")
	}
}
