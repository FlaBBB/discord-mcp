// Package api exposes the local REST bridge consumed by the MCP server.
package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/bridge"
)

// Server is the local HTTP front end of the bridge.
type Server struct {
	manager *bridge.Manager
	log     *slog.Logger
	token   string
	version string
}

// New builds the API server. token enables bearer authentication when non-empty.
func New(manager *bridge.Manager, log *slog.Logger, token, version string) *Server {
	return &Server{manager: manager, log: log, token: token, version: version}
}

// Handler returns the fully wrapped HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/accounts", s.listAccounts)
	mux.HandleFunc("GET /api/account", s.account)
	mux.HandleFunc("GET /api/guilds", s.listGuilds)
	mux.HandleFunc("GET /api/guilds/{guild_id}/channels", s.guildChannels)
	mux.HandleFunc("GET /api/guilds/{guild_id}/members", s.guildMembers)
	mux.HandleFunc("GET /api/channels", s.listChannels)
	mux.HandleFunc("GET /api/channels/{channel_id}", s.getChannel)
	mux.HandleFunc("GET /api/channels/{channel_id}/messages", s.listMessages)
	mux.HandleFunc("GET /api/messages/search", s.searchMessages)
	mux.HandleFunc("GET /api/messages/{message_id}", s.getMessage)
	mux.HandleFunc("GET /api/messages/{message_id}/context", s.messageContext)
	mux.HandleFunc("POST /api/messages", s.sendMessage)
	mux.HandleFunc("PATCH /api/messages/{channel_id}/{message_id}", s.editMessage)
	mux.HandleFunc("DELETE /api/messages/{channel_id}/{message_id}", s.deleteMessage)
	mux.HandleFunc("POST /api/messages/{channel_id}/{message_id}/react", s.react)
	mux.HandleFunc("POST /api/files", s.sendFile)
	mux.HandleFunc("POST /api/attachments/download", s.downloadAttachment)
	mux.HandleFunc("POST /api/dm", s.openDM)
	mux.HandleFunc("GET /api/users/search", s.searchUsers)

	return s.recoverer(s.authenticate(mux))
}

func (s *Server) authenticate(next http.Handler) http.Handler {
	if s.token == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provided := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if provided == "" {
			provided = r.Header.Get("X-Bridge-Token")
		}
		if subtle.ConstantTimeCompare([]byte(provided), []byte(s.token)) != 1 {
			writeError(w, http.StatusUnauthorized, "invalid or missing bridge token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic in API handler", "path", r.URL.Path, "panic", rec, "stack", string(debug.Stack()))
				writeError(w, http.StatusInternalServerError, "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	accounts, err := s.manager.Accounts()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"version":  s.version,
		"accounts": len(accounts),
	})
}

func (s *Server) listAccounts(w http.ResponseWriter, _ *http.Request) {
	accounts, err := s.manager.Accounts()
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, accounts)
}

func (s *Server) account(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, b.Status())
}

func (s *Server) listGuilds(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	guilds, err := b.Guilds(intQuery(r, "limit", 100, 200), r.URL.Query().Get("q"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, guilds)
}

func (s *Server) guildChannels(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	channels, err := b.Channels(r.PathValue("guild_id"), intQuery(r, "limit", 500, 1000))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, channels)
}

func (s *Server) listChannels(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	limit := intQuery(r, "limit", 200, 1000)
	guildID := r.URL.Query().Get("guild_id")
	if query := strings.TrimSpace(r.URL.Query().Get("q")); query != "" {
		channels, err := b.SearchChannels(query, guildID, limit)
		if err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, channels)
		return
	}
	channels, err := b.Channels(guildID, limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, channels)
}

func (s *Server) getChannel(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	channel, err := b.ChannelInfo(r.PathValue("channel_id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, channel)
}

func (s *Server) listMessages(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	messages, err := b.Messages(
		r.PathValue("channel_id"),
		intQuery(r, "limit", 50, 100),
		r.URL.Query().Get("before_id"),
		r.URL.Query().Get("after_id"),
		r.URL.Query().Get("around_id"),
	)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, messages)
}

func (s *Server) searchMessages(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		writeError(w, http.StatusBadRequest, "q is required")
		return
	}
	messages, err := b.SearchMessages(
		query,
		r.URL.Query().Get("channel_id"),
		intQuery(r, "limit", 50, 200),
	)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, messages)
}

