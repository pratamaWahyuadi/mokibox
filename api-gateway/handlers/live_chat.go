package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

const (
	liveChatBodyLimit      = 16 << 10
	liveChatMessageMaxRune = 500
	liveChatBanReasonMax   = 200
	liveChatRetentionBatch = int32(1000)
	liveChatRetentionTicks = 20
	// Expired presence entries are swept once the cache reaches this size so
	// streams that are never viewed again do not accumulate forever.
	liveChatPresenceSweepThreshold = 256
)

// liveChatStore is the data surface the chat handler needs. It is kept as an
// interface so handler tests can run without Postgres.
type liveChatStore interface {
	GetLiveStream(ctx context.Context, id uuid.UUID) (db.LiveStream, error)
	GetUserByID(ctx context.Context, id uuid.UUID) (db.User, error)
	GetLiveChatMessageByClientID(ctx context.Context, arg db.GetLiveChatMessageByClientIDParams) (db.LiveChatMessage, error)
	InsertLiveChatMessage(ctx context.Context, arg db.InsertLiveChatMessageParams) (db.LiveChatMessage, error)
	MarkLiveChatMessagePublished(ctx context.Context, arg db.MarkLiveChatMessagePublishedParams) (db.LiveChatMessage, error)
	ListLiveChatMessages(ctx context.Context, arg db.ListLiveChatMessagesParams) ([]db.LiveChatMessage, error)
	GetLiveChatMessage(ctx context.Context, arg db.GetLiveChatMessageParams) (db.LiveChatMessage, error)
	SoftDeleteLiveChatMessage(ctx context.Context, arg db.SoftDeleteLiveChatMessageParams) (db.LiveChatMessage, error)
	SoftDeleteLiveChatMessagesByUser(ctx context.Context, arg db.SoftDeleteLiveChatMessagesByUserParams) ([]int64, error)
	GetActiveLiveChatBan(ctx context.Context, arg db.GetActiveLiveChatBanParams) (db.LiveChatBan, error)
	UpsertLiveChatBan(ctx context.Context, arg db.UpsertLiveChatBanParams) (db.LiveChatBan, error)
	ListActiveLiveChatBans(ctx context.Context, streamID uuid.UUID) ([]db.ListActiveLiveChatBansRow, error)
	DeleteLiveChatBan(ctx context.Context, arg db.DeleteLiveChatBanParams) error
}

// liveChatRetentionStore is implemented by *db.Queries. Kept separate from
// liveChatStore so the HTTP path does not depend on the janitor query surface.
type liveChatRetentionStore interface {
	DeleteOldLiveChatMessages(ctx context.Context, arg db.DeleteOldLiveChatMessagesParams) (int64, error)
	DeleteOldLiveChatBans(ctx context.Context, arg db.DeleteOldLiveChatBansParams) (int64, error)
}

// LiveChatPublisher is the Centrifugo side of the chat feature. The handler
// never talks to the browser's WebSocket directly.
type LiveChatPublisher interface {
	Publish(ctx context.Context, channel string, data any) error
	PresenceStats(ctx context.Context, channel string) (clients, users int, err error)
}

type liveChatPresenceEntry struct {
	clients int
	users   int
	expires time.Time
}

// LiveChatHandler serves the live-chat REST surface and mints Centrifugo
// connection tokens. All authorization decisions are re-checked here even
// when the UI hides a button.
type LiveChatHandler struct {
	Queries   liveChatStore
	Retention liveChatRetentionStore
	Cfg       *shared.APIConfig
	Publisher LiveChatPublisher

	moderators map[uuid.UUID]struct{}

	presenceMu sync.Mutex
	presence   map[uuid.UUID]liveChatPresenceEntry
	now        func() time.Time
}

// NewLiveChatHandler builds a handler backed by the production Centrifugo
// client. The constructor is fail-fast: a chat-enabled deploy with missing
// secrets or URLs must not start serving half-configured requests.
func NewLiveChatHandler(q liveChatStore, cfg *shared.APIConfig) (*LiveChatHandler, error) {
	if cfg == nil {
		return nil, errors.New("live chat: nil config")
	}
	return NewLiveChatHandlerWithPublisher(q, cfg,
		shared.NewCentrifugoClient(cfg.CentrifugoAPIURL, cfg.CentrifugoAPIKey))
}

