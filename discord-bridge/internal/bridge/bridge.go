// Package bridge talks to Discord's REST API on demand for one account and
// keeps an account-scoped bounded cache. It never opens a gateway connection.
package bridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/accounts"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/config"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/store"
)

// Bridge is one account's REST client and cache writer.
type Bridge struct {
	name  string
	mode  config.Mode
	cfg   config.Config
	log   *slog.Logger
	store *store.Store

	client  *http.Client
	session *discordgo.Session
	started time.Time

	mu   sync.RWMutex
	self store.User

	guildNames sync.Map
}

// Status is one account's state as exposed to MCP clients.
type Status struct {
	Name          string      `json:"name"`
	Authenticated bool        `json:"authenticated"`
	Mode          string      `json:"mode"`
	Account       *store.User `json:"account,omitempty"`
	UptimeSeconds int64       `json:"uptime_seconds"`
}

// New creates the REST session for an account. Discord is contacted only by
// Authenticate and by tool-triggered requests.
func New(cfg config.Config, acct accounts.Account, st *store.Store, log *slog.Logger) (*Bridge, error) {
	session, err := newSession(acct.Mode, acct.Token)
	if err != nil {
		return nil, err
	}
	return &Bridge{
		name:    acct.Name,
		mode:    acct.Mode,
		cfg:     cfg,
		log:     log,
		store:   st,
		client:  &http.Client{Timeout: 5 * time.Minute},
		session: session,
		started: time.Now(),
	}, nil
}

// CheckToken verifies a candidate token without persisting it.
func CheckToken(mode config.Mode, token string) (store.User, error) {
	session, err := newSession(mode, token)
	if err != nil {
		return store.User{}, err
	}
	session.Client.Timeout = 30 * time.Second
	u, err := session.User("@me")
	if err != nil {
		return store.User{}, fmt.Errorf("Discord rejected the token: %w", err)
	}
	return convertUser(u), nil
}

func newSession(mode config.Mode, token string) (*discordgo.Session, error) {
	session, err := discordgo.New(tokenForMode(mode, token))
	if err != nil {
		return nil, fmt.Errorf("create Discord session: %w", err)
	}
	session.Client.Timeout = 2 * time.Minute

	if mode == config.ModeUser {
		ua := userAgent()
		session.UserAgent = ua
		session.Client.Transport = &userTransport{
			base:       http.DefaultTransport,
			userAgent:  ua,
			superProps: superProperties(ua),
		}
	}
	return session, nil
}

func tokenForMode(mode config.Mode, token string) string {
	if mode == config.ModeBot {
		return "Bot " + token
	}
	return token
}

// Name returns the configured account name.
func (b *Bridge) Name() string { return b.name }

// Mode returns bot or user.
func (b *Bridge) Mode() config.Mode { return b.mode }

// Authenticate verifies the token with a single GET /users/@me request.
func (b *Bridge) Authenticate() error {
	u, err := b.session.User("@me")
	if err != nil {
		return fmt.Errorf("Discord authentication failed (%s mode): %w", b.mode, err)
	}
	b.setSelf(u)
	return nil
}

// Status returns the account state.
func (b *Bridge) Status() Status {
	b.mu.RLock()
	account := b.self
	b.mu.RUnlock()

	status := Status{
		Name:          b.name,
		Authenticated: account.ID != "",
		Mode:          string(b.mode),
		UptimeSeconds: int64(time.Since(b.started).Seconds()),
	}
	if account.ID != "" {
		status.Account = &account
	}
	return status
}

func (b *Bridge) selfID() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.self.ID
}

func (b *Bridge) setSelf(u *discordgo.User) {
	if u == nil {
		return
	}
	rec := convertUser(u)
	b.mu.Lock()
	b.self = rec
	b.mu.Unlock()
	if err := b.store.UpsertUser(b.name, rec); err != nil {
		b.log.Error("cache own account", "account", b.name, "err", err)
	}
}

