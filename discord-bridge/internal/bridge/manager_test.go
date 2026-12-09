package bridge

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/accounts"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/config"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/store"
)

func TestManagerReloadsAccountsFile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Header.Get("Authorization") {
		case "Bot token-a":
			io.WriteString(w, `{"id":"1","username":"primary","global_name":"Primary","bot":true}`)
		case "Bot token-b":
			io.WriteString(w, `{"id":"2","username":"work","global_name":"Work","bot":true}`)
		default:
			http.Error(w, `{"message":"401: Unauthorized","code":0}`, http.StatusUnauthorized)
		}
	}))
	defer server.Close()

	oldAPI, oldUsers := discordgo.EndpointAPI, discordgo.EndpointUsers
	discordgo.EndpointAPI = server.URL + "/"
	discordgo.EndpointUsers = server.URL + "/users/"
	defer func() {
		discordgo.EndpointAPI = oldAPI
		discordgo.EndpointUsers = oldUsers
	}()

	path := filepath.Join(t.TempDir(), "accounts.json")
	reg, err := accounts.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(accounts.Account{Name: "primary", ID: "1", Username: "primary", Mode: config.ModeBot, Token: "token-a"}, false); err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(accounts.Account{Name: "work", ID: "2", Username: "work", Mode: config.ModeBot, Token: "token-b"}, false); err != nil {
		t.Fatal(err)
	}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}

	st, err := store.New(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	manager, err := NewManager(path, config.Default(), st, log)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		manager.Close()
		_ = st.Close()
	}()

	statuses, err := manager.Accounts()
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 2 {
		t.Fatalf("statuses = %+v", statuses)
	}
	for _, s := range statuses {
		if !s.Authenticated || s.Error != "" {
			t.Fatalf("account %s not authenticated: %+v", s.Username, s)
		}
		if s.Username == "primary" && !s.Default {
			t.Fatal("primary should be the default")
		}
	}

	def, err := manager.Get("")
	if err != nil {
		t.Fatal(err)
	}
	if def.Name() != "primary" {
		t.Fatalf("default bridge = %q", def.Name())
	}
	work, err := manager.Get("work")
	if err != nil {
		t.Fatal(err)
	}
	if work.Status().Account == nil || work.Status().Account.ID != "2" {
		t.Fatalf("work status = %+v", work.Status())
	}
	if _, err := manager.Get("primary"); err != nil {
		t.Fatalf("username lookup failed: %v", err)
	}
	if _, err := manager.Get("1"); err != nil {
		t.Fatalf("ID lookup failed: %v", err)
	}

	// Add an account by editing the file, as the CLI does.
	reg, err = accounts.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(accounts.Account{Name: "third", ID: "3", Username: "third", Mode: config.ModeBot, Token: "token-b"}, false); err != nil {
		t.Fatal(err)
	}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	statuses, err = manager.Accounts()
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 3 {
		t.Fatalf("after add = %+v", statuses)
	}

	// Remove it again.
	reg, err = accounts.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Remove("third"); err != nil {
		t.Fatal(err)
	}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	statuses, err = manager.Accounts()
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 2 {
		t.Fatalf("after remove = %+v", statuses)
	}
	if _, err := manager.Get("third"); err == nil {
		t.Fatal("removed account should be unknown")
	}
}