// NewLiveChatHandlerWithPublisher lets tests inject a fake publisher.
func NewLiveChatHandlerWithPublisher(q liveChatStore, cfg *shared.APIConfig, publisher LiveChatPublisher) (*LiveChatHandler, error) {
	if q == nil {
		return nil, errors.New("live chat: nil queries")
	}
	if cfg == nil {
		return nil, errors.New("live chat: nil config")
	}
	if publisher == nil {
		return nil, errors.New("live chat: nil publisher")
	}
	if !cfg.LiveEnabled {
		return nil, errors.New("live chat: LIVE_ENABLED must be true")
	}
	if !cfg.LiveChatEnabled {
		return nil, errors.New("live chat: LIVE_CHAT_ENABLED must be true")
	}
	if err := shared.ValidateCentrifugoHTTPURL(cfg.CentrifugoAPIURL); err != nil {
		return nil, fmt.Errorf("live chat: CENTRIFUGO_API_URL %w", err)
	}
	if err := shared.ValidateCentrifugoWSURL(cfg.CentrifugoWSURL); err != nil {
		return nil, fmt.Errorf("live chat: CENTRIFUGO_WS_URL %w", err)
	}
	if cfg.CentrifugoAPIKey == "" {
		return nil, errors.New("live chat: CENTRIFUGO_API_KEY is required")
	}
	if len(cfg.CentrifugoTokenSecret) < 32 {
		return nil, errors.New("live chat: CENTRIFUGO_TOKEN_SECRET must be at least 32 characters")
	}
	if cfg.LiveChatTokenTTL <= 0 {
		return nil, errors.New("live chat: LIVE_CHAT_TOKEN_TTL must be > 0")
	}
	if cfg.LiveChatRetention <= 0 {
		return nil, errors.New("live chat: LIVE_CHAT_RETENTION must be > 0")
	}
	if cfg.LiveChatPresenceTTL <= 0 {
		return nil, errors.New("live chat: LIVE_CHAT_PRESENCE_CACHE_TTL must be > 0")
	}
	h := &LiveChatHandler{
		Queries:    q,
		Cfg:        cfg,
		Publisher:  publisher,
		moderators: make(map[uuid.UUID]struct{}, len(cfg.LiveChatModeratorIDs)),
		presence:   make(map[uuid.UUID]liveChatPresenceEntry),
		now:        time.Now,
	}
	if retention, ok := q.(liveChatRetentionStore); ok {
		h.Retention = retention
	}
	for _, id := range cfg.LiveChatModeratorIDs {
		h.moderators[id] = struct{}{}
	}
	return h, nil
}

type liveChatMe struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

type liveChatTokenData struct {
	Token             string      `json:"token"`
	WSURL             string      `json:"ws_url"`
	Channel           string      `json:"channel"`
	ExpiresAt         time.Time   `json:"expires_at"`
	StreamStatus      string      `json:"stream_status"`
	ReadOnly          bool        `json:"read_only"`
	CanSend           bool        `json:"can_send"`
	CanModerate       bool        `json:"can_moderate"`
	SendBlockedReason *string     `json:"send_blocked_reason"`
	Me                *liveChatMe `json:"me"`
}

type liveChatAuthorJSON struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

type liveChatMessageJSON struct {
	ID          int64               `json:"id"`
	ClientMsgID string              `json:"client_msg_id,omitempty"`
	Author      *liveChatAuthorJSON `json:"author,omitempty"`
	Body        string              `json:"body,omitempty"`
	CreatedAt   time.Time           `json:"created_at"`
	Deleted     bool                `json:"deleted,omitempty"`
}

type liveChatTombstoneJSON struct {
	ID      int64 `json:"id"`
	Deleted bool  `json:"deleted"`
}

type liveChatHistoryData struct {
	Messages     []any `json:"messages"`
	HasMore      bool  `json:"has_more"`
	NextBeforeID int64 `json:"next_before_id,omitempty"`
}

type liveChatPresenceData struct {
	OnlineUsers   int `json:"online_users"`
	OnlineClients int `json:"online_clients"`
}

type liveChatSendRequest struct {
	ClientMsgID string `json:"client_msg_id"`
	Body        string `json:"body"`
}

type liveChatSendData struct {
	Message liveChatMessageJSON `json:"message"`
}

type liveChatBanRequest struct {
	UserID    string  `json:"user_id"`
	Reason    string  `json:"reason"`
	ExpiresAt *string `json:"expires_at"`
}

type liveChatBanJSON struct {
	UserID    string     `json:"user_id"`
	Name      string     `json:"name"`
	Username  string     `json:"username"`
	Reason    string     `json:"reason"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at"`
}

type liveChatBanData struct {
	Ban               liveChatBanJSON `json:"ban"`
	DeletedMessageIDs []int64         `json:"deleted_message_ids,omitempty"`
}

