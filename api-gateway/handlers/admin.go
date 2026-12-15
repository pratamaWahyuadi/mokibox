// Package handlers - admin.go implements the admin-only
// endpoints. They are mounted under /api/admin behind
// RequireAdmin (routes.go) and provide the single permanent
// admin with moderation reads and deletes that intentionally
// bypass the visibility filters used by the public API.
//
// The handlers still re-check IsAdmin defensively: a future
// routing change must never turn one of these endpoints into a
// public one by accident.
package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// adminReadStore is the read surface for the admin endpoints.
// *db.Queries satisfies it.
type adminReadStore interface {
	GetVideoByID(ctx context.Context, id uuid.UUID) (db.Video, error)
	GetCommentByID(ctx context.Context, id uuid.UUID) (db.GetCommentByIDRow, error)
	GetUserByID(ctx context.Context, id uuid.UUID) (db.User, error)
	GetUserProfileWithStats(ctx context.Context, arg db.GetUserProfileWithStatsParams) (db.GetUserProfileWithStatsRow, error)
	ListVideosByUserForAdmin(ctx context.Context, arg db.ListVideosByUserForAdminParams) ([]db.ListVideosByUserForAdminRow, error)
	GetBanAppealByID(ctx context.Context, id uuid.UUID) (db.BanAppeal, error)
	GetBanAppealByIDWithUser(ctx context.Context, id uuid.UUID) (db.GetBanAppealByIDWithUserRow, error)
	ListBanAppeals(ctx context.Context, arg db.ListBanAppealsParams) ([]db.ListBanAppealsRow, error)
}

// adminTxStore is the write surface executed inside one
// transaction so the mutation and its audit row commit
// together. *db.Queries (as bound by Queries.WithTx) satisfies
// it.
type adminTxStore interface {
	MarkVideoDeleted(ctx context.Context, arg db.MarkVideoDeletedParams) (db.Video, error)
	CountCommentSubtree(ctx context.Context, commentID uuid.UUID) (int32, error)
	DeleteCommentByID(ctx context.Context, id uuid.UUID) error
	DecrementCommentsCountBy(ctx context.Context, arg db.DecrementCommentsCountByParams) error
	BanUser(ctx context.Context, arg db.BanUserParams) (db.User, error)
	UnbanUser(ctx context.Context, id uuid.UUID) (db.User, error)
	SupersedeOpenBanAppealsForUser(ctx context.Context, userID uuid.UUID) error
	CloseOpenBanAppealsForBan(ctx context.Context, banID uuid.UUID) error
	ReviewBanAppeal(ctx context.Context, arg db.ReviewBanAppealParams) (db.BanAppeal, error)
	InsertAdminAudit(ctx context.Context, arg db.InsertAdminAuditParams) (db.AdminAuditLog, error)
}

// AdminLiveStopper force-ends a host's streams and kicks the
// MediaMTX publisher. *LiveHandler satisfies it; the field is
// nil when LIVE_ENABLED=false.
type AdminLiveStopper interface {
	StopStreamsForHost(ctx context.Context, hostUserID uuid.UUID) error
}

// ChatDisconnector closes every Centrifugo connection for one
// local user subject. shared.CentrifugoClient satisfies it.
type ChatDisconnector interface {
	Disconnect(ctx context.Context, userID string) error
}

// AdminHandler holds the dependencies for admin endpoints.
type AdminHandler struct {
	Queries adminReadStore
	Run     txRunner[adminTxStore]
	Queue   TaskEnqueuer
	// Live and Chat are optional post-commit side effects of a ban.
	// They are wired in routes.go once the live/chat handlers exist;
	// nil means the feature is disabled for this deployment.
	Live AdminLiveStopper
	Chat ChatDisconnector
}

// NewAdminHandler builds an AdminHandler from production dependencies.
func NewAdminHandler(q *db.Queries, dbHandle *sql.DB, queue TaskEnqueuer) (*AdminHandler, error) {
	if q == nil {
		return nil, fmt.Errorf("NewAdminHandler: queries is nil")
	}
	if dbHandle == nil {
		return nil, fmt.Errorf("NewAdminHandler: db is nil")
	}
	if queue == nil {
		return nil, fmt.Errorf("NewAdminHandler: queue is nil")
	}
	return &AdminHandler{
		Queries: q,
		Run: NewSQLTxRunner(dbHandle, func(tx *sql.Tx) adminTxStore {
			return q.WithTx(tx)
		}),
		Queue: queue,
	}, nil
}

