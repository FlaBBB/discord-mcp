// Package store is a bounded local cache for data fetched from Discord. It is
// deliberately not a mirror: nothing is written unless an MCP tool asked for
// it, and old rows are pruned.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("not found")

const schemaVersion = 1

const schema = `
CREATE TABLE IF NOT EXISTS guilds (
	account      TEXT NOT NULL,
	id           TEXT NOT NULL,
	name         TEXT NOT NULL DEFAULT '',
	icon_url     TEXT NOT NULL DEFAULT '',
	owner_id     TEXT NOT NULL DEFAULT '',
	member_count INTEGER NOT NULL DEFAULT 0,
	updated_at   INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (account, id)
);

CREATE TABLE IF NOT EXISTS users (
	account      TEXT NOT NULL,
	id           TEXT NOT NULL,
	username     TEXT NOT NULL DEFAULT '',
	global_name  TEXT NOT NULL DEFAULT '',
	display_name TEXT NOT NULL DEFAULT '',
	avatar_url   TEXT NOT NULL DEFAULT '',
	is_bot       INTEGER NOT NULL DEFAULT 0,
	updated_at   INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (account, id)
);

CREATE TABLE IF NOT EXISTS channels (
	account      TEXT NOT NULL,
	id           TEXT NOT NULL,
	type         INTEGER NOT NULL DEFAULT 0,
	guild_id     TEXT NOT NULL DEFAULT '',
	guild_name   TEXT NOT NULL DEFAULT '',
	name         TEXT NOT NULL DEFAULT '',
	display_name TEXT NOT NULL DEFAULT '',
	topic        TEXT NOT NULL DEFAULT '',
	parent_id    TEXT NOT NULL DEFAULT '',
	position     INTEGER NOT NULL DEFAULT 0,
	recipients   TEXT NOT NULL DEFAULT '[]',
	PRIMARY KEY (account, id)
);

CREATE TABLE IF NOT EXISTS messages (
	account     TEXT NOT NULL,
	id          TEXT NOT NULL,
	channel_id  TEXT NOT NULL,
	guild_id    TEXT NOT NULL DEFAULT '',
	author_id   TEXT NOT NULL DEFAULT '',
	author_name TEXT NOT NULL DEFAULT '',
	content     TEXT NOT NULL DEFAULT '',
	timestamp   INTEGER NOT NULL DEFAULT 0,
	edited_at   INTEGER NOT NULL DEFAULT 0,
	is_from_me  INTEGER NOT NULL DEFAULT 0,
	attachments TEXT NOT NULL DEFAULT '[]',
	reactions   TEXT NOT NULL DEFAULT '[]',
	embeds      TEXT NOT NULL DEFAULT '[]',
	reply_to    TEXT NOT NULL DEFAULT '',
	type        INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (account, id)
);

CREATE INDEX IF NOT EXISTS messages_channel_ts ON messages(account, channel_id, timestamp DESC);
CREATE INDEX IF NOT EXISTS messages_ts         ON messages(account, timestamp DESC);
CREATE INDEX IF NOT EXISTS channels_guild      ON channels(account, guild_id);
CREATE INDEX IF NOT EXISTS users_names         ON users(account, username, global_name);
`

// Store owns the SQLite cache connection.
type Store struct {
	db *sql.DB
}

// User is a Discord user as exposed to MCP clients.
type User struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	GlobalName  string `json:"global_name,omitempty"`
	DisplayName string `json:"display_name"`
	AvatarURL   string `json:"avatar_url,omitempty"`
	IsBot       bool   `json:"is_bot"`
}

// Guild is a Discord server.
type Guild struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	IconURL     string `json:"icon_url,omitempty"`
	OwnerID     string `json:"owner_id,omitempty"`
	MemberCount int    `json:"member_count,omitempty"`
}

