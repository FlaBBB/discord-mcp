package bridge

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/config"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/store"
)

// ErrInvalid marks request validation failures (HTTP 400), as opposed to
// Discord API or network failures (HTTP 502).
var ErrInvalid = errors.New("invalid request")

// SendRequest describes a text message to send.
type SendRequest struct {
	ChannelID       string
	Recipient       string
	Content         string
	ReplyTo         string
	MentionEveryone bool
}

// SendFileRequest describes a file message to send.
type SendFileRequest struct {
	ChannelID       string
	Recipient       string
	Path            string
	Content         string
	ReplyTo         string
	MentionEveryone bool
}

// DownloadResult is the outcome of saving an attachment locally.
type DownloadResult struct {
	MessageID       string `json:"message_id"`
	AttachmentIndex int    `json:"attachment_index"`
	Filename        string `json:"filename"`
	Path            string `json:"path"`
	Size            int64  `json:"size"`
	ContentType     string `json:"content_type,omitempty"`
}

// SendMessage sends a text message to a channel or DM recipient.
func (b *Bridge) SendMessage(req SendRequest) (store.Message, error) {
	if strings.TrimSpace(req.Content) == "" {
		return store.Message{}, fmt.Errorf("%w: content is required", ErrInvalid)
	}
	channelID, err := b.targetChannel(req.ChannelID, req.Recipient)
	if err != nil {
		return store.Message{}, err
	}
	data := &discordgo.MessageSend{
		Content:         req.Content,
		AllowedMentions: allowedMentions(req.MentionEveryone),
	}
	if req.ReplyTo != "" {
		data.Reference = messageReference(channelID, b.channelGuildID(channelID), req.ReplyTo)
	}
	msg, err := b.session.ChannelMessageSendComplex(channelID, data)
	if err != nil {
		return store.Message{}, fmt.Errorf("Discord API: %w", err)
	}
	return b.cacheMessage(msg), nil
}

// SendFile uploads a local file to a channel or DM recipient.
func (b *Bridge) SendFile(req SendFileRequest) (store.Message, error) {
	channelID, err := b.targetChannel(req.ChannelID, req.Recipient)
	if err != nil {
		return store.Message{}, err
	}
	if req.Path == "" {
		return store.Message{}, fmt.Errorf("%w: path is required", ErrInvalid)
	}
	info, err := os.Stat(req.Path)
	if err != nil {
		return store.Message{}, fmt.Errorf("%w: cannot read %s: %v", ErrInvalid, req.Path, err)
	}
	if !info.Mode().IsRegular() {
		return store.Message{}, fmt.Errorf("%w: %s is not a regular file", ErrInvalid, req.Path)
	}
	if info.Size() == 0 {
		return store.Message{}, fmt.Errorf("%w: %s is empty", ErrInvalid, req.Path)
	}
	file, err := os.Open(req.Path)
	if err != nil {
		return store.Message{}, fmt.Errorf("%w: open %s: %v", ErrInvalid, req.Path, err)
	}
	defer file.Close()

	data := &discordgo.MessageSend{
		Content:         req.Content,
		AllowedMentions: allowedMentions(req.MentionEveryone),
		Files:           []*discordgo.File{{Name: filepath.Base(req.Path), Reader: file}},
	}
	if req.ReplyTo != "" {
		data.Reference = messageReference(channelID, b.channelGuildID(channelID), req.ReplyTo)
	}
	msg, err := b.session.ChannelMessageSendComplex(channelID, data)
	if err != nil {
		return store.Message{}, fmt.Errorf("Discord API: %w", err)
	}
	return b.cacheMessage(msg), nil
}