// newAdminHandlerForTest builds the handler from interfaces so
// unit tests can inject stubs without a live Postgres.
func newAdminHandlerForTest(store adminReadStore, runner txRunner[adminTxStore], queue TaskEnqueuer) *AdminHandler {
	return &AdminHandler{Queries: store, Run: runner, Queue: queue}
}

// adminFromContext returns the authenticated admin or writes the
// corresponding 401/403 envelope. RequireAdmin already enforces
// this on the route group; the duplicate check keeps the handler
// safe if it is ever mounted elsewhere.
func adminFromContext(c echo.Context) (*db.User, error) {
	user, ok := middleware.UserFromContext(c)
	if !ok || user == nil {
		return nil, shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}
	if !middleware.IsAdmin(user) {
		return nil, shared.RespondError(c, shared.Wrap(shared.ErrForbidden, "admin access required"))
	}
	return user, nil
}

// auditMetadata marshals a small JSON object for
// admin_audit_log.metadata. The values are always UUIDs, ints
// and bools, so Marshal cannot fail in practice; a failure
// degrades to an empty object rather than dropping the audit row.
func auditMetadata(values map[string]any) json.RawMessage {
	raw, err := json.Marshal(values)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return raw
}

func insertAudit(ctx context.Context, q adminTxStore, actorID uuid.UUID, action, targetType string, targetID uuid.UUID, metadata map[string]any) error {
	_, err := q.InsertAdminAudit(ctx, db.InsertAdminAuditParams{
		ActorUserID: uuid.NullUUID{UUID: actorID, Valid: true},
		ActorType:   "admin",
		Action:      action,
		TargetType:  sql.NullString{String: targetType, Valid: true},
		TargetID:    uuid.NullUUID{UUID: targetID, Valid: true},
		Metadata:    auditMetadata(metadata),
	})
	if err != nil {
		slog.Error("admin audit insert failed", "err", err, "action", action, "target_id", targetID)
		return shared.Wrap(shared.ErrInternal, "write admin audit log")
	}
	return nil
}

// DeleteVideo handles DELETE /api/admin/videos/:id.
// Any video can be deleted, regardless of owner. Mirrors the
// owner path: tombstone the row, enqueue the 24h R2 cleanup,
// and record the action. The tombstone + audit commit together.
func (h *AdminHandler) DeleteVideo(c echo.Context) error {
	if h.Queries == nil || h.Run == nil || h.Queue == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "admin handler not configured"))
	}
	admin, err := adminFromContext(c)
	if err != nil {
		return err
	}
	videoID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid video id"))
	}
	ctx := c.Request().Context()

	video, err := h.Queries.GetVideoByID(ctx, videoID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "video not found"))
		}
		slog.Error("admin delete video: load", "err", err, "video_id", videoID, "admin_id", admin.ID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load video"))
	}
	if video.Status == "DELETED" {
		// Idempotent: the cleanup task is already in flight.
		return shared.RespondNoContent(c)
	}

	var tombstoned bool
	err = h.Run.Run(ctx, func(q adminTxStore) error {
		if _, err := q.MarkVideoDeleted(ctx, db.MarkVideoDeletedParams{
			ID:     videoID,
			UserID: video.UserID,
		}); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				// Lost a race with the owner or another
				// admin: treat as already deleted.
				return nil
			}
			slog.Error("admin delete video: mark deleted", "err", err, "video_id", videoID, "admin_id", admin.ID)
			return shared.Wrap(shared.ErrInternal, "mark video deleted")
		}
		if err := insertAudit(ctx, q, admin.ID, "video.delete", "video", videoID, map[string]any{
			"owner_user_id": video.UserID.String(),
		}); err != nil {
			return err
		}
		tombstoned = true
		return nil
	})
	if err != nil {
		return shared.RespondError(c, err)
	}
	if !tombstoned {
		return shared.RespondNoContent(c)
	}

	// Best-effort, exactly like the owner path: the tombstone is
	// already durable and the worker re-enqueues itself if this
	// task is lost.
	if _, err := h.Queue.EnqueueCleanupVideo(shared.CleanupVideoPayload{
		VideoID: videoID.String(),
	}, 24*time.Hour); err != nil {
		slog.Warn("admin delete video: enqueue cleanup", "err", err, "video_id", videoID)
	}
	return shared.RespondNoContent(c)
}

