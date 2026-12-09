package bridge

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bwmarrin/discordgo"

	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/accounts"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/config"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/store"
)

type recordedRequest struct {
	method string
	path   string
	body   string
}

// TestRESTWithoutGateway proves the bridge does not need Session.Open and that
// the endpoints it uses are reachable with a bot token.
func TestRESTWithoutGateway(t *testing.T) {
	var (
		mu       sync.Mutex
		recorded []recordedRequest
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		recorded = append(recorded, recordedRequest{method: r.Method, path: r.URL.Path, body: string(body)})
		mu.Unlock()

		if got := r.Header.Get("Authorization"); got != "Bot test-token" {
			t.Errorf("authorization = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/users/@me":
			io.WriteString(w, `{"id":"u1","username":"tester","global_name":"Tester","bot":true}`)
		case r.URL.Path == "/users/@me/guilds":
			io.WriteString(w, `[{"id":"g1","name":"Guild","icon":"","owner":false,"permissions":"0"}]`)
		case r.URL.Path == "/users/@me/channels":
			io.WriteString(w, `[{"id":"dm1","type":1,"recipients":[{"id":"u2","username":"alice","global_name":"Alice"}]}]`)
		case r.URL.Path == "/guilds/g1":
			io.WriteString(w, `{"id":"g1","name":"Guild"}`)
		case r.URL.Path == "/guilds/g1/channels":
			io.WriteString(w, `[
				{"id":"c2","type":0,"guild_id":"g1","name":"second","position":2},
				{"id":"c1","type":0,"guild_id":"g1","name":"general","position":1}
			]`)
		case r.URL.Path == "/channels/c1/messages" && r.Method == http.MethodPost:
			io.WriteString(w, `{"id":"m3","channel_id":"c1","content":"sent","author":{"id":"u1","username":"tester"}}`)
		case r.URL.Path == "/channels/c1/messages":
			io.WriteString(w, `[
				{"id":"100000000000000002","channel_id":"c1","content":"new","timestamp":"2026-01-01T00:00:02Z","author":{"id":"u1","username":"tester"}},
				{"id":"100000000000000001","channel_id":"c1","content":"old","timestamp":"2026-01-01T00:00:01Z","author":{"id":"u2","username":"alice","global_name":"Alice"}}
			]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	oldAPI, oldUsers, oldGuilds, oldChannels := discordgo.EndpointAPI, discordgo.EndpointUsers, discordgo.EndpointGuilds, discordgo.EndpointChannels
	discordgo.EndpointAPI = server.URL + "/"
	discordgo.EndpointUsers = server.URL + "/users/"
	discordgo.EndpointGuilds = server.URL + "/guilds/"
	discordgo.EndpointChannels = server.URL + "/channels/"
	defer func() {
		discordgo.EndpointAPI = oldAPI
		discordgo.EndpointUsers = oldUsers
		discordgo.EndpointGuilds = oldGuilds
		discordgo.EndpointChannels = oldChannels
	}()

	st, err := store.New(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	b, err := New(config.Default(), accounts.Account{Name: "primary", Mode: config.ModeBot, Token: "test-token"}, st, log)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := b.Authenticate(); err != nil {
		t.Fatal(err)
	}
	if status := b.Status(); !status.Authenticated || status.Name != "primary" || status.Account == nil || status.Account.ID != "u1" {
		t.Fatalf("status = %+v", status)
	}

	guilds, err := b.Guilds(10, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(guilds) != 1 || guilds[0].Name != "Guild" {
		t.Fatalf("guilds = %+v", guilds)
	}

	channels, err := b.Channels("g1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(channels) != 2 || channels[0].ID != "c1" || channels[1].ID != "c2" {
		t.Fatalf("channels = %+v", channels)
	}

	dms, err := b.Channels("", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(dms) != 1 || dms[0].DisplayName != "Alice" || dms[0].Kind != "dm" {
		t.Fatalf("dms = %+v", dms)
	}

	messages, err := b.Messages("c1", 10, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 || messages[0].Content != "new" || !messages[0].IsFromMe {
		t.Fatalf("messages = %+v", messages)
	}

	sent, err := b.SendMessage(SendRequest{ChannelID: "c1", Content: "sent"})
	if err != nil {
		t.Fatal(err)
	}
	if sent.ID != "m3" || sent.Content != "sent" {
		t.Fatalf("sent = %+v", sent)
	}

	mu.Lock()
	defer mu.Unlock()
	var postBody string
	for _, req := range recorded {
		if req.method == http.MethodPost && req.path == "/channels/c1/messages" {
			postBody = req.body
		}
	}
	if postBody == "" {
		t.Fatal("no POST /channels/c1/messages request observed")
	}
	if !strings.Contains(postBody, `"content":"sent"`) || !strings.Contains(postBody, `"users"`) {
		t.Fatalf("send body = %s", postBody)
	}
}

func TestTokenPrefix(t *testing.T) {
	if got := tokenForMode(config.ModeBot, "abc"); got != "Bot abc" {
		t.Fatalf("bot token = %q", got)
	}
	if got := tokenForMode(config.ModeUser, "abc"); got != "abc" {
		t.Fatalf("user token = %q", got)
	}
}