// OpenDM resolves a user and opens (or reuses) the DM channel with them.
func (b *Bridge) OpenDM(recipient string) (store.Channel, error) {
	userID, err := b.resolveUserID(recipient)
	if err != nil {
		return store.Channel{}, err
	}
	ch, err := b.session.UserChannelCreate(userID)
	if err != nil {
		hint := ""
		if b.mode == config.ModeBot {
			hint = " (bots can only DM users who share a server with the bot)"
		}
		return store.Channel{}, fmt.Errorf("Discord API: cannot open DM with %s: %w%s", userID, err, hint)
	}
	return b.cacheChannel(ch, ""), nil
}

// EditMessage edits a message sent by this account.
func (b *Bridge) EditMessage(channelID, messageID, content string) (store.Message, error) {
	if strings.TrimSpace(content) == "" {
		return store.Message{}, fmt.Errorf("%w: content is required", ErrInvalid)
	}
	msg, err := b.session.ChannelMessageEdit(channelID, messageID, content)
	if err != nil {
		return store.Message{}, fmt.Errorf("Discord API: %w", err)
	}
	return b.cacheMessage(msg), nil
}

// DeleteMessage deletes a message this account is allowed to delete.
func (b *Bridge) DeleteMessage(channelID, messageID string) error {
	if err := b.session.ChannelMessageDelete(channelID, messageID); err != nil {
		return fmt.Errorf("Discord API: %w", err)
	}
	return b.store.DeleteMessage(b.name, channelID, messageID)
}

// React adds an emoji reaction. Custom emoji use the name:id form.
func (b *Bridge) React(channelID, messageID, emoji string) error {
	emoji = strings.TrimSpace(emoji)
	if emoji == "" {
		return fmt.Errorf("%w: emoji is required", ErrInvalid)
	}
	if err := b.session.MessageReactionAdd(channelID, messageID, emoji); err != nil {
		return fmt.Errorf("Discord API: %w", err)
	}
	return nil
}

// DownloadAttachment fetches a message from Discord and saves one attachment
// into the configured download directory.
func (b *Bridge) DownloadAttachment(channelID, messageID string, index int) (DownloadResult, error) {
	if index < 0 {
		return DownloadResult{}, fmt.Errorf("%w: attachment index must be >= 0", ErrInvalid)
	}
	msg, err := b.Message(channelID, messageID)
	if err != nil {
		return DownloadResult{}, err
	}
	if index >= len(msg.Attachments) {
		return DownloadResult{}, fmt.Errorf("%w: message has %d attachment(s)", ErrInvalid, len(msg.Attachments))
	}
	att := msg.Attachments[index]
	if att.URL == "" {
		return DownloadResult{}, fmt.Errorf("%w: attachment has no download URL", ErrInvalid)
	}
	if err := validateCDNURL(att.URL); err != nil {
		return DownloadResult{}, err
	}

	if err := os.MkdirAll(b.cfg.DownloadDir, 0o755); err != nil {
		return DownloadResult{}, fmt.Errorf("create download directory: %w", err)
	}
	name := safeFilename(att.Filename)
	finalPath := filepath.Join(b.cfg.DownloadDir, fmt.Sprintf("%s-%d-%s", messageID, index, name))

	ctx, cancel := contextWithTimeout(10 * time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, att.URL, nil)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("build attachment request: %w", err)
	}
	if ua := b.session.UserAgent; ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("download attachment: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return DownloadResult{}, fmt.Errorf("download attachment: Discord CDN returned %s", resp.Status)
	}

	maxBytes := int64(b.cfg.MaxDownloadMB) * 1024 * 1024
	tmpPath := finalPath + ".part"
	f, err := os.Create(tmpPath)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("create attachment file: %w", err)
	}
	written, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		os.Remove(tmpPath)
		return DownloadResult{}, fmt.Errorf("write attachment: %w", copyErr)
	}
	if closeErr != nil {
		os.Remove(tmpPath)
		return DownloadResult{}, fmt.Errorf("close attachment: %w", closeErr)
	}
	if written > maxBytes {
		os.Remove(tmpPath)
		return DownloadResult{}, fmt.Errorf("%w: attachment exceeds DISCORD_MAX_DOWNLOAD_MB (%d MB)", ErrInvalid, b.cfg.MaxDownloadMB)
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		os.Remove(tmpPath)
		return DownloadResult{}, fmt.Errorf("finalize attachment: %w", err)
	}
	abs, err := filepath.Abs(finalPath)
	if err != nil {
		abs = finalPath
	}
	return DownloadResult{
		MessageID:       messageID,
		AttachmentIndex: index,
		Filename:        name,
		Path:            abs,
		Size:            written,
		ContentType:     att.ContentType,
	}, nil
}