// adminBanRequest is the body of POST /api/admin/users/:id/ban.
// duration_hours omitted/null means a permanent ban.
type adminBanRequest struct {
	Reason        string `json:"reason"`
	DurationHours *int32 `json:"duration_hours"`
}

type adminBanResponse struct {
	UserID      uuid.UUID `json:"user_id"`
	BanID       uuid.UUID `json:"ban_id"`
	Reason      string    `json:"reason"`
	BannedAt    string    `json:"banned_at"`
	BannedUntil *string   `json:"banned_until"`
	Warnings    []string  `json:"warnings"`
}

const (
	adminBanReasonMaxRunes = 500
	adminBanMaxHours       = 87600 // ten years; permanent is represented by NULL
)

func bindAdminBanRequest(c echo.Context) (adminBanRequest, error) {
	var req adminBanRequest
	if err := c.Bind(&req); err != nil {
		return req, shared.Wrap(shared.ErrValidation, "invalid JSON body")
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Reason == "" {
		return req, shared.Wrap(shared.ErrValidation, "reason is required")
	}
	if len([]rune(req.Reason)) > adminBanReasonMaxRunes {
		return req, shared.Wrap(shared.ErrValidation, fmt.Sprintf("reason must be at most %d characters", adminBanReasonMaxRunes))
	}
	if req.DurationHours != nil && (*req.DurationHours < 1 || *req.DurationHours > adminBanMaxHours) {
		return req, shared.Wrap(shared.ErrValidation,
			fmt.Sprintf("duration_hours must be between 1 and %d, or omitted for a permanent ban", adminBanMaxHours))
	}
	return req, nil
}

// BanUser handles POST /api/admin/users/:id/ban.
//
// The ban columns are the source of truth for visibility: every
// public read filters through user_is_banned(), so committing the
// row is enough to hide the account and its content. Force-ending a
// live stream and disconnecting Centrifugo happen after the commit
// and are best-effort: a failure returns 200 with a warning because
// undoing a durable ban to retry a kick would leave the account
// visible again.
func (h *AdminHandler) BanUser(c echo.Context) error {
	if h.Queries == nil || h.Run == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "admin handler not configured"))
	}
	admin, err := adminFromContext(c)
	if err != nil {
		return err
	}
	targetID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid user id"))
	}
	req, err := bindAdminBanRequest(c)
	if err != nil {
		return shared.RespondError(c, err)
	}

	ctx := c.Request().Context()
	target, err := h.Queries.GetUserByID(ctx, targetID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "user not found"))
		}
		slog.Error("admin ban user: load target", "err", err, "user_id", targetID, "admin_id", admin.ID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load user"))
	}
	if target.ID == admin.ID || middleware.IsAdmin(&target) {
		return shared.RespondError(c, shared.Wrap(shared.ErrForbidden, "admin account cannot be banned"))
	}
	if target.DeletedAt.Valid {
		return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "user not found"))
	}

	banID := uuid.New()
	duration := sql.NullInt32{}
	if req.DurationHours != nil {
		duration = sql.NullInt32{Int32: *req.DurationHours, Valid: true}
	}
	var durationValue any
	if req.DurationHours != nil {
		durationValue = *req.DurationHours
	}

	var banned db.User
	err = h.Run.Run(ctx, func(q adminTxStore) error {
		row, err := q.BanUser(ctx, db.BanUserParams{
			DurationHours: duration,
			Reason:        req.Reason,
			BanID:         banID,
			ID:            targetID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return shared.Wrap(shared.ErrNotFound, "user not found")
			}
			slog.Error("admin ban user: update", "err", err, "user_id", targetID, "admin_id", admin.ID)
			return shared.Wrap(shared.ErrInternal, "ban user")
		}
		if err := insertAudit(ctx, q, admin.ID, "user.ban", "user", targetID, map[string]any{
			"ban_id":         banID.String(),
			"reason":         req.Reason,
			"banned_until":   nullTimeValue(row.BannedUntil),
			"permanent":      !row.BannedUntil.Valid,
			"duration_hours": durationValue,
		}); err != nil {
			return err
		}
		// A fresh ban period supersedes any still-open appeal from the
		// previous period; the new ban_id gives the user one new appeal.
		if err := q.SupersedeOpenBanAppealsForUser(ctx, targetID); err != nil {
			slog.Error("admin ban user: supersede appeals", "err", err, "user_id", targetID, "admin_id", admin.ID)
			return shared.Wrap(shared.ErrInternal, "supersede ban appeals")
		}
		banned = row
		return nil
	})
	if err != nil {
		return shared.RespondError(c, err)
	}

	// Post-commit side effects. Detach from the request context so a
	// browser retry/disconnect cannot turn a committed ban into a
	// half-applied one; the warnings surface any failure.
	warnings := make([]string, 0, 2)
	sideCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if h.Live != nil {
		if err := h.Live.StopStreamsForHost(sideCtx, targetID); err != nil {
			slog.Warn("admin ban user: stop live streams", "err", err, "user_id", targetID)
			warnings = append(warnings, "live_streams_not_stopped")
		}
	}
	if h.Chat != nil {
		if err := h.Chat.Disconnect(sideCtx, targetID.String()); err != nil {
			slog.Warn("admin ban user: disconnect chat", "err", err, "user_id", targetID)
			warnings = append(warnings, "chat_disconnect_failed")
		}
	}

	resp := adminBanResponse{
		UserID:   targetID,
		BanID:    banID,
		Reason:   req.Reason,
		BannedAt: rfc3339(banned.BannedAt.Time),
		Warnings: warnings,
	}
	if banned.BannedUntil.Valid {
		v := rfc3339(banned.BannedUntil.Time)
		resp.BannedUntil = &v
	}
	return shared.RespondOK(c, resp)
}