// Guilds lists the servers visible to the account (one REST page).
func (b *Bridge) Guilds(limit int, query string) ([]store.Guild, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 200 {
		limit = 200
	}
	guilds, err := b.session.UserGuilds(limit, "", "", true)
	if err != nil {
		return nil, fmt.Errorf("Discord API: %w", err)
	}
	query = strings.ToLower(strings.TrimSpace(query))
	out := make([]store.Guild, 0, len(guilds))
	for _, g := range guilds {
		if g == nil {
			continue
		}
		rec := store.Guild{
			ID:          g.ID,
			Name:        g.Name,
			MemberCount: g.ApproximateMemberCount,
		}
		if g.Icon != "" {
			rec.IconURL = fmt.Sprintf("https://cdn.discordapp.com/icons/%s/%s.png?size=128", g.ID, g.Icon)
		}
		if err := b.store.UpsertGuild(b.name, rec); err != nil {
			b.log.Error("cache guild", "account", b.name, "guild_id", g.ID, "err", err)
		}
		b.guildNames.Store(g.ID, g.Name)
		if query != "" && !strings.Contains(strings.ToLower(g.Name), query) {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

// Channels lists guild channels, or DM channels when guildID is empty.
func (b *Bridge) Channels(guildID string, limit int) ([]store.Channel, error) {
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	if guildID == "" {
		return b.directChannels(limit)
	}

	channels, err := b.session.GuildChannels(guildID)
	if err != nil {
		return nil, fmt.Errorf("Discord API: %w", err)
	}
	guildName := b.guildName(guildID)
	out := make([]store.Channel, 0, len(channels))
	for _, ch := range channels {
		if ch == nil {
			continue
		}
		out = append(out, b.cacheChannel(ch, guildName))
		if len(out) >= limit {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Position < out[j].Position })
	return out, nil
}

func (b *Bridge) directChannels(limit int) ([]store.Channel, error) {
	// discordgo has no wrapper for GET /users/@me/channels, the only REST
	// endpoint that lists a user's (or bot's) open DM channels.
	body, err := b.session.RequestWithBucketID(
		http.MethodGet,
		discordgo.EndpointUserChannels("@me"),
		nil,
		discordgo.EndpointUserChannels(""),
	)
	if err != nil {
		return nil, fmt.Errorf("Discord API: %w", err)
	}
	var channels []*discordgo.Channel
	if err := json.Unmarshal(body, &channels); err != nil {
		return nil, fmt.Errorf("decode DM channels: %w", err)
	}
	sort.SliceStable(channels, func(i, j int) bool {
		if channels[i] == nil {
			return false
		}
		if channels[j] == nil {
			return true
		}
		return snowflakeValue(channels[i].LastMessageID) > snowflakeValue(channels[j].LastMessageID)
	})
	out := make([]store.Channel, 0, len(channels))
	for _, ch := range channels {
		if ch == nil {
			continue
		}
		out = append(out, b.cacheChannel(ch, ""))
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// ChannelInfo fetches one channel from Discord.
func (b *Bridge) ChannelInfo(channelID string) (store.Channel, error) {
	ch, err := b.session.Channel(channelID)
	if err != nil {
		return store.Channel{}, fmt.Errorf("Discord API: %w", err)
	}
	return b.cacheChannel(ch, b.guildName(ch.GuildID)), nil
}

// SearchChannels searches one guild live, or this account's metadata cache when
// guildID is empty.
func (b *Bridge) SearchChannels(query, guildID string, limit int) ([]store.Channel, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if guildID != "" {
		channels, err := b.Channels(guildID, 1000)
		if err != nil {
			return nil, err
		}
		needle := strings.ToLower(query)
		out := make([]store.Channel, 0, limit)
		for _, ch := range channels {
			if strings.Contains(strings.ToLower(ch.DisplayName), needle) ||
				strings.Contains(strings.ToLower(ch.Name), needle) {
				out = append(out, ch)
				if len(out) >= limit {
					break
				}
			}
		}
		return out, nil
	}
	return b.store.SearchChannels(b.name, query, limit)
}

// Messages fetches a page of messages live from Discord and caches it.
func (b *Bridge) Messages(channelID string, limit int, beforeID, afterID, aroundID string) ([]store.Message, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	messages, err := b.session.ChannelMessages(channelID, limit, beforeID, afterID, aroundID)
	if err != nil {
		return nil, fmt.Errorf("Discord API: %w", err)
	}
	out := make([]store.Message, 0, len(messages))
	for _, m := range messages {
		out = append(out, b.cacheMessage(m))
	}
	return out, nil
}

// MessageContext fetches messages around a target using Discord's `around`.
func (b *Bridge) MessageContext(channelID, messageID string, before, after int) ([]store.Message, error) {
	if before < 0 {
		before = 0
	}
	if after < 0 {
		after = 0
	}
	if before > 50 {
		before = 50
	}
	if after > 50 {
		after = 50
	}
	messages, err := b.Messages(channelID, before+after+1, "", "", messageID)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(messages, func(i, j int) bool {
		return snowflakeValue(messages[i].ID) < snowflakeValue(messages[j].ID)
	})
	return messages, nil
}

// Message fetches a single message from Discord.
func (b *Bridge) Message(channelID, messageID string) (store.Message, error) {
	m, err := b.session.ChannelMessage(channelID, messageID)
	if err != nil {
		return store.Message{}, fmt.Errorf("Discord API: %w", err)
	}
	return b.cacheMessage(m), nil
}

// Members fetches and caches guild members for this account.
func (b *Bridge) Members(guildID string, limit int) ([]store.User, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	members, err := b.session.GuildMembers(guildID, "", limit)
	if err != nil {
		return nil, fmt.Errorf("Discord API: %w", err)
	}
	users := make([]store.User, 0, len(members))
	for _, m := range members {
		if m == nil || m.User == nil {
			continue
		}
		u := convertUser(m.User)
		if err := b.store.UpsertUser(b.name, u); err != nil {
			b.log.Error("cache guild member", "account", b.name, "user_id", u.ID, "err", err)
		}
		users = append(users, u)
	}
	return users, nil
}

// SearchMessages searches only this account's local cache.
func (b *Bridge) SearchMessages(query, channelID string, limit int) ([]store.Message, error) {
	return b.store.SearchMessages(b.name, query, channelID, limit)
}

// SearchUsers searches only this account's cached users.
func (b *Bridge) SearchUsers(query string, limit int) ([]store.User, error) {
	return b.store.FindUsers(b.name, query, limit)
}

func (b *Bridge) cacheChannel(ch *discordgo.Channel, guildName string) store.Channel {
	rec := toStoreChannel(ch, guildName)
	if err := b.store.UpsertChannel(b.name, rec); err != nil {
		b.log.Error("cache channel", "account", b.name, "channel_id", ch.ID, "err", err)
	}
	for _, u := range ch.Recipients {
		if u == nil {
			continue
		}
		if err := b.store.UpsertUser(b.name, convertUser(u)); err != nil {
			b.log.Error("cache channel recipient", "account", b.name, "user_id", u.ID, "err", err)
		}
	}
	return rec
}

func (b *Bridge) cacheMessage(m *discordgo.Message) store.Message {
	rec := b.toStoreMessage(m)
	if err := b.store.UpsertMessage(b.name, rec); err != nil {
		b.log.Error("cache message", "account", b.name, "channel_id", m.ChannelID, "message_id", m.ID, "err", err)
	}
	if m.Author != nil {
		if err := b.store.UpsertUser(b.name, convertUser(m.Author)); err != nil {
			b.log.Error("cache message author", "account", b.name, "user_id", m.Author.ID, "err", err)
		}
	}
	return rec
}

func (b *Bridge) guildName(guildID string) string {
	if guildID == "" {
		return ""
	}
	if v, ok := b.guildNames.Load(guildID); ok {
		return v.(string)
	}
	g, err := b.session.Guild(guildID)
	if err != nil || g == nil {
		return ""
	}
	rec := store.Guild{ID: g.ID, Name: g.Name, OwnerID: g.OwnerID, MemberCount: g.MemberCount}
	if g.Icon != "" {
		rec.IconURL = fmt.Sprintf("https://cdn.discordapp.com/icons/%s/%s.png?size=128", g.ID, g.Icon)
	}
	if err := b.store.UpsertGuild(b.name, rec); err != nil {
		b.log.Error("cache guild", "account", b.name, "guild_id", guildID, "err", err)
	}
	b.guildNames.Store(g.ID, g.Name)
	return g.Name
}

func (b *Bridge) channelGuildID(channelID string) string {
	if ch, err := b.store.GetChannel(b.name, channelID); err == nil {
		return ch.GuildID
	}
	if ch, err := b.session.Channel(channelID); err == nil && ch != nil {
		b.cacheChannel(ch, b.guildName(ch.GuildID))
		return ch.GuildID
	}
	return ""
}

func (b *Bridge) toStoreMessage(m *discordgo.Message) store.Message {
	authorID, authorName := "", "Unknown"
	if m.Author != nil {
		authorID = m.Author.ID
		authorName = displayName(m.Author)
	}

	ts := m.Timestamp
	if ts.IsZero() {
		if t, err := discordgo.SnowflakeTimestamp(m.ID); err == nil {
			ts = t
		}
	}

	rec := store.Message{
		ID:          m.ID,
		ChannelID:   m.ChannelID,
		GuildID:     m.GuildID,
		AuthorID:    authorID,
		AuthorName:  authorName,
		Content:     m.Content,
		Timestamp:   ts,
		EditedAt:    m.EditedTimestamp,
		IsFromMe:    authorID != "" && authorID == b.selfID(),
		Attachments: make([]store.Attachment, 0, len(m.Attachments)),
		Reactions:   make([]store.Reaction, 0, len(m.Reactions)),
		Embeds:      make([]store.Embed, 0, len(m.Embeds)),
		Type:        int(m.Type),
	}
	for _, a := range m.Attachments {
		if a == nil {
			continue
		}
		rec.Attachments = append(rec.Attachments, store.Attachment{
			ID:          a.ID,
			Filename:    a.Filename,
			URL:         a.URL,
			ProxyURL:    a.ProxyURL,
			ContentType: a.ContentType,
			Size:        int64(a.Size),
		})
	}
	for _, r := range m.Reactions {
		if r == nil || r.Emoji == nil {
			continue
		}
		name := r.Emoji.Name
		if r.Emoji.ID != "" {
			name = r.Emoji.Name + ":" + r.Emoji.ID
		}
		rec.Reactions = append(rec.Reactions, store.Reaction{Emoji: name, Count: r.Count, Me: r.Me})
	}
	for _, e := range m.Embeds {
		if e == nil {
			continue
		}
		rec.Embeds = append(rec.Embeds, store.Embed{
			Type:        string(e.Type),
			Title:       e.Title,
			Description: e.Description,
			URL:         e.URL,
		})
	}
	if m.MessageReference != nil {
		rec.ReplyTo = m.MessageReference.MessageID
	}
	return rec
}

// userTransport adds the browser headers Discord expects from user clients.
type userTransport struct {
	base       http.RoundTripper
	userAgent  string
	superProps string
}

func (t *userTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	host := ""
	if req.URL != nil {
		host = req.URL.Hostname()
	}
	if host == "discord.com" || host == "discordapp.com" ||
		strings.HasSuffix(host, ".discord.com") || strings.HasSuffix(host, ".discordapp.com") {
		req = req.Clone(req.Context())
		req.Header.Set("User-Agent", t.userAgent)
		req.Header.Set("X-Super-Properties", t.superProps)
		req.Header.Set("X-Discord-Locale", "en-US")
		req.Header.Set("X-Discord-Timezone", "UTC")
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(req)
}

func userAgent() string {
	platform := map[string]string{
		"windows": "Windows NT 10.0; Win64; x64",
		"darwin":  "Macintosh; Intel Mac OS X 10_15_7",
		"linux":   "X11; Linux x86_64",
	}[runtime.GOOS]
	if platform == "" {
		platform = "X11; Linux x86_64"
	}
	return "Mozilla/5.0 (" + platform + ") AppleWebKit/537.36 (KHTML, like Gecko) " +
		"discord/0.0.100 Chrome/128.0.6613.186 Electron/32.2.7 Safari/537.36"
}

func superProperties(ua string) string {
	props := map[string]any{
		"os":                  runtime.GOOS,
		"browser":             "Discord Client",
		"device":              "",
		"system_locale":       "en-US",
		"client_version":      "0.0.100",
		"release_channel":     "stable",
		"client_build_number": 350000,
		"browser_user_agent":  ua,
		"browser_version":     "128.0.6613.186",
		"os_version":          "",
		"referrer":            "",
		"referring_domain":    "",
	}
	raw, _ := json.Marshal(props)
	return base64.StdEncoding.EncodeToString(raw)
}

func snowflakeValue(id string) int64 {
	n, _ := strconv.ParseInt(id, 10, 64)
	return n
}

// contextWithTimeout is a tiny helper for REST-heavy operations.
func contextWithTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}