// GetToken issues a guest token when the request has no Authorization header,
// and a user token otherwise. AuthenticateOptional has already rejected a
// present-but-invalid token with 401.
func (h *LiveChatHandler) GetToken(c echo.Context) error {
	streamID, validID := parseLiveStreamID(c)
	if !validID {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid stream id"))
	}
	ctx := c.Request().Context()
	stream, err := h.Queries.GetLiveStream(ctx, streamID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "live stream not found"))
		}
		return h.unavailable(c, "load live stream", err)
	}
	user, _ := middleware.UserFromContext(c)
	ended := stream.Status == "ended"
	banned := false
	if user != nil && !ended {
		active, err := h.isBanned(ctx, streamID, user.ID)
		if err != nil {
			return h.unavailable(c, "check live chat ban", err)
		}
		banned = active
	}

	role := "viewer"
	var subject string
	name := "Guest"
	username := ""
	var me *liveChatMe
	if user != nil {
		role = h.roleFor(user, stream)
		subject = user.ID.String()
		name = liveChatDisplayName(user)
		username = user.Username
		me = &liveChatMe{ID: user.ID.String(), Name: name, Username: username, Role: role}
	} else {
		// A token refresh must keep the same subject, otherwise Centrifugo
		// closes the socket with 3500 (no reconnect). Guests hold no
		// privileges, so a client-chosen ID is safe.
		guestID := uuid.New()
		if raw := c.QueryParam("guest_id"); raw != "" {
			guestID, err = uuid.Parse(raw)
			if err != nil {
				return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "guest_id must be a UUID"))
			}
		}
		subject = "guest:" + guestID.String()
	}
	moderator := h.canModerate(user, stream)
	readOnly := ended || user == nil
	canSend := !ended && !banned && user != nil
	var blocked *string
	switch {
	case ended:
		v := "stream_ended"
		blocked = &v
	case banned:
		v := "banned"
		blocked = &v
	case user == nil:
		v := "anonymous"
		blocked = &v
	}

	channel := liveChatChannel(streamID)
	info := map[string]any{
		"name":     name,
		"username": username,
		"role":     role,
		"guest":    user == nil,
	}
	token, expires, err := shared.NewCentrifugoToken(
		h.Cfg.CentrifugoTokenSecret, subject, h.Cfg.LiveChatTokenTTL, channel, info)
	if err != nil {
		return h.unavailable(c, "mint live chat token", err)
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return shared.RespondOK(c, liveChatTokenData{
		Token:             token,
		WSURL:             h.Cfg.CentrifugoWSURL,
		Channel:           channel,
		ExpiresAt:         expires.UTC(),
		StreamStatus:      stream.Status,
		ReadOnly:          readOnly,
		CanSend:           canSend,
		CanModerate:       moderator,
		SendBlockedReason: blocked,
		Me:                me,
	})
}

// ListMessages returns the latest messages in chronological order. Deleted
// rows are returned as tombstones so a reconnect can remove a message even
// when the realtime delete publication was lost.
func (h *LiveChatHandler) ListMessages(c echo.Context) error {
	streamID, validID := parseLiveStreamID(c)
	if !validID {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid stream id"))
	}
	limit := int32(50)
	if raw := c.QueryParam("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "limit must be between 1 and 100"))
		}
		limit = int32(n)
	}
	var beforeID int64
	if raw := c.QueryParam("before_id"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 1 {
			return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "before_id must be a positive integer"))
		}
		beforeID = n
	}
	ctx := c.Request().Context()
	if _, err := h.Queries.GetLiveStream(ctx, streamID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "live stream not found"))
		}
		return h.unavailable(c, "load live stream", err)
	}
	rows, err := h.Queries.ListLiveChatMessages(ctx, db.ListLiveChatMessagesParams{
		StreamID: streamID,
		BeforeID: beforeID,
		RowLimit: limit,
	})
	if err != nil {
		return h.unavailable(c, "list live chat messages", err)
	}
	messages := make([]any, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		messages = append(messages, liveChatHistoryItem(rows[i]))
	}
	data := liveChatHistoryData{Messages: messages, HasMore: len(rows) == int(limit)}
	if data.HasMore && len(messages) > 0 {
		data.NextBeforeID = rows[len(rows)-1].ID
	}
	return shared.RespondOK(c, data)
}

// Presence returns cached server-side presence stats. It is public; the
// browser never has presence permission on the Centrifugo channel.
func (h *LiveChatHandler) Presence(c echo.Context) error {
	streamID, validID := parseLiveStreamID(c)
	if !validID {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid stream id"))
	}
	ctx := c.Request().Context()
	if _, err := h.Queries.GetLiveStream(ctx, streamID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "live stream not found"))
		}
		return h.unavailable(c, "load live stream", err)
	}
	data, err := h.presenceFor(ctx, streamID)
	if err != nil {
		return h.unavailable(c, "centrifugo presence stats", err)
	}
	return shared.RespondOK(c, data)
}

