package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// Chat DM by MokiBox user id. The gateway creates the Matrix direct
// room itself through an application service, so the app never needs
// anybody's Zitadel sub:
//
//	POST /api/chat/dm       start or reopen a direct chat (idempotent)
//	POST /api/chat/resolve  Matrix ids -> MokiBox users (names, avatars)
//
// Every "you may not talk to this person" reason (unknown, inactive,
// blocked either way, no marketplace grant) is a plain 404 so a caller
// cannot tell them apart.

const (
	chatResolveMax   = 50
	chatBodyMaxBytes = 8 * 1024
)

// chatMatrix is the slice of shared.MatrixClient the handler needs.
type chatMatrix interface {
	ServerName() string
	UserID(localpart string) string
	EnsureUser(ctx context.Context, localpart string) error
	CreateDirectRoom(ctx context.Context, creatorLocalpart, peerLocalpart string) (string, error)
	MarkDirect(ctx context.Context, userLocalpart, peerMatrixID, roomID string) error
}

type chatDMStore interface {
	GetUserByID(ctx context.Context, id uuid.UUID) (db.User, error)
	IsChatBlockedEitherWay(ctx context.Context, arg db.IsChatBlockedEitherWayParams) (bool, error)
	HasActiveMarketplaceContactPair(ctx context.Context, arg db.HasActiveMarketplaceContactPairParams) (bool, error)
	ListActiveUsersByZitadelIDs(ctx context.Context, zitadelIds []string) ([]db.User, error)
}

// chatDMTxStore is the per-pair transaction body.
type chatDMTxStore interface {
	LockChatDMPair(ctx context.Context, pairKey string) error
	GetChatDMRoom(ctx context.Context, arg db.GetChatDMRoomParams) (string, error)
	InsertChatDMRoom(ctx context.Context, arg db.InsertChatDMRoomParams) error
}

// ChatDMHandler serves the two chat endpoints above.
type ChatDMHandler struct {
	store  chatDMStore
	run    txRunner[chatDMTxStore]
	matrix chatMatrix
	r2     r2ObjectStore
	cfg    *shared.APIConfig
}

// NewChatDMHandler wires the production dependencies.
func NewChatDMHandler(queries *db.Queries, dbHandle *sql.DB, matrix chatMatrix, r2 r2ObjectStore, cfg *shared.APIConfig) (*ChatDMHandler, error) {
	if queries == nil || dbHandle == nil || matrix == nil || r2 == nil || cfg == nil {
		return nil, errors.New("NewChatDMHandler: nil dependency")
	}
	runner := NewSQLTxRunner(dbHandle, func(tx *sql.Tx) chatDMTxStore { return queries.WithTx(tx) })
	return &ChatDMHandler{store: queries, run: runner, matrix: matrix, r2: r2, cfg: cfg}, nil
}

type chatDMRequest struct {
	UserID    string  `json:"user_id"`
	ListingID *string `json:"listing_id"`
}

type chatUser struct {
	UserID       uuid.UUID `json:"user_id"`
	MatrixUserID string    `json:"matrix_user_id"`
	Username     string    `json:"username"`
	DisplayName  *string   `json:"display_name"`
	AvatarURL    *string   `json:"avatar_url"`
}

type chatDMResponse struct {
	RoomID  string   `json:"room_id"`
	Created bool     `json:"created"`
	Peer    chatUser `json:"peer"`
}

// decodeStrict rejects unknown fields (additionalProperties: false).
func decodeStrict(c echo.Context, dst any) error {
	c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, chatBodyMaxBytes)
	dec := json.NewDecoder(c.Request().Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return shared.Wrap(shared.ErrValidation, "invalid JSON body")
	}
	if dec.More() {
		return shared.Wrap(shared.ErrValidation, "invalid JSON body")
	}
	return nil
}