// UnbanUser handles DELETE /api/admin/users/:id/ban. It clears the
// whole ban period (permanent, timed, or a stale expired one) and
// writes one audit row. An already-clean account is a 204 no-op.
func (h *AdminHandler) UnbanUser(c echo.Context) error {
	if h.Queries == nil || h.Run == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "admin handler not configured"))
	}
	admin, err := adminFromContext(c)
	if err != nil {
		return err
	}
	targetID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid user id"))
	}

	ctx := c.Request().Context()
	target, err := h.Queries.GetUserByID(ctx, targetID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "user not found"))
		}
		slog.Error("admin unban user: load target", "err", err, "user_id", targetID, "admin_id", admin.ID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load user"))
	}
	if !target.BannedAt.Valid {
		return shared.RespondNoContent(c)
	}

	var oldBanID *string
	if target.BanID.Valid {
		v := target.BanID.UUID.String()
		oldBanID = &v
	}
	err = h.Run.Run(ctx, func(q adminTxStore) error {
		if _, err := q.UnbanUser(ctx, targetID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return shared.Wrap(shared.ErrNotFound, "user not found")
			}
			slog.Error("admin unban user: update", "err", err, "user_id", targetID, "admin_id", admin.ID)
			return shared.Wrap(shared.ErrInternal, "unban user")
		}
		if target.BanID.Valid {
			if err := q.CloseOpenBanAppealsForBan(ctx, target.BanID.UUID); err != nil {
				slog.Error("admin unban user: close appeals", "err", err, "user_id", targetID, "admin_id", admin.ID)
				return shared.Wrap(shared.ErrInternal, "close ban appeals")
			}
		}
		return insertAudit(ctx, q, admin.ID, "user.unban", "user", targetID, map[string]any{
			"old_ban_id":       oldBanID,
			"old_reason":       target.BanReason,
			"old_banned_until": nullTimeValue(target.BannedUntil),
			"was_active":       shared.BanActive(target.BannedAt, target.BannedUntil),
		})
	})
	if err != nil {
		return shared.RespondError(c, err)
	}
	return shared.RespondNoContent(c)
}

