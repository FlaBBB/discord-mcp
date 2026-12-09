package accounts

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/config"
)

func TestRegistryLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "accounts.json")

	reg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Accounts()) != 0 {
		t.Fatal("missing file should be an empty registry")
	}
	if err := reg.Add(Account{Name: "primary", Mode: config.ModeBot, Token: "token-a"}, false); err != nil {
		t.Fatal(err)
	}
	if reg.Default() != "primary" {
		t.Fatalf("first account should become default, got %q", reg.Default())
	}
	if err := reg.Add(Account{Name: "work", Mode: config.ModeBot, Token: "token-b"}, false); err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(Account{Name: "work", Mode: config.ModeBot, Token: "token-c"}, false); err == nil {
		t.Fatal("duplicate add without --force should fail")
	}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("accounts file mode = %o, want 600", perm)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Accounts()) != 2 || loaded.Default() != "primary" {
		t.Fatalf("loaded = %+v", loaded)
	}
	if err := loaded.SetDefault("work"); err != nil {
		t.Fatal(err)
	}
	if _, err := loaded.Remove("work"); err != nil {
		t.Fatal(err)
	}
	if loaded.Default() != "primary" {
		t.Fatalf("default should fall back to primary, got %q", loaded.Default())
	}
	if _, err := loaded.Remove("work"); err == nil {
		t.Fatal("removing a missing account should fail")
	}
	if err := loaded.Save(); err != nil {
		t.Fatal(err)
	}
}

func TestRegistryRejectsInvalidAccounts(t *testing.T) {
	reg, err := Load(filepath.Join(t.TempDir(), "accounts.json"))
	if err != nil {
		t.Fatal(err)
	}
	cases := []Account{
		{Name: "bad name", Mode: config.ModeBot, Token: "x"},
		{Name: "ok", Mode: "selfbot", Token: "x"},
		{Name: "ok", Mode: config.ModeBot, Token: ""},
		{Name: "ok", Mode: config.ModeBot, Token: "Bot abc"},
		{Name: "ok", Mode: config.ModeBot, Token: "a b"},
	}
	for _, a := range cases {
		if err := reg.Add(a, false); err == nil {
			t.Fatalf("accepted invalid account %+v", a)
		}
	}
}

func TestResolveAndUpsertByIdentity(t *testing.T) {
	reg, err := Load(filepath.Join(t.TempDir(), "accounts.json"))
	if err != nil {
		t.Fatal(err)
	}
	first := Account{ID: "123456789012345678", Username: "alice", GlobalName: "Alice", Name: "alice", Mode: config.ModeUser, Token: "token-a"}
	added, err := reg.Upsert(first)
	if err != nil || !added {
		t.Fatalf("Upsert first = %v, %v", added, err)
	}
	for _, query := range []string{"alice", "Alice", "123456789012345678", "alice"} {
		account, err := reg.Resolve(query)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", query, err)
		}
		if account.ID != first.ID {
			t.Fatalf("Resolve(%q) = %+v", query, account)
		}
	}

	updated := first
	updated.Token = "token-b"
	added, err = reg.Upsert(updated)
	if err != nil || added {
		t.Fatalf("Upsert update = %v, %v", added, err)
	}
	if list := reg.Accounts(); len(list) != 1 || list[0].Token != "token-b" {
		t.Fatalf("accounts = %+v", list)
	}
}
