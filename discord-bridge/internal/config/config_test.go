package config

import "testing"

func TestDefaultsValidate(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "127.0.0.1:8765" || cfg.DBPath != "store/cache.db" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if cfg.CacheRetentionDays != 7 || cfg.CacheMaxPerChannel != 200 || cfg.CacheMaxMessages != 50_000 {
		t.Fatalf("cache = %+v", cfg)
	}
}

func TestValidateRejectsBadValues(t *testing.T) {
	cfg := Default()
	cfg.Addr = "not-an-address"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected bad address to be rejected")
	}

	cfg = Default()
	cfg.CacheMaxMessages = 5_000_001
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected oversized cache limit to be rejected")
	}

	cfg = Default()
	cfg.MaxDownloadMB = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected zero download limit to be rejected")
	}
}

func TestIsLoopback(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1:8765": true,
		"localhost:8765": true,
		"[::1]:8765":     true,
		"0.0.0.0:8765":   false,
		"10.0.0.5:8765":  false,
	}
	for addr, want := range cases {
		if got := IsLoopback(addr); got != want {
			t.Errorf("IsLoopback(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestParseLevel(t *testing.T) {
	if _, err := ParseLevel("debug"); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseLevel("verbose"); err == nil {
		t.Fatal("expected invalid level to be rejected")
	}
}