func (h *LiveChatHandler) presenceFor(ctx context.Context, streamID uuid.UUID) (liveChatPresenceData, error) {
	now := h.now()
	h.presenceMu.Lock()
	entry, ok := h.presence[streamID]
	h.presenceMu.Unlock()
	if ok && now.Before(entry.expires) {
		return liveChatPresenceData{OnlineClients: entry.clients, OnlineUsers: entry.users}, nil
	}
	clients, users, err := h.Publisher.PresenceStats(ctx, liveChatChannel(streamID))
	if err != nil {
		return liveChatPresenceData{}, err
	}
	h.presenceMu.Lock()
	if len(h.presence) >= liveChatPresenceSweepThreshold {
		for id, stale := range h.presence {
			if !now.Before(stale.expires) {
				delete(h.presence, id)
			}
		}
	}
	h.presence[streamID] = liveChatPresenceEntry{
		clients: clients,
		users:   users,
		expires: now.Add(h.Cfg.LiveChatPresenceTTL),
	}
	h.presenceMu.Unlock()
	return liveChatPresenceData{OnlineClients: clients, OnlineUsers: users}, nil
}

// SendMessage stores the message first, then publishes it. A publish failure
// returns 503 with Retry-After while the row stays in PostgreSQL; retrying
// with the same client_msg_id is idempotent.
func (h *LiveChatHandler) SendMessage(c echo.Context) error {
	user, ok := middleware.UserFromContext(c)
	if !ok || user == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}
	streamID, validID := parseLiveStreamID(c)
	if !validID {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid stream id"))
	}
	ctx := c.Request().Context()
	stream, err := h.Queries.GetLiveStream(ctx, streamID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "live stream not found"))
		}
		return h.unavailable(c, "load live stream", err)
	}
	if stream.Status == "ended" {
		return shared.RespondError(c, shared.NewAPIError(shared.CodeLiveChatStreamEnded,
			"live stream has ended"))
	}
	var req liveChatSendRequest
	if err := bindLiveChatJSON(c, &req); err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid JSON body"))
	}
	clientMsgID, err := uuid.Parse(strings.TrimSpace(req.ClientMsgID))
	if err != nil {
		return shared.RespondError(c, shared.NewAPIError(shared.CodeValidationError,
			"client_msg_id must be a UUID").
			WithDetails(shared.FieldError{Field: "client_msg_id", Message: "must be a UUID"}))
	}
	body, err := normalizeLiveChatBody(req.Body)
	if err != nil {
		return shared.RespondError(c, shared.NewAPIError(shared.CodeValidationError, err.Error()).
			WithDetails(shared.FieldError{Field: "body", Message: err.Error()}))
	}
	banned, err := h.isBanned(ctx, streamID, user.ID)
	if err != nil {
		return h.unavailable(c, "check live chat ban", err)
	}
	if banned {
		return shared.RespondError(c, shared.Wrap(shared.ErrForbidden, "user is banned from this live chat"))
	}

	role := h.roleFor(user, stream)
	inserted, err := h.Queries.InsertLiveChatMessage(ctx, db.InsertLiveChatMessageParams{
		StreamID:       streamID,
		UserID:         user.ID,
		AuthorName:     liveChatDisplayName(user),
		AuthorUsername: user.Username,
		AuthorRole:     role,
		Body:           body,
		ClientMsgID:    clientMsgID,
	})
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return h.unavailable(c, "insert live chat message", err)
		}
		return h.handleInsertConflict(c, streamID, user, clientMsgID)
	}
	if err := h.publishMessage(ctx, inserted); err != nil {
		c.Response().Header().Set("Retry-After", "2")
		return shared.RespondError(c, shared.NewAPIError(shared.CodeLiveChatPublishFailed,
			"message stored but realtime publish failed; retry with the same client_msg_id").
			WithCause(err).WithStatus(http.StatusServiceUnavailable))
	}
	if marked, err := h.Queries.MarkLiveChatMessagePublished(ctx, db.MarkLiveChatMessagePublishedParams{
		ID: inserted.ID, StreamID: streamID,
	}); err == nil {
		inserted = marked
	} else {
		slog.Warn("mark live chat message published failed",
			"err", err, "stream_id", streamID, "message_id", inserted.ID)
	}
	return shared.RespondCreated(c, liveChatSendData{Message: liveChatMessageFromDB(inserted)})
}