func (s *Server) getMessage(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	channelID := r.URL.Query().Get("channel_id")
	if channelID == "" {
		writeError(w, http.StatusBadRequest, "channel_id is required")
		return
	}
	message, err := b.Message(channelID, r.PathValue("message_id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, message)
}

func (s *Server) messageContext(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	channelID := r.URL.Query().Get("channel_id")
	if channelID == "" {
		writeError(w, http.StatusBadRequest, "channel_id is required")
		return
	}
	messages, err := b.MessageContext(
		channelID,
		r.PathValue("message_id"),
		intQueryZero(r, "before", 5, 50),
		intQueryZero(r, "after", 5, 50),
	)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, messages)
}

func (s *Server) sendMessage(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	var body struct {
		ChannelID       string `json:"channel_id"`
		Recipient       string `json:"recipient"`
		Content         string `json:"content"`
		ReplyTo         string `json:"reply_to"`
		MentionEveryone bool   `json:"mention_everyone"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	message, err := b.SendMessage(bridge.SendRequest{
		ChannelID:       body.ChannelID,
		Recipient:       body.Recipient,
		Content:         body.Content,
		ReplyTo:         body.ReplyTo,
		MentionEveryone: body.MentionEveryone,
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, message)
}

func (s *Server) sendFile(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	var body struct {
		ChannelID       string `json:"channel_id"`
		Recipient       string `json:"recipient"`
		Path            string `json:"path"`
		Content         string `json:"content"`
		ReplyTo         string `json:"reply_to"`
		MentionEveryone bool   `json:"mention_everyone"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	message, err := b.SendFile(bridge.SendFileRequest{
		ChannelID:       body.ChannelID,
		Recipient:       body.Recipient,
		Path:            body.Path,
		Content:         body.Content,
		ReplyTo:         body.ReplyTo,
		MentionEveryone: body.MentionEveryone,
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, message)
}

func (s *Server) editMessage(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	message, err := b.EditMessage(r.PathValue("channel_id"), r.PathValue("message_id"), body.Content)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, message)
}

func (s *Server) deleteMessage(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	if err := b.DeleteMessage(r.PathValue("channel_id"), r.PathValue("message_id")); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
}

func (s *Server) react(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	var body struct {
		Emoji string `json:"emoji"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := b.React(r.PathValue("channel_id"), r.PathValue("message_id"), body.Emoji); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "reacted"})
}

func (s *Server) downloadAttachment(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	var body struct {
		ChannelID string `json:"channel_id"`
		MessageID string `json:"message_id"`
		Index     int    `json:"index"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.ChannelID == "" || body.MessageID == "" {
		writeError(w, http.StatusBadRequest, "channel_id and message_id are required")
		return
	}
	result, err := b.DownloadAttachment(body.ChannelID, body.MessageID, body.Index)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) openDM(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	var body struct {
		Recipient string `json:"recipient"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	channel, err := b.OpenDM(body.Recipient)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, channel)
}

func (s *Server) searchUsers(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	users, err := b.SearchUsers(r.URL.Query().Get("q"), intQuery(r, "limit", 25, 200))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, users)
}

func (s *Server) guildMembers(w http.ResponseWriter, r *http.Request) {
	b, ok := s.accountBridge(w, r)
	if !ok {
		return
	}
	users, err := b.Members(r.PathValue("guild_id"), intQuery(r, "limit", 100, 1000))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, users)
}

func (s *Server) accountBridge(w http.ResponseWriter, r *http.Request) (*bridge.Bridge, bool) {
	b, err := s.manager.Get(r.URL.Query().Get("account"))
	if err != nil {
		s.fail(w, err)
		return nil, false
	}
	return b, true
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, bridge.ErrInvalid),
		errors.Is(err, bridge.ErrNoAccounts),
		errors.Is(err, bridge.ErrAccountSelection),
		errors.Is(err, bridge.ErrUnknownAccount):
		status = http.StatusBadRequest
	default:
		var restErr *discordgo.RESTError
		if errors.As(err, &restErr) && restErr.Response != nil {
			status = restErr.Response.StatusCode
			if status >= 500 {
				status = http.StatusBadGateway
			}
		}
	}
	s.log.Debug("API request failed", "status", status, "err", err)
	writeError(w, status, err.Error())
}

func intQuery(r *http.Request, key string, def, max int) int {
	n, ok := parseQueryInt(r, key)
	if !ok {
		return def
	}
	if n < 1 {
		return 1
	}
	if n > max {
		return max
	}
	return n
}

func intQueryZero(r *http.Request, key string, def, max int) int {
	n, ok := parseQueryInt(r, key)
	if !ok {
		return def
	}
	if n < 0 {
		return 0
	}
	if n > max {
		return max
	}
	return n
}

func parseQueryInt(r *http.Request, key string) (int, bool) {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return n, true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