// DeleteComment handles DELETE /api/admin/comments/:id.
// Deletes the comment and its whole subtree, decrements the
// video counter by the subtree size, and records the action in
// the same transaction (consistent with the owner path).
func (h *AdminHandler) DeleteComment(c echo.Context) error {
	if h.Queries == nil || h.Run == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "admin handler not configured"))
	}
	admin, err := adminFromContext(c)
	if err != nil {
		return err
	}
	commentID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid comment id"))
	}
	ctx := c.Request().Context()

	comment, err := h.Queries.GetCommentByID(ctx, commentID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "comment not found"))
		}
		slog.Error("admin delete comment: load", "err", err, "comment_id", commentID, "admin_id", admin.ID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load comment"))
	}

	err = h.Run.Run(ctx, func(q adminTxStore) error {
		subtree, err := q.CountCommentSubtree(ctx, commentID)
		if err != nil {
			slog.Error("admin delete comment: count subtree", "err", err, "comment_id", commentID, "admin_id", admin.ID)
			return shared.Wrap(shared.ErrInternal, "count comment subtree")
		}
		if err := q.DeleteCommentByID(ctx, commentID); err != nil {
			slog.Error("admin delete comment: delete row", "err", err, "comment_id", commentID, "admin_id", admin.ID)
			return shared.Wrap(shared.ErrInternal, "delete comment")
		}
		if subtree > 0 {
			if err := q.DecrementCommentsCountBy(ctx, db.DecrementCommentsCountByParams{
				ID:            comment.VideoID,
				CommentsCount: subtree,
			}); err != nil {
				slog.Error("admin delete comment: decrement counter", "err", err, "video_id", comment.VideoID, "subtree", subtree)
				return shared.Wrap(shared.ErrInternal, "update comments count")
			}
		}
		return insertAudit(ctx, q, admin.ID, "comment.delete", "comment", commentID, map[string]any{
			"video_id":      comment.VideoID.String(),
			"owner_user_id": comment.UserID.String(),
			"subtree_size":  subtree,
		})
	})
	if err != nil {
		return shared.RespondError(c, err)
	}
	return shared.RespondNoContent(c)
}

// AdminUserProfileResponse is the unfiltered admin view of a user.
type AdminUserProfileResponse struct {
	ID             uuid.UUID  `json:"id"`
	ZitadelID      string     `json:"zitadel_id"`
	Username       string     `json:"username"`
	DisplayName    *string    `json:"display_name"`
	Bio            *string    `json:"bio"`
	AvatarURL      *string    `json:"avatar_url"`
	IsPrivate      bool       `json:"is_private"`
	IsActive       bool       `json:"is_active"`
	Role           string     `json:"role"`
	DeletedAt      *string    `json:"deleted_at"`
	CreatedAt      string     `json:"created_at"`
	FollowerCount  int64      `json:"follower_count"`
	FollowingCount int64      `json:"following_count"`
	BannedAt       *string    `json:"banned_at"`
	BannedUntil    *string    `json:"banned_until"`
	BanReason      string     `json:"ban_reason"`
	BanID          *uuid.UUID `json:"ban_id"`
	IsBanned       bool       `json:"is_banned"`
}

// GetUser handles GET /api/admin/users/:id. Includes tombstoned
// (is_active=false) rows, which the public profile endpoint hides.
func (h *AdminHandler) GetUser(c echo.Context) error {
	if h.Queries == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "admin handler not configured"))
	}
	admin, err := adminFromContext(c)
	if err != nil {
		return err
	}
	targetID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid user id"))
	}
	ctx := c.Request().Context()

	row, err := h.Queries.GetUserProfileWithStats(ctx, db.GetUserProfileWithStatsParams{
		ID:         targetID,
		FollowerID: admin.ID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "user not found"))
		}
		slog.Error("admin get user", "err", err, "user_id", targetID, "admin_id", admin.ID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load user"))
	}

	var deletedAt *string
	if row.DeletedAt.Valid {
		v := rfc3339(row.DeletedAt.Time)
		deletedAt = &v
	}
	var banID *uuid.UUID
	if row.BanID.Valid {
		v := row.BanID.UUID
		banID = &v
	}
	return shared.RespondOK(c, AdminUserProfileResponse{
		ID:             row.ID,
		ZitadelID:      row.ZitadelID,
		Username:       row.Username,
		DisplayName:    nullStringValue(row.DisplayName),
		Bio:            nullStringValue(row.Bio),
		AvatarURL:      nullStringValue(row.AvatarUrl),
		IsPrivate:      row.IsPrivate,
		IsActive:       row.IsActive,
		Role:           row.Role,
		DeletedAt:      deletedAt,
		CreatedAt:      rfc3339(row.CreatedAt),
		FollowerCount:  row.FollowerCount,
		FollowingCount: row.FollowingCount,
		BannedAt:       nullTimeValue(row.BannedAt),
		BannedUntil:    nullTimeValue(row.BannedUntil),
		BanReason:      row.BanReason,
		BanID:          banID,
		IsBanned:       shared.BanActive(row.BannedAt, row.BannedUntil),
	})
}