func (b *Bridge) targetChannel(channelID, recipient string) (string, error) {
	channelID = strings.TrimSpace(channelID)
	recipient = strings.TrimSpace(recipient)
	switch {
	case channelID != "" && recipient != "":
		return "", fmt.Errorf("%w: pass channel_id or recipient, not both", ErrInvalid)
	case channelID != "":
		return channelID, nil
	case recipient != "":
		ch, err := b.OpenDM(recipient)
		if err != nil {
			return "", err
		}
		return ch.ID, nil
	default:
		return "", fmt.Errorf("%w: channel_id or recipient is required", ErrInvalid)
	}
}

func (b *Bridge) resolveUserID(recipient string) (string, error) {
	recipient = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(recipient), "@"))
	if recipient == "" {
		return "", fmt.Errorf("%w: recipient is required", ErrInvalid)
	}
	if isSnowflake(recipient) {
		return recipient, nil
	}
	users, err := b.store.FindUsers(b.name, recipient, 10)
	if err != nil {
		return "", err
	}
	if len(users) == 0 {
		return "", fmt.Errorf("%w: no known user matches %q; pass the numeric user id (users are cached from message authors, DM participants and list_guild_members)", ErrInvalid, recipient)
	}
	var exact []store.User
	for _, u := range users {
		if strings.EqualFold(u.Username, recipient) ||
			strings.EqualFold(u.GlobalName, recipient) ||
			strings.EqualFold(u.DisplayName, recipient) {
			exact = append(exact, u)
		}
	}
	if len(exact) == 1 {
		return exact[0].ID, nil
	}
	if len(users) == 1 {
		return users[0].ID, nil
	}
	candidates := make([]string, 0, len(users))
	for _, u := range users {
		candidates = append(candidates, fmt.Sprintf("%s (%s)", u.DisplayName, u.ID))
	}
	return "", fmt.Errorf("%w: recipient %q is ambiguous: %s", ErrInvalid, recipient, strings.Join(candidates, ", "))
}

func isSnowflake(s string) bool {
	if len(s) < 15 || len(s) > 25 {
		return false
	}
	_, err := strconv.ParseUint(s, 10, 64)
	return err == nil
}

func allowedMentions(mentionEveryone bool) *discordgo.MessageAllowedMentions {
	parse := []discordgo.AllowedMentionType{discordgo.AllowedMentionTypeUsers}
	if mentionEveryone {
		parse = append(parse, discordgo.AllowedMentionTypeEveryone)
	}
	return &discordgo.MessageAllowedMentions{Parse: parse, RepliedUser: false}
}

func validateCDNURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: invalid attachment URL: %v", ErrInvalid, err)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("%w: attachment URL must use https", ErrInvalid)
	}
	switch u.Hostname() {
	case "cdn.discordapp.com", "media.discordapp.net":
		return nil
	default:
		return fmt.Errorf("%w: attachment host %q is not a Discord CDN host", ErrInvalid, u.Hostname())
	}
}

func safeFilename(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	name = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			return '_'
		}
		if r < 0x20 || r == 0x7f {
			return '_'
		}
		return r
	}, name)
	name = strings.Trim(name, ". ")
	if name == "" || name == "." || name == ".." {
		name = "attachment"
	}
	if len(name) > 150 {
		ext := filepath.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		name = name[:150-len(ext)] + ext
	}
	return name
}