func (h *ChatDMHandler) toChatUser(ctx context.Context, u db.User) (chatUser, error) {
	avatar, err := resolveAvatarURL(ctx, h.r2, h.cfg, u.AvatarUrl, u.AvatarKey)
	if err != nil {
		return chatUser{}, err
	}
	out := chatUser{
		UserID:       u.ID,
		MatrixUserID: h.matrix.UserID(u.ZitadelID),
		Username:     u.Username,
		AvatarURL:    avatar,
	}
	if u.DisplayName.Valid {
		v := u.DisplayName.String
		out.DisplayName = &v
	}
	return out, nil
}

// StartDM handles POST /api/chat/dm.
func (h *ChatDMHandler) StartDM(c echo.Context) error {
	viewer, ok := middleware.UserFromContext(c)
	if !ok || viewer == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}
	var req chatDMRequest
	if err := decodeStrict(c, &req); err != nil {
		return shared.RespondError(c, err)
	}
	peerID, err := uuid.Parse(req.UserID)
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "user_id must be a UUID"))
	}
	var listingID uuid.UUID
	if req.ListingID != nil {
		if listingID, err = uuid.Parse(*req.ListingID); err != nil {
			return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "listing_id must be a UUID"))
		}
	}
	if peerID == viewer.ID {
		return shared.RespondError(c, shared.Wrap(shared.ErrChatSelf, "cannot chat with yourself"))
	}

	ctx := c.Request().Context()
	notFound := shared.Wrap(shared.ErrNotFound, "user not found")

	peer, err := h.store.GetUserByID(ctx, peerID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, notFound)
		}
		slog.Error("chat dm: load peer failed", "err", err)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load user"))
	}
	if !peer.IsActive {
		return shared.RespondError(c, notFound)
	}
	blocked, err := h.store.IsChatBlockedEitherWay(ctx, db.IsChatBlockedEitherWayParams{UserA: viewer.ID, UserB: peerID})
	if err != nil {
		slog.Error("chat dm: block check failed", "err", err)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "check block"))
	}
	if blocked {
		return shared.RespondError(c, notFound)
	}
	if req.ListingID != nil {
		granted, err := h.store.HasActiveMarketplaceContactPair(ctx, db.HasActiveMarketplaceContactPairParams{
			ListingID: listingID, UserA: viewer.ID, UserB: peerID,
		})
		if err != nil {
			slog.Error("chat dm: contact grant check failed", "err", err)
			return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "check contact grant"))
		}
		if !granted {
			return shared.RespondError(c, notFound)
		}
	}

	low, high := orderedPair(viewer.ID, peerID)
	var roomID string
	created := false
	err = h.run.Run(ctx, func(tx chatDMTxStore) error {
		if err := tx.LockChatDMPair(ctx, low.String()+":"+high.String()); err != nil {
			return shared.Wrap(shared.ErrInternal, "lock chat pair")
		}
		existing, err := tx.GetChatDMRoom(ctx, db.GetChatDMRoomParams{UserLow: low, UserHigh: high})
		if err == nil {
			roomID = existing
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return shared.Wrap(shared.ErrInternal, "load chat room")
		}

		room, err := h.createRoom(ctx, viewer.ZitadelID, peer.ZitadelID)
		if err != nil {
			return err
		}
		if err := tx.InsertChatDMRoom(ctx, db.InsertChatDMRoomParams{UserLow: low, UserHigh: high, RoomID: room}); err != nil {
			// The room exists on the homeserver but is not recorded; a
			// retry creates another one. Log the id so it can be cleaned.
			slog.Error("chat dm: record room failed", "err", err, "room_id", room)
			return shared.Wrap(shared.ErrInternal, "record chat room")
		}
		roomID, created = room, true
		return nil
	})
	if err != nil {
		return shared.RespondError(c, err)
	}

	peerOut, err := h.toChatUser(ctx, peer)
	if err != nil {
		slog.Error("chat dm: resolve peer avatar failed", "err", err, "user_id", peerID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load avatar URL"))
	}
	resp := chatDMResponse{RoomID: roomID, Created: created, Peer: peerOut}
	if created {
		return shared.RespondCreated(c, resp)
	}
	return shared.RespondOK(c, resp)
}