// Attachment describes a file attached to a message.
type Attachment struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	URL         string `json:"url"`
	ProxyURL    string `json:"proxy_url,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	Size        int64  `json:"size"`
}

// Reaction is a snapshot of an emoji reaction on a message.
type Reaction struct {
	Emoji string `json:"emoji"`
	Count int    `json:"count"`
	Me    bool   `json:"me"`
}

// Embed is a compact view of a rich embed.
type Embed struct {
	Type        string `json:"type,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	URL         string `json:"url,omitempty"`
}

// Message is a Discord message.
type Message struct {
	ID          string       `json:"id"`
	ChannelID   string       `json:"channel_id"`
	GuildID     string       `json:"guild_id,omitempty"`
	AuthorID    string       `json:"author_id"`
	AuthorName  string       `json:"author_name"`
	Content     string       `json:"content"`
	Timestamp   time.Time    `json:"timestamp"`
	EditedAt    *time.Time   `json:"edited_at,omitempty"`
	IsFromMe    bool         `json:"is_from_me"`
	Attachments []Attachment `json:"attachments"`
	Reactions   []Reaction   `json:"reactions"`
	Embeds      []Embed      `json:"embeds"`
	ReplyTo     string       `json:"reply_to,omitempty"`
	Type        int          `json:"type"`
}