func (h *LiveChatHandler) handleInsertConflict(c echo.Context, streamID uuid.UUID, user *db.User, clientMsgID uuid.UUID) error {
	ctx := c.Request().Context()
	existing, err := h.Queries.GetLiveChatMessageByClientID(ctx, db.GetLiveChatMessageByClientIDParams{
		StreamID: streamID, ClientMsgID: clientMsgID,
	})
	if err == nil {
		if !existing.UserID.Valid || existing.UserID.UUID != user.ID || existing.DeletedAt.Valid {
			return shared.RespondError(c, shared.NewAPIError(shared.CodeLiveChatConflict,
				"client_msg_id already belongs to another message"))
		}
		if existing.PublishedAt.Valid {
			return shared.RespondOK(c, liveChatSendData{Message: liveChatMessageFromDB(existing)})
		}
		if err := h.publishMessage(ctx, existing); err != nil {
			c.Response().Header().Set("Retry-After", "2")
			return shared.RespondError(c, shared.NewAPIError(shared.CodeLiveChatPublishFailed,
				"message stored but realtime publish failed; retry with the same client_msg_id").
				WithCause(err).WithStatus(http.StatusServiceUnavailable))
		}
		if marked, err := h.Queries.MarkLiveChatMessagePublished(ctx, db.MarkLiveChatMessagePublishedParams{
			ID: existing.ID, StreamID: streamID,
		}); err == nil {
			existing = marked
		}
		return shared.RespondOK(c, liveChatSendData{Message: liveChatMessageFromDB(existing)})
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return h.unavailable(c, "reload live chat message", err)
	}
	// No existing row: diagnose why the INSERT ... SELECT returned nothing.
	stream, serr := h.Queries.GetLiveStream(ctx, streamID)
	if serr == nil && stream.Status == "ended" {
		return shared.RespondError(c, shared.NewAPIError(shared.CodeLiveChatStreamEnded, "live stream has ended"))
	}
	if serr != nil && !errors.Is(serr, sql.ErrNoRows) {
		return h.unavailable(c, "reload live stream", serr)
	}
	banned, berr := h.isBanned(ctx, streamID, user.ID)
	if berr != nil {
		return h.unavailable(c, "recheck live chat ban", berr)
	}
	if banned {
		return shared.RespondError(c, shared.Wrap(shared.ErrForbidden, "user is banned from this live chat"))
	}
	return h.unavailable(c, "insert live chat message returned no row", errors.New("empty insert result"))
}

// DeleteMessage soft-deletes a message and publishes message_deleted. The
// operation is idempotent; a lost publication is retried on the next call
// and reconciled by the client's post-reconnect history fetch.
func (h *LiveChatHandler) DeleteMessage(c echo.Context) error {
	user, ok := middleware.UserFromContext(c)
	if !ok || user == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}
	streamID, validID := parseLiveStreamID(c)
	if !validID {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid stream id"))
	}
	messageID, err := strconv.ParseInt(c.Param("message_id"), 10, 64)
	if err != nil || messageID < 1 {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid message id"))
	}
	ctx := c.Request().Context()
	stream, err := h.Queries.GetLiveStream(ctx, streamID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "live stream not found"))
		}
		return h.unavailable(c, "load live stream", err)
	}
	if !h.canModerate(user, stream) {
		return shared.RespondError(c, shared.Wrap(shared.ErrForbidden, "only the host or a moderator can delete messages"))
	}
	message, err := h.Queries.SoftDeleteLiveChatMessage(ctx, db.SoftDeleteLiveChatMessageParams{
		ID:        messageID,
		StreamID:  streamID,
		DeletedBy: uuid.NullUUID{UUID: user.ID, Valid: true},
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "live chat message not found"))
		}
		return h.unavailable(c, "delete live chat message", err)
	}
	event := map[string]any{"type": "message_deleted", "message_id": message.ID}
	if err := h.publishWithRetry(ctx, liveChatChannel(streamID), event, 3); err != nil {
		c.Response().Header().Set("Retry-After", "2")
		return shared.RespondError(c, shared.NewAPIError(shared.CodeLiveChatPublishFailed,
			"message deleted but realtime publish failed; retry delete").
			WithCause(err).WithStatus(http.StatusServiceUnavailable))
	}
	slog.Info("live chat message deleted",
		"stream_id", streamID, "message_id", messageID, "actor_id", user.ID)
	return c.NoContent(http.StatusNoContent)
}