// AdminUserVideoItem is one row in the unfiltered admin video list.
type AdminUserVideoItem struct {
	ID            uuid.UUID `json:"id"`
	Title         *string   `json:"title"`
	Status        string    `json:"status"`
	CreatedAt     string    `json:"created_at"`
	DeletedAt     *string   `json:"deleted_at"`
	LikesCount    int32     `json:"likes_count"`
	ViewsCount    int32     `json:"views_count"`
	CommentsCount int32     `json:"comments_count"`
}

// GetUserVideos handles GET /api/admin/users/:id/videos.
// Returns every status, including DELETED tombstones.
func (h *AdminHandler) GetUserVideos(c echo.Context) error {
	if h.Queries == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "admin handler not configured"))
	}
	admin, err := adminFromContext(c)
	if err != nil {
		return err
	}
	targetID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid user id"))
	}
	ctx := c.Request().Context()

	if _, err := h.Queries.GetUserProfileWithStats(ctx, db.GetUserProfileWithStatsParams{
		ID:         targetID,
		FollowerID: admin.ID,
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "user not found"))
		}
		slog.Error("admin list user videos: load user", "err", err, "user_id", targetID, "admin_id", admin.ID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load user"))
	}

	limit, err := parseLimit(c.QueryParam("limit"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, err.Error()))
	}
	cursorCreated, cursorID, err := shared.DecodeCursor(c.QueryParam("cursor"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, err.Error()))
	}

	rows, err := h.Queries.ListVideosByUserForAdmin(ctx, db.ListVideosByUserForAdminParams{
		UserID:        targetID,
		CursorCreated: sql.NullTime{Time: cursorCreated, Valid: !cursorCreated.IsZero()},
		CursorID:      uuid.NullUUID{UUID: cursorID, Valid: cursorID != uuid.Nil},
		PageLimit:     int32(limit),
	})
	if err != nil {
		slog.Error("admin list user videos", "err", err, "user_id", targetID, "admin_id", admin.ID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "list user videos"))
	}

	items := make([]AdminUserVideoItem, 0, len(rows))
	for _, r := range rows {
		var deletedAt *string
		if r.DeletedAt.Valid {
			v := rfc3339(r.DeletedAt.Time)
			deletedAt = &v
		}
		items = append(items, AdminUserVideoItem{
			ID:            r.ID,
			Title:         nullStringValue(r.Title),
			Status:        r.Status,
			CreatedAt:     rfc3339(r.CreatedAt),
			DeletedAt:     deletedAt,
			LikesCount:    r.LikesCount,
			ViewsCount:    r.ViewsCount,
			CommentsCount: r.CommentsCount,
		})
	}
	var nextCursor *string
	if len(rows) == limit {
		nc := shared.EncodeCursor(rows[len(rows)-1].CreatedAt, rows[len(rows)-1].ID)
		nextCursor = &nc
	}
	return shared.RespondList(c, items, nextCursor)
}

// AdminVideoDetailResponse is the unfiltered admin view of a video.
type AdminVideoDetailResponse struct {
	ID              uuid.UUID `json:"id"`
	UserID          uuid.UUID `json:"user_id"`
	Title           *string   `json:"title"`
	Description     *string   `json:"description"`
	Status          string    `json:"status"`
	RetryCount      int32     `json:"retry_count"`
	CreatedAt       string    `json:"created_at"`
	DeletedAt       *string   `json:"deleted_at"`
	LikesCount      int32     `json:"likes_count"`
	ViewsCount      int32     `json:"views_count"`
	CommentsCount   int32     `json:"comments_count"`
	AllowDownload   bool      `json:"allow_download"`
	DurationSeconds *int32    `json:"duration_seconds"`
	R2Key           string    `json:"r2_key"`
	HlsPrefix       *string   `json:"hls_prefix"`
	ThumbnailKey    *string   `json:"thumbnail_key"`
}