// Channel is a guild channel, DM or group DM.
type Channel struct {
	ID          string `json:"id"`
	Type        int    `json:"type"`
	Kind        string `json:"kind"`
	GuildID     string `json:"guild_id,omitempty"`
	GuildName   string `json:"guild_name,omitempty"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Topic       string `json:"topic,omitempty"`
	ParentID    string `json:"parent_id,omitempty"`
	Position    int    `json:"position"`
	Recipients  []User `json:"recipients,omitempty"`
}

// ChannelKind maps the Discord channel type to a stable string.
func ChannelKind(t int) string {
	switch t {
	case 0:
		return "text"
	case 1:
		return "dm"
	case 2:
		return "voice"
	case 3:
		return "group_dm"
	case 4:
		return "category"
	case 5:
		return "announcement"
	case 6:
		return "store"
	case 10:
		return "news_thread"
	case 11:
		return "public_thread"
	case 12:
		return "private_thread"
	case 13:
		return "stage"
	case 14:
		return "directory"
	case 15:
		return "forum"
	case 16:
		return "media"
	default:
		return "unknown"
	}
}

// PrunePolicy bounds the cache. Zero disables one rule.
type PrunePolicy struct {
	RetentionDays int
	MaxPerChannel int
	MaxTotal      int
}

// PruneResult reports how many rows each rule removed.
type PruneResult struct {
	ByAge     int `json:"by_age"`
	ByChannel int `json:"by_channel"`
	ByTotal   int `json:"by_total"`
	Deleted   int `json:"deleted"`
}

// New opens (and migrates) the SQLite cache at path.
func New(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("database path is empty")
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
	}

	dsn := "file:" + filepath.ToSlash(path) +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}
	// auto_vacuum must be set before the first table is created.
	if _, err := db.Exec("PRAGMA auto_vacuum = INCREMENTAL"); err != nil {
		db.Close()
		return nil, fmt.Errorf("configure database: %w", err)
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		db.Close()
		return nil, fmt.Errorf("read schema version: %w", err)
	}
	if version > schemaVersion {
		db.Close()
		return nil, fmt.Errorf("cache schema v%d is newer than this bridge (v%d)", version, schemaVersion)
	}
	if version < schemaVersion {
		if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
			db.Close()
			return nil, fmt.Errorf("set schema version: %w", err)
		}
	}
	return &Store{db: db}, nil
}

// Close releases the database handle.
func (s *Store) Close() error { return s.db.Close() }

// UpsertGuild inserts or updates a guild for one account.
func (s *Store) UpsertGuild(account string, g Guild) error {
	_, err := s.db.Exec(`
		INSERT INTO guilds (account, id, name, icon_url, owner_id, member_count, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(account, id) DO UPDATE SET
			name         = CASE WHEN excluded.name != '' THEN excluded.name ELSE guilds.name END,
			icon_url     = CASE WHEN excluded.icon_url != '' THEN excluded.icon_url ELSE guilds.icon_url END,
			owner_id     = CASE WHEN excluded.owner_id != '' THEN excluded.owner_id ELSE guilds.owner_id END,
			member_count = CASE WHEN excluded.member_count > 0 THEN excluded.member_count ELSE guilds.member_count END,
			updated_at   = excluded.updated_at`,
		account, g.ID, g.Name, g.IconURL, g.OwnerID, g.MemberCount, nowMS())
	return err
}

// UpsertUser inserts or updates a user for one account.
func (s *Store) UpsertUser(account string, u User) error {
	if u.ID == "" {
		return nil
	}
	if u.DisplayName == "" {
		u.DisplayName = userDisplayName(u)
	}
	_, err := s.db.Exec(`
		INSERT INTO users (account, id, username, global_name, display_name, avatar_url, is_bot, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(account, id) DO UPDATE SET
			username     = CASE WHEN excluded.username != '' THEN excluded.username ELSE users.username END,
			global_name  = CASE WHEN excluded.global_name != '' THEN excluded.global_name ELSE users.global_name END,
			display_name = CASE WHEN excluded.display_name != '' THEN excluded.display_name ELSE users.display_name END,
			avatar_url   = CASE WHEN excluded.avatar_url != '' THEN excluded.avatar_url ELSE users.avatar_url END,
			is_bot       = excluded.is_bot,
			updated_at   = excluded.updated_at`,
		account, u.ID, u.Username, u.GlobalName, u.DisplayName, u.AvatarURL, boolInt(u.IsBot), nowMS())
	return err
}

func userDisplayName(u User) string {
	if u.GlobalName != "" {
		return u.GlobalName
	}
	if u.Username != "" {
		return u.Username
	}
	return u.ID
}

// UpsertChannel inserts or updates channel metadata for one account.
func (s *Store) UpsertChannel(account string, c Channel) error {
	if c.ID == "" {
		return errors.New("channel id is empty")
	}
	recipients, err := json.Marshal(nonNil(c.Recipients))
	if err != nil {
		return fmt.Errorf("encode recipients: %w", err)
	}
	if c.DisplayName == "" {
		c.DisplayName = c.Name
	}
	_, err = s.db.Exec(`
		INSERT INTO channels (
			account, id, type, guild_id, guild_name, name, display_name, topic, parent_id, position, recipients
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(account, id) DO UPDATE SET
			type         = excluded.type,
			guild_id     = CASE WHEN excluded.guild_id != '' THEN excluded.guild_id ELSE channels.guild_id END,
			guild_name   = CASE WHEN excluded.guild_name != '' THEN excluded.guild_name ELSE channels.guild_name END,
			name         = CASE WHEN excluded.name != '' THEN excluded.name ELSE channels.name END,
			display_name = CASE WHEN excluded.display_name != '' THEN excluded.display_name ELSE channels.display_name END,
			topic        = CASE WHEN excluded.topic != '' THEN excluded.topic ELSE channels.topic END,
			parent_id    = CASE WHEN excluded.parent_id != '' THEN excluded.parent_id ELSE channels.parent_id END,
			position     = excluded.position,
			recipients   = CASE WHEN excluded.recipients != '[]' THEN excluded.recipients ELSE channels.recipients END`,
		account, c.ID, c.Type, c.GuildID, c.GuildName, c.Name, c.DisplayName, c.Topic, c.ParentID,
		c.Position, string(recipients),
	)
	return err
}

// UpsertMessage inserts or updates a message for one account.
func (s *Store) UpsertMessage(account string, m Message) error {
	if m.ID == "" || m.ChannelID == "" {
		return errors.New("message id and channel id are required")
	}
	attachments, err := json.Marshal(nonNil(m.Attachments))
	if err != nil {
		return fmt.Errorf("encode attachments: %w", err)
	}
	reactions, err := json.Marshal(nonNil(m.Reactions))
	if err != nil {
		return fmt.Errorf("encode reactions: %w", err)
	}
	embeds, err := json.Marshal(nonNil(m.Embeds))
	if err != nil {
		return fmt.Errorf("encode embeds: %w", err)
	}
	var editedAt int64
	if m.EditedAt != nil {
		editedAt = timeToMS(*m.EditedAt)
	}
	_, err = s.db.Exec(`
		INSERT INTO messages (
			account, id, channel_id, guild_id, author_id, author_name, content, timestamp,
			edited_at, is_from_me, attachments, reactions, embeds, reply_to, type
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(account, id) DO UPDATE SET
			guild_id    = CASE WHEN excluded.guild_id != '' THEN excluded.guild_id ELSE messages.guild_id END,
			author_id   = CASE WHEN excluded.author_id != '' THEN excluded.author_id ELSE messages.author_id END,
			author_name = CASE WHEN excluded.author_name != '' THEN excluded.author_name ELSE messages.author_name END,
			content     = CASE WHEN excluded.content != '' THEN excluded.content ELSE messages.content END,
			edited_at   = COALESCE(NULLIF(excluded.edited_at, 0), messages.edited_at),
			is_from_me  = excluded.is_from_me,
			attachments = CASE WHEN excluded.attachments != '[]' THEN excluded.attachments ELSE messages.attachments END,
			reactions   = CASE WHEN excluded.reactions != '[]' THEN excluded.reactions ELSE messages.reactions END,
			embeds      = CASE WHEN excluded.embeds != '[]' THEN excluded.embeds ELSE messages.embeds END,
			reply_to    = CASE WHEN excluded.reply_to != '' THEN excluded.reply_to ELSE messages.reply_to END,
			type        = excluded.type`,
		account, m.ID, m.ChannelID, m.GuildID, m.AuthorID, m.AuthorName, m.Content, timeToMS(m.Timestamp),
		editedAt, boolInt(m.IsFromMe), string(attachments), string(reactions), string(embeds),
		m.ReplyTo, m.Type,
	)
	return err
}

// DeleteMessage removes a message from one account's cache.
func (s *Store) DeleteMessage(account, channelID, messageID string) error {
	_, err := s.db.Exec(
		"DELETE FROM messages WHERE account = ? AND channel_id = ? AND id = ?",
		account, channelID, messageID,
	)
	return err
}

// GetChannel returns cached channel metadata for one account.
func (s *Store) GetChannel(account, id string) (Channel, error) {
	var (
		c          Channel
		recipients string
	)
	err := s.db.QueryRow(`
		SELECT id, type, guild_id, guild_name, name, display_name, topic, parent_id, position, recipients
		FROM channels WHERE account = ? AND id = ?`, account, id,
	).Scan(&c.ID, &c.Type, &c.GuildID, &c.GuildName, &c.Name, &c.DisplayName, &c.Topic,
		&c.ParentID, &c.Position, &recipients)
	if errors.Is(err, sql.ErrNoRows) {
		return Channel{}, ErrNotFound
	}
	if err != nil {
		return Channel{}, err
	}
	c.Kind = ChannelKind(c.Type)
	c.Recipients = decodeRecipients(recipients)
	return c, nil
}

// SearchChannels matches cached channel and guild names.
func (s *Store) SearchChannels(account, query string, limit int) ([]Channel, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	pattern := likePattern(query)
	rows, err := s.db.Query(`
		SELECT id, type, guild_id, guild_name, name, display_name, topic, parent_id, position, recipients
		FROM channels
		WHERE account = ? AND (
			display_name LIKE ? ESCAPE '\' OR name LIKE ? ESCAPE '\' OR guild_name LIKE ? ESCAPE '\'
		)
		ORDER BY display_name COLLATE NOCASE LIMIT ?`,
		account, pattern, pattern, pattern, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	channels := []Channel{}
	for rows.Next() {
		var (
			c          Channel
			recipients string
		)
		if err := rows.Scan(&c.ID, &c.Type, &c.GuildID, &c.GuildName, &c.Name, &c.DisplayName,
			&c.Topic, &c.ParentID, &c.Position, &recipients); err != nil {
			return nil, err
		}
		c.Kind = ChannelKind(c.Type)
		c.Recipients = decodeRecipients(recipients)
		channels = append(channels, c)
	}
	return channels, rows.Err()
}

// FindUsers searches cached users by id, username or display name.
func (s *Store) FindUsers(account, query string, limit int) ([]User, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 25
	}
	if limit > 200 {
		limit = 200
	}
	pattern := likePattern(query)
	rows, err := s.db.Query(`
		SELECT id, username, global_name, display_name, avatar_url, is_bot
		FROM users
		WHERE account = ? AND (
			id = ? OR username LIKE ? ESCAPE '\' OR global_name LIKE ? ESCAPE '\' OR display_name LIKE ? ESCAPE '\'
		)
		ORDER BY CASE
			WHEN id = ? OR lower(username) = lower(?) OR lower(global_name) = lower(?) THEN 0
			ELSE 1
		END, display_name COLLATE NOCASE
		LIMIT ?`,
		account, query, pattern, pattern, pattern, query, query, query, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	users := []User{}
	for rows.Next() {
		var u User
		var isBot int
		if err := rows.Scan(&u.ID, &u.Username, &u.GlobalName, &u.DisplayName, &u.AvatarURL, &isBot); err != nil {
			return nil, err
		}
		u.IsBot = isBot != 0
		users = append(users, u)
	}
	return users, rows.Err()
}

const messageSelect = `
	SELECT id, channel_id, guild_id, author_id, author_name, content, timestamp,
	       edited_at, is_from_me, attachments, reactions, embeds, reply_to, type
	FROM messages`

func scanMessage(row interface{ Scan(...any) error }) (Message, error) {
	var (
		m           Message
		timestamp   int64
		editedAt    int64
		isFromMe    int
		attachments string
		reactions   string
		embeds      string
	)
	err := row.Scan(
		&m.ID, &m.ChannelID, &m.GuildID, &m.AuthorID, &m.AuthorName, &m.Content, &timestamp,
		&editedAt, &isFromMe, &attachments, &reactions, &embeds, &m.ReplyTo, &m.Type,
	)
	if err != nil {
		return Message{}, err
	}
	m.Timestamp = msToTime(timestamp)
	if editedAt > 0 {
		t := msToTime(editedAt)
		m.EditedAt = &t
	}
	m.IsFromMe = isFromMe != 0
	m.Attachments = decodeAttachments(attachments)
	m.Reactions = decodeReactions(reactions)
	m.Embeds = decodeEmbeds(embeds)
	return m, nil
}

// GetMessage returns a cached message.
func (s *Store) GetMessage(account, channelID, messageID string) (Message, error) {
	row := s.db.QueryRow(messageSelect+" WHERE account = ? AND id = ? AND channel_id = ? LIMIT 1", account, messageID, channelID)
	m, err := scanMessage(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	return m, err
}

// SearchMessages searches cached message text, optionally in one channel.
func (s *Store) SearchMessages(account, query, channelID string, limit int) ([]Message, error) {
	if strings.TrimSpace(query) == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	sqlQuery := messageSelect + " WHERE account = ? AND content LIKE ? ESCAPE '\\'"
	args := []any{account, likePattern(query)}
	if channelID != "" {
		sqlQuery += " AND channel_id = ?"
		args = append(args, channelID)
	}
	sqlQuery += " ORDER BY timestamp DESC, CAST(id AS INTEGER) DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.Query(sqlQuery, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	messages := []Message{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		messages = append(messages, m)
	}
	return messages, rows.Err()
}

// DeleteAccount removes every cached row for an account.
func (s *Store) DeleteAccount(account string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"messages", "channels", "users", "guilds"} {
		if _, err := tx.Exec("DELETE FROM "+table+" WHERE account = ?", account); err != nil {
			return fmt.Errorf("delete %s rows: %w", table, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, _ = s.db.Exec("PRAGMA incremental_vacuum(1000)")
	return nil
}

// Prune enforces one account's cache retention and size bounds.
func (s *Store) Prune(account string, p PrunePolicy) (PruneResult, error) {
	var result PruneResult

	if p.RetentionDays > 0 {
		cutoff := time.Now().UTC().AddDate(0, 0, -p.RetentionDays).UnixMilli()
		res, err := s.db.Exec(
			"DELETE FROM messages WHERE account = ? AND timestamp > 0 AND timestamp < ?",
			account, cutoff,
		)
		if err != nil {
			return result, fmt.Errorf("prune by age: %w", err)
		}
		n, _ := res.RowsAffected()
		result.ByAge = int(n)
	}

	if p.MaxPerChannel > 0 {
		res, err := s.db.Exec(`
			DELETE FROM messages WHERE id IN (
				SELECT id FROM (
					SELECT id, ROW_NUMBER() OVER (
						PARTITION BY channel_id ORDER BY timestamp DESC, CAST(id AS INTEGER) DESC
					) AS rn
					FROM messages WHERE account = ?
				) WHERE rn > ?
			) AND account = ?`, account, p.MaxPerChannel, account)
		if err != nil {
			return result, fmt.Errorf("prune by channel: %w", err)
		}
		n, _ := res.RowsAffected()
		result.ByChannel = int(n)
	}

	if p.MaxTotal > 0 {
		var total int
		if err := s.db.QueryRow("SELECT COUNT(*) FROM messages WHERE account = ?", account).Scan(&total); err != nil {
			return result, fmt.Errorf("count messages: %w", err)
		}
		if excess := total - p.MaxTotal; excess > 0 {
			res, err := s.db.Exec(`
				DELETE FROM messages WHERE id IN (
					SELECT id FROM messages WHERE account = ?
					ORDER BY timestamp ASC, CAST(id AS INTEGER) ASC
					LIMIT ?
				) AND account = ?`, account, excess, account)
			if err != nil {
				return result, fmt.Errorf("prune by total: %w", err)
			}
			n, _ := res.RowsAffected()
			result.ByTotal = int(n)
		}
	}

	result.Deleted = result.ByAge + result.ByChannel + result.ByTotal
	if result.Deleted > 0 {
		_, _ = s.db.Exec("PRAGMA incremental_vacuum(1000)")
		_, _ = s.db.Exec("PRAGMA optimize")
	}
	return result, nil
}

func likePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(s) + "%"
}

func nowMS() int64 { return time.Now().UTC().UnixMilli() }

func timeToMS(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func msToTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

func decodeRecipients(raw string) []User {
	var users []User
	if raw == "" || raw == "[]" {
		return nil
	}
	if err := json.Unmarshal([]byte(raw), &users); err != nil {
		return nil
	}
	return users
}

func decodeAttachments(raw string) []Attachment {
	var v []Attachment
	if raw == "" || raw == "[]" {
		return []Attachment{}
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return []Attachment{}
	}
	return v
}

func decodeReactions(raw string) []Reaction {
	var v []Reaction
	if raw == "" || raw == "[]" {
		return []Reaction{}
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return []Reaction{}
	}
	return v
}

func decodeEmbeds(raw string) []Embed {
	var v []Embed
	if raw == "" || raw == "[]" {
		return []Embed{}
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return []Embed{}
	}
	return v
}