// ListBans returns active bans for the stream. Expired rows are excluded.
func (h *LiveChatHandler) ListBans(c echo.Context) error {
	user, ok := middleware.UserFromContext(c)
	if !ok || user == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}
	streamID, validID := parseLiveStreamID(c)
	if !validID {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid stream id"))
	}
	ctx := c.Request().Context()
	stream, err := h.Queries.GetLiveStream(ctx, streamID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "live stream not found"))
		}
		return h.unavailable(c, "load live stream", err)
	}
	if !h.canModerate(user, stream) {
		return shared.RespondError(c, shared.Wrap(shared.ErrForbidden, "only the host or a moderator can list bans"))
	}
	rows, err := h.Queries.ListActiveLiveChatBans(ctx, streamID)
	if err != nil {
		return h.unavailable(c, "list live chat bans", err)
	}
	bans := make([]liveChatBanJSON, 0, len(rows))
	for _, row := range rows {
		bans = append(bans, liveChatBanFromRow(row))
	}
	return shared.RespondOK(c, map[string]any{"bans": bans})
}

// BanUser upserts a ban and soft-deletes every message the target sent in
// this stream. A ban blocks sending only; the target can still read the chat
// until the stream ends.
func (h *LiveChatHandler) BanUser(c echo.Context) error {
	user, ok := middleware.UserFromContext(c)
	if !ok || user == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}
	streamID, validID := parseLiveStreamID(c)
	if !validID {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid stream id"))
	}
	var req liveChatBanRequest
	if err := bindLiveChatJSON(c, &req); err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid JSON body"))
	}
	targetID, err := uuid.Parse(strings.TrimSpace(req.UserID))
	if err != nil {
		return shared.RespondError(c, shared.NewAPIError(shared.CodeValidationError,
			"user_id must be a UUID").
			WithDetails(shared.FieldError{Field: "user_id", Message: "must be a UUID"}))
	}
	reason := strings.TrimSpace(req.Reason)
	if utf8.RuneCountInString(reason) > liveChatBanReasonMax {
		return shared.RespondError(c, shared.NewAPIError(shared.CodeValidationError,
			"reason is too long").
			WithDetails(shared.FieldError{Field: "reason", Message: "must be at most 200 characters"}))
	}
	var expiresAt sql.NullTime
	if req.ExpiresAt != nil && strings.TrimSpace(*req.ExpiresAt) != "" {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(*req.ExpiresAt))
		if err != nil {
			return shared.RespondError(c, shared.NewAPIError(shared.CodeValidationError,
				"expires_at must be an RFC3339 timestamp").
				WithDetails(shared.FieldError{Field: "expires_at", Message: "must be RFC3339"}))
		}
		if !t.After(h.now()) {
			return shared.RespondError(c, shared.NewAPIError(shared.CodeValidationError,
				"expires_at must be in the future").
				WithDetails(shared.FieldError{Field: "expires_at", Message: "must be in the future"}))
		}
		expiresAt = sql.NullTime{Time: t.UTC(), Valid: true}
	}
	ctx := c.Request().Context()
	stream, err := h.Queries.GetLiveStream(ctx, streamID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "live stream not found"))
		}
		return h.unavailable(c, "load live stream", err)
	}
	if !h.canModerate(user, stream) {
		return shared.RespondError(c, shared.Wrap(shared.ErrForbidden, "only the host or a moderator can ban users"))
	}
	if targetID == stream.HostUserID {
		return shared.RespondError(c, shared.NewAPIError(shared.CodeValidationError,
			"the stream host cannot be banned").WithStatus(http.StatusUnprocessableEntity))
	}
	if _, ok := h.moderators[targetID]; ok {
		return shared.RespondError(c, shared.NewAPIError(shared.CodeValidationError,
			"a moderator cannot be banned").WithStatus(http.StatusUnprocessableEntity))
	}
	if targetID == user.ID {
		return shared.RespondError(c, shared.NewAPIError(shared.CodeValidationError,
			"you cannot ban yourself").WithStatus(http.StatusUnprocessableEntity))
	}
	target, err := h.Queries.GetUserByID(ctx, targetID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.NewAPIError(shared.CodeValidationError,
				"ban target not found").WithStatus(http.StatusUnprocessableEntity))
		}
		return h.unavailable(c, "load ban target", err)
	}
	if !target.IsActive {
		return shared.RespondError(c, shared.NewAPIError(shared.CodeValidationError,
			"ban target is inactive").WithStatus(http.StatusUnprocessableEntity))
	}
	ban, err := h.Queries.UpsertLiveChatBan(ctx, db.UpsertLiveChatBanParams{
		StreamID:  streamID,
		UserID:    targetID,
		CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true},
		Reason:    reason,
		ExpiresAt: expiresAt,
	})
	if err != nil {
		return h.unavailable(c, "upsert live chat ban", err)
	}
	// Hide all messages from the banned author in this stream immediately.
	// The query returns every message id for the author (including rows that
	// were already tombstoned), so retrying a failed fan-out republishes the
	// same idempotent message_deleted events.
	deletedIDs, err := h.Queries.SoftDeleteLiveChatMessagesByUser(ctx, db.SoftDeleteLiveChatMessagesByUserParams{
		StreamID:  streamID,
		UserID:    targetID,
		DeletedBy: uuid.NullUUID{UUID: user.ID, Valid: true},
	})
	if err != nil {
		return h.unavailable(c, "delete banned user live chat messages", err)
	}
	if len(deletedIDs) > 0 {
		channel := liveChatChannel(streamID)
		for _, messageID := range deletedIDs {
			event := map[string]any{"type": "message_deleted", "message_id": messageID}
			if err := h.publishWithRetry(ctx, channel, event, 3); err != nil {
				c.Response().Header().Set("Retry-After", "2")
				return shared.RespondError(c, shared.NewAPIError(shared.CodeLiveChatPublishFailed,
					"user banned and messages deleted, but realtime publish failed; retry ban").
					WithCause(err).WithStatus(http.StatusServiceUnavailable))
			}
		}
	}
	slog.Info("live chat user banned",
		"stream_id", streamID, "target_id", targetID, "actor_id", user.ID,
		"deleted_messages", len(deletedIDs))
	return shared.RespondOK(c, liveChatBanData{
		Ban:               liveChatBanFromDB(ban, target.Username, liveChatDisplayName(&target)),
		DeletedMessageIDs: deletedIDs,
	})
}

