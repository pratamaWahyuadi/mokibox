// Package handlers - favorite.go implements saved videos
// (bookmarks, issue #65):
//
//	POST   /api/videos/:id/save  - save a video (204, idempotent)
//	DELETE /api/videos/:id/save  - unsave a video (204, idempotent)
//	GET    /api/me/saved         - the caller's saved videos
//
// Saving uses the shared visibility rule, so a video the
// caller cannot see is a 404. Unsaving does not: it only ever
// touches the caller's own row and always answers 204, which
// lets a user drop a video that has since become private.
package handlers

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// favoriteStore is the consumer-side interface favorite.go
// needs. *db.Queries satisfies it.
type favoriteStore interface {
	visibilityStore
	InsertFavorite(ctx context.Context, arg db.InsertFavoriteParams) error
	DeleteFavorite(ctx context.Context, arg db.DeleteFavoriteParams) error
	ListFavoriteVideos(ctx context.Context, arg db.ListFavoriteVideosParams) ([]db.ListFavoriteVideosRow, error)
}

// FavoriteHandler serves the saved-videos endpoints.
type FavoriteHandler struct {
	Queries favoriteStore
	R2      r2ObjectStore
	Cfg     *shared.APIConfig
}

// NewFavoriteHandler builds a FavoriteHandler from the
// production concretes. A nil argument is a wiring bug.
func NewFavoriteHandler(queries *db.Queries, r2 *shared.R2Client, cfg *shared.APIConfig) (*FavoriteHandler, error) {
	if queries == nil || r2 == nil || cfg == nil {
		return nil, fmt.Errorf("NewFavoriteHandler: queries, r2 and config must be non-nil")
	}
	return &FavoriteHandler{Queries: queries, R2: r2, Cfg: cfg}, nil
}

// SaveVideo handles POST /api/videos/:id/save.
func (h *FavoriteHandler) SaveVideo(c echo.Context) error {
	user, videoID, err := parseAuthVideoParam(c)
	if err != nil {
		return shared.RespondError(c, err)
	}
	ctx := c.Request().Context()
	if _, err := assertVideoOwnerOrVisible(ctx, h.Queries, user.ID, videoID); err != nil {
		return shared.RespondError(c, err)
	}
	if err := h.Queries.InsertFavorite(ctx, db.InsertFavoriteParams{UserID: user.ID, VideoID: videoID}); err != nil {
		slog.Error("InsertFavorite failed", "err", err, "user_id", user.ID, "video_id", videoID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "save video"))
	}
	return c.NoContent(http.StatusNoContent)
}

// UnsaveVideo handles DELETE /api/videos/:id/save.
func (h *FavoriteHandler) UnsaveVideo(c echo.Context) error {
	user, videoID, err := parseAuthVideoParam(c)
	if err != nil {
		return shared.RespondError(c, err)
	}
	if err := h.Queries.DeleteFavorite(c.Request().Context(), db.DeleteFavoriteParams{UserID: user.ID, VideoID: videoID}); err != nil {
		slog.Error("DeleteFavorite failed", "err", err, "user_id", user.ID, "video_id", videoID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "unsave video"))
	}
	return c.NoContent(http.StatusNoContent)
}

// ListSaved handles GET /api/me/saved, most recently saved
// first.
func (h *FavoriteHandler) ListSaved(c echo.Context) error {
	viewerID, ok := middleware.UserIDFromContext(c)
	if !ok {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}
	limit, err := parseLimit(c.QueryParam("limit"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, err.Error()))
	}
	cursorTS, cursorID, err := shared.DecodeCursor(c.QueryParam("cursor"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid cursor"))
	}

	params := db.ListFavoriteVideosParams{ViewerID: viewerID, PageLimit: int32(limit)}
	if !cursorTS.IsZero() {
		params.CursorSaved = sql.NullTime{Time: cursorTS, Valid: true}
		params.CursorID = uuid.NullUUID{UUID: cursorID, Valid: true}
	}

	ctx := c.Request().Context()
	rows, err := h.Queries.ListFavoriteVideos(ctx, params)
	if err != nil {
		slog.Error("ListFavoriteVideos failed", "err", err, "user_id", viewerID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load saved videos"))
	}

	items := make([]VideoObject, 0, len(rows))
	for _, r := range rows {
		item, err := videoObjectFromFeedRow(ctx, h.R2, h.Cfg, feedRowFromFavorite(r), viewerID, true)
		if err != nil {
			slog.Error("presign saved video owner avatar failed", "err", err, "user_id", r.UserID2)
			return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load saved video avatar URLs"))
		}
		items = append(items, item)
	}

	var nextCursor *string
	if len(rows) == limit {
		last := rows[len(rows)-1]
		nc := shared.EncodeCursor(last.SavedAt, last.ID)
		nextCursor = &nc
	}
	return shared.RespondList(c, items, nextCursor)
}

// feedRowFromFavorite reuses the feed mapper: the two rows
// share the same video + owner columns, and every row in this
// list is saved by definition.
func feedRowFromFavorite(r db.ListFavoriteVideosRow) db.ListFeedVideosRow {
	return db.ListFeedVideosRow{
		ID:              r.ID,
		UserID:          r.UserID,
		Title:           r.Title,
		Description:     r.Description,
		R2Key:           r.R2Key,
		HlsPrefix:       r.HlsPrefix,
		ThumbnailKey:    r.ThumbnailKey,
		DurationSeconds: r.DurationSeconds,
		Status:          r.Status,
		RetryCount:      r.RetryCount,
		LikesCount:      r.LikesCount,
		ViewsCount:      r.ViewsCount,
		CommentsCount:   r.CommentsCount,
		CreatedAt:       r.CreatedAt,
		DeletedAt:       r.DeletedAt,
		AllowDownload:   r.AllowDownload,
		DownloadKey:     r.DownloadKey,
		UserID2:         r.UserID2,
		UserUsername:    r.UserUsername,
		UserDisplayName: r.UserDisplayName,
		UserAvatarUrl:   r.UserAvatarUrl,
		UserAvatarKey:   r.UserAvatarKey,
		UserIsPrivate:   r.UserIsPrivate,
		LikedByMe:       r.LikedByMe,
		SavedByMe:       true,
		Hashtags:        r.Hashtags,
	}
}