// createRoom provisions both accounts, creates the direct room as the
// caller and marks it in both users' m.direct. Any homeserver failure
// is a retryable 503.
func (h *ChatDMHandler) createRoom(ctx context.Context, callerSub, peerSub string) (string, error) {
	unavailable := func(step string, err error) error {
		slog.Error("chat dm: matrix step failed", "step", step, "err", err)
		return shared.Wrap(shared.ErrChatUnavailable, "chat is temporarily unavailable")
	}
	if err := h.matrix.EnsureUser(ctx, callerSub); err != nil {
		return "", unavailable("ensure caller", err)
	}
	if err := h.matrix.EnsureUser(ctx, peerSub); err != nil {
		return "", unavailable("ensure peer", err)
	}
	room, err := h.matrix.CreateDirectRoom(ctx, callerSub, peerSub)
	if err != nil {
		return "", unavailable("create room", err)
	}
	if err := h.matrix.MarkDirect(ctx, callerSub, h.matrix.UserID(peerSub), room); err != nil {
		return "", unavailable("mark direct (caller)", err)
	}
	if err := h.matrix.MarkDirect(ctx, peerSub, h.matrix.UserID(callerSub), room); err != nil {
		return "", unavailable("mark direct (peer)", err)
	}
	return room, nil
}

// orderedPair returns the two ids in the canonical order the table's
// CHECK expects (bytewise, which is how Postgres orders uuid).
func orderedPair(a, b uuid.UUID) (uuid.UUID, uuid.UUID) {
	if bytes.Compare(a[:], b[:]) < 0 {
		return a, b
	}
	return b, a
}

type chatResolveRequest struct {
	MatrixUserIDs []string `json:"matrix_user_ids"`
}

type chatResolveResponse struct {
	Users []chatUser `json:"users"`
}

// ResolveUsers handles POST /api/chat/resolve.
func (h *ChatDMHandler) ResolveUsers(c echo.Context) error {
	if _, ok := middleware.UserFromContext(c); !ok {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}
	var req chatResolveRequest
	if err := decodeStrict(c, &req); err != nil {
		return shared.RespondError(c, err)
	}
	if n := len(req.MatrixUserIDs); n == 0 || n > chatResolveMax {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation,
			fmt.Sprintf("matrix_user_ids must have 1 to %d items", chatResolveMax)))
	}

	suffix := ":" + h.matrix.ServerName()
	seen := make(map[string]struct{}, len(req.MatrixUserIDs))
	localparts := make([]string, 0, len(req.MatrixUserIDs))
	for _, id := range req.MatrixUserIDs {
		id = strings.TrimSpace(id)
		if !strings.HasPrefix(id, "@") || !strings.HasSuffix(strings.ToLower(id), strings.ToLower(suffix)) {
			continue
		}
		lp := strings.ToLower(id[1 : len(id)-len(suffix)])
		if lp == "" || strings.ContainsAny(lp, ":@ ") {
			continue
		}
		if _, dup := seen[lp]; dup {
			continue
		}
		seen[lp] = struct{}{}
		localparts = append(localparts, lp)
	}

	out := chatResolveResponse{Users: []chatUser{}}
	if len(localparts) == 0 {
		return shared.RespondOK(c, out)
	}
	ctx := c.Request().Context()
	users, err := h.store.ListActiveUsersByZitadelIDs(ctx, localparts)
	if err != nil {
		slog.Error("chat resolve: list users failed", "err", err)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "resolve users"))
	}
	for _, u := range users {
		cu, err := h.toChatUser(ctx, u)
		if err != nil {
			slog.Error("chat resolve: avatar failed", "err", err, "user_id", u.ID)
			return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load avatar URL"))
		}
		out.Users = append(out.Users, cu)
	}
	return shared.RespondOK(c, out)
}