// UnbanUser deletes the ban row. Idempotent: a missing row is still 204.
func (h *LiveChatHandler) UnbanUser(c echo.Context) error {
	user, ok := middleware.UserFromContext(c)
	if !ok || user == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}
	streamID, validID := parseLiveStreamID(c)
	if !validID {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid stream id"))
	}
	targetID, err := uuid.Parse(c.Param("user_id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid user id"))
	}
	ctx := c.Request().Context()
	stream, err := h.Queries.GetLiveStream(ctx, streamID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "live stream not found"))
		}
		return h.unavailable(c, "load live stream", err)
	}
	if !h.canModerate(user, stream) {
		return shared.RespondError(c, shared.Wrap(shared.ErrForbidden, "only the host or a moderator can unban users"))
	}
	if err := h.Queries.DeleteLiveChatBan(ctx, db.DeleteLiveChatBanParams{
		StreamID: streamID, UserID: targetID,
	}); err != nil {
		return h.unavailable(c, "delete live chat ban", err)
	}
	return c.NoContent(http.StatusNoContent)
}

// PublishStreamEnded is called by LiveHandler after a stream row transitions
// to ended, on every path that ends a row (host stop, account lifecycle, and
// the abandoned-stream janitor). It is best-effort: a lost publication is
// recovered on reconnect or by the client's next history/status fetch.
func (h *LiveChatHandler) PublishStreamEnded(ctx context.Context, streamID uuid.UUID) {
	if h == nil || h.Publisher == nil {
		return
	}
	if err := h.Publisher.Publish(ctx, liveChatChannel(streamID), map[string]any{"type": "stream_ended"}); err != nil {
		slog.Warn("publish live chat stream_ended failed", "err", err, "stream_id", streamID)
	}
}

// PurgeExpired deletes chat data for streams ended longer than
// LIVE_CHAT_RETENTION. Work is bounded per tick so a large backlog does not
// hold a long table lock.
func (h *LiveChatHandler) PurgeExpired(ctx context.Context) (int, error) {
	if h.Retention == nil {
		return 0, errors.New("live chat: retention store is not configured")
	}
	cutoff := h.now().Add(-h.Cfg.LiveChatRetention)
	total := 0
	for i := 0; i < liveChatRetentionTicks; i++ {
		n, err := h.Retention.DeleteOldLiveChatMessages(ctx, db.DeleteOldLiveChatMessagesParams{
			Cutoff: cutoff, RowLimit: liveChatRetentionBatch,
		})
		if err != nil {
			return total, fmt.Errorf("purge live chat messages: %w", err)
		}
		total += int(n)
		if n < int64(liveChatRetentionBatch) {
			break
		}
	}
	for i := 0; i < liveChatRetentionTicks; i++ {
		n, err := h.Retention.DeleteOldLiveChatBans(ctx, db.DeleteOldLiveChatBansParams{
			Cutoff: cutoff, RowLimit: liveChatRetentionBatch,
		})
		if err != nil {
			return total, fmt.Errorf("purge live chat bans: %w", err)
		}
		total += int(n)
		if n < int64(liveChatRetentionBatch) {
			break
		}
	}
	return total, nil
}

