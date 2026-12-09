package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/bwmarrin/discordgo"

	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/accounts"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/bridge"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/config"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/store"
)

func TestAccountRouting(t *testing.T) {
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/users/@me":
			io.WriteString(w, `{"id":"1","username":"primary","bot":true}`)
		case "/users/@me/guilds":
			io.WriteString(w, `[{"id":"g1","name":"Guild One","icon":"","owner":false,"permissions":"0"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer discord.Close()

	oldAPI, oldUsers := discordgo.EndpointAPI, discordgo.EndpointUsers
	discordgo.EndpointAPI = discord.URL + "/"
	discordgo.EndpointUsers = discord.URL + "/users/"
	defer func() {
		discordgo.EndpointAPI = oldAPI
		discordgo.EndpointUsers = oldUsers
	}()

	accountsPath := filepath.Join(t.TempDir(), "accounts.json")
	reg, err := accounts.Load(accountsPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(accounts.Account{Name: "primary", ID: "1", Username: "primary", Mode: config.ModeBot, Token: "token"}, false); err != nil {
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
	manager, err := bridge.NewManager(accountsPath, config.Default(), st, log)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		manager.Close()
		_ = st.Close()
	}()

	apiServer := httptest.NewServer(New(manager, log, "", "test").Handler())
	defer apiServer.Close()

	var health struct {
		Status   string `json:"status"`
		Accounts int    `json:"accounts"`
	}
	getJSON(t, apiServer.URL+"/api/health", &health)
	if health.Status != "ok" || health.Accounts != 1 {
		t.Fatalf("health = %+v", health)
	}

	var accountsList []bridge.AccountStatus
	getJSON(t, apiServer.URL+"/api/accounts", &accountsList)
	if len(accountsList) != 1 || accountsList[0].Username != "primary" || !accountsList[0].Authenticated {
		t.Fatalf("accounts = %+v", accountsList)
	}

	var guilds []store.Guild
	getJSON(t, apiServer.URL+"/api/guilds?account=primary", &guilds)
	if len(guilds) != 1 || guilds[0].Name != "Guild One" {
		t.Fatalf("guilds = %+v", guilds)
	}

	// Omitting account falls back to the only configured account.
	getJSON(t, apiServer.URL+"/api/guilds", &guilds)
	if len(guilds) != 1 {
		t.Fatalf("default guilds = %+v", guilds)
	}

	resp, err := http.Get(apiServer.URL + "/api/guilds?account=missing")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown account status = %d", resp.StatusCode)
	}
}

func getJSON(t *testing.T, url string, dst any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET %s: %d %s", url, resp.StatusCode, body)
	}
	if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
		t.Fatal(err)
	}
}