// GetVideo handles GET /api/admin/videos/:id. Returns any status,
// including PROCESSING, FAILED and DELETED.
func (h *AdminHandler) GetVideo(c echo.Context) error {
	if h.Queries == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "admin handler not configured"))
	}
	admin, err := adminFromContext(c)
	if err != nil {
		return err
	}
	videoID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid video id"))
	}
	ctx := c.Request().Context()

	video, err := h.Queries.GetVideoByID(ctx, videoID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "video not found"))
		}
		slog.Error("admin get video", "err", err, "video_id", videoID, "admin_id", admin.ID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load video"))
	}

	var deletedAt *string
	if video.DeletedAt.Valid {
		v := rfc3339(video.DeletedAt.Time)
		deletedAt = &v
	}
	var durationSeconds *int32
	if video.DurationSeconds.Valid {
		v := video.DurationSeconds.Int32
		durationSeconds = &v
	}
	return shared.RespondOK(c, AdminVideoDetailResponse{
		ID:              video.ID,
		UserID:          video.UserID,
		Title:           nullStringValue(video.Title),
		Description:     nullStringValue(video.Description),
		Status:          video.Status,
		RetryCount:      video.RetryCount,
		CreatedAt:       rfc3339(video.CreatedAt),
		DeletedAt:       deletedAt,
		LikesCount:      video.LikesCount,
		ViewsCount:      video.ViewsCount,
		CommentsCount:   video.CommentsCount,
		AllowDownload:   video.AllowDownload,
		DurationSeconds: durationSeconds,
		R2Key:           video.R2Key,
		HlsPrefix:       nullStringValue(video.HlsPrefix),
		ThumbnailKey:    nullStringValue(video.ThumbnailKey),
	})
}

// AdminCommentDetailResponse is the unfiltered admin view of a comment.
type AdminCommentDetailResponse struct {
	ID          uuid.UUID  `json:"id"`
	VideoID     uuid.UUID  `json:"video_id"`
	UserID      uuid.UUID  `json:"user_id"`
	ParentID    *uuid.UUID `json:"parent_id"`
	Content     string     `json:"content"`
	CreatedAt   string     `json:"created_at"`
	Username    string     `json:"username"`
	DisplayName *string    `json:"display_name"`
	AvatarURL   *string    `json:"avatar_url"`
	IsPrivate   bool       `json:"is_private"`
}

// GetComment handles GET /api/admin/comments/:id. Comments are
// hard-deleted, so a missing row is always 404; the query joins
// the author without any is_active/ban predicate.
func (h *AdminHandler) GetComment(c echo.Context) error {
	if h.Queries == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "admin handler not configured"))
	}
	admin, err := adminFromContext(c)
	if err != nil {
		return err
	}
	commentID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid comment id"))
	}
	ctx := c.Request().Context()

	comment, err := h.Queries.GetCommentByID(ctx, commentID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "comment not found"))
		}
		slog.Error("admin get comment", "err", err, "comment_id", commentID, "admin_id", admin.ID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load comment"))
	}

	var parentID *uuid.UUID
	if comment.ParentID.Valid {
		v := comment.ParentID.UUID
		parentID = &v
	}
	return shared.RespondOK(c, AdminCommentDetailResponse{
		ID:          comment.ID,
		VideoID:     comment.VideoID,
		UserID:      comment.UserID,
		ParentID:    parentID,
		Content:     comment.Content,
		CreatedAt:   rfc3339(comment.CreatedAt),
		Username:    comment.Username,
		DisplayName: nullStringValue(comment.DisplayName),
		AvatarURL:   nullStringValue(comment.AvatarUrl),
		IsPrivate:   comment.IsPrivate,
	})
}

// nullStringValue returns a pointer for JSON rendering and nil
// when the database column is NULL.
func nullStringValue(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	return &v.String
}

// nullTimeValue formats a nullable timestamp for JSON, returning nil
// for a NULL column. Used by the admin user view for ban metadata.
func nullTimeValue(v sql.NullTime) *string {
	if !v.Valid {
		return nil
	}
	s := rfc3339(v.Time)
	return &s
}

// Compile-time guard: the production querier must satisfy both
// admin surfaces. A sqlc regeneration that drops a query fails
// the build here instead of at request time.
var (
	_ adminReadStore = (*db.Queries)(nil)
	_ adminTxStore   = (*db.Queries)(nil)
)