func (h *LiveChatHandler) publishMessage(ctx context.Context, message db.LiveChatMessage) error {
	return h.Publisher.Publish(ctx, liveChatChannel(message.StreamID), map[string]any{
		"type":    "message",
		"message": liveChatMessageFromDB(message),
	})
}

func (h *LiveChatHandler) publishWithRetry(ctx context.Context, channel string, event any, attempts int) error {
	var err error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			timer := time.NewTimer(time.Duration(i) * 150 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		if err = h.Publisher.Publish(ctx, channel, event); err == nil {
			return nil
		}
	}
	return err
}

func (h *LiveChatHandler) isBanned(ctx context.Context, streamID, userID uuid.UUID) (bool, error) {
	_, err := h.Queries.GetActiveLiveChatBan(ctx, db.GetActiveLiveChatBanParams{
		StreamID: streamID, UserID: userID,
	})
	if err == nil {
		return true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return false, err
}

func (h *LiveChatHandler) roleFor(user *db.User, stream db.LiveStream) string {
	if user == nil {
		return "viewer"
	}
	if user.ID == stream.HostUserID {
		return "host"
	}
	if _, ok := h.moderators[user.ID]; ok {
		return "moderator"
	}
	return "viewer"
}

func (h *LiveChatHandler) canModerate(user *db.User, stream db.LiveStream) bool {
	if user == nil {
		return false
	}
	if user.ID == stream.HostUserID {
		return true
	}
	_, ok := h.moderators[user.ID]
	return ok
}

func (h *LiveChatHandler) unavailable(c echo.Context, contextMsg string, err error) error {
	slog.Error("live chat unavailable", "err", err, "context", contextMsg)
	return shared.RespondError(c, shared.NewAPIError(shared.CodeLiveChatUnavailable,
		"live chat is temporarily unavailable; retry").
		WithCause(err).WithStatus(http.StatusServiceUnavailable))
}

func parseLiveStreamID(c echo.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	return id, err == nil
}

func bindLiveChatJSON(c echo.Context, dst any) error {
	c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, liveChatBodyLimit)
	return c.Bind(dst)
}

func normalizeLiveChatBody(raw string) (string, error) {
	body := strings.ReplaceAll(raw, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")
	body = strings.TrimSpace(body)
	if body == "" {
		return "", errors.New("body must not be empty")
	}
	if utf8.RuneCountInString(body) > liveChatMessageMaxRune {
		return "", fmt.Errorf("body must be at most %d characters", liveChatMessageMaxRune)
	}
	for _, r := range body {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return "", errors.New("body contains a control character")
		}
	}
	return body, nil
}

func liveChatChannel(streamID uuid.UUID) string {
	return "live:" + streamID.String()
}

func liveChatDisplayName(user *db.User) string {
	if user == nil {
		return "Guest"
	}
	if user.DisplayName.Valid && strings.TrimSpace(user.DisplayName.String) != "" {
		return user.DisplayName.String
	}
	return user.Username
}

func liveChatMessageFromDB(message db.LiveChatMessage) liveChatMessageJSON {
	author := &liveChatAuthorJSON{
		Name:     message.AuthorName,
		Username: message.AuthorUsername,
		Role:     message.AuthorRole,
	}
	if message.UserID.Valid {
		author.ID = message.UserID.UUID.String()
	}
	return liveChatMessageJSON{
		ID:          message.ID,
		ClientMsgID: message.ClientMsgID.String(),
		Author:      author,
		Body:        message.Body,
		CreatedAt:   message.CreatedAt.UTC(),
		Deleted:     message.DeletedAt.Valid,
	}
}

func liveChatHistoryItem(message db.LiveChatMessage) any {
	if message.DeletedAt.Valid {
		return liveChatTombstoneJSON{ID: message.ID, Deleted: true}
	}
	return liveChatMessageFromDB(message)
}

func liveChatBanFromRow(row db.ListActiveLiveChatBansRow) liveChatBanJSON {
	name := row.Username
	if row.DisplayName.Valid && strings.TrimSpace(row.DisplayName.String) != "" {
		name = row.DisplayName.String
	}
	return liveChatBanJSON{
		UserID:    row.UserID.String(),
		Name:      name,
		Username:  row.Username,
		Reason:    row.Reason,
		CreatedAt: row.CreatedAt.UTC(),
		ExpiresAt: nullTimePtr(row.ExpiresAt),
	}
}

func liveChatBanFromDB(ban db.LiveChatBan, username, name string) liveChatBanJSON {
	return liveChatBanJSON{
		UserID:    ban.UserID.String(),
		Name:      name,
		Username:  username,
		Reason:    ban.Reason,
		CreatedAt: ban.CreatedAt.UTC(),
		ExpiresAt: nullTimePtr(ban.ExpiresAt),
	}
}
