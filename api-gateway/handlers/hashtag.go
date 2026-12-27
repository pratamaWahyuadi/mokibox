// Package handlers - hashtag.go implements the hashtag read
// endpoints (issue #110):
//
//	GET /api/hashtags/search?q=<prefix>&limit=<n>
//	GET /api/hashtags/trending?limit=<n>
//	GET /api/hashtags/:name
//	GET /api/hashtags/:name/videos?limit=<n>&cursor=<c>
//
// All four are auth-OPTIONAL like the feed and search
// endpoints: an anonymous caller sees public videos only; a
// logged-in viewer additionally sees their own videos and
// private accounts they follow. The visibility predicate
// lives in SQL so it cannot drift between the count and the
// list.
//
// The routes are registered even when HASHTAGS_ENABLED=false;
// each handler returns 404 in that case so the read surface is
// hidden without a route-table change. The write path in
// ConfirmUpload always runs, so flipping the flag on later
// does not require a backfill.
package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
	"github.com/pratamaWahyuadi/mokibox/shared/hashtag"
)

const hashtagCacheTTL = 60 * time.Second

// hashtagStore is the consumer-side interface the hashtag
// handlers need. *db.Queries satisfies it.
type hashtagStore interface {
	GetHashtagByName(ctx context.Context, name string) (db.Hashtag, error)
	CountVisibleVideosByHashtag(ctx context.Context, arg db.CountVisibleVideosByHashtagParams) (int64, error)
	ListVideosByHashtag(ctx context.Context, arg db.ListVideosByHashtagParams) ([]db.ListVideosByHashtagRow, error)
	SearchHashtags(ctx context.Context, arg db.SearchHashtagsParams) ([]db.SearchHashtagsRow, error)
	ListTrendingHashtags(ctx context.Context, arg db.ListTrendingHashtagsParams) ([]db.ListTrendingHashtagsRow, error)
}

// HashtagHandler holds the dependencies for the hashtag read
// endpoints.
type HashtagHandler struct {
	Queries hashtagStore
	R2      r2ObjectStore
	Cfg     *shared.APIConfig
	Cache   *hashtagCache
}

// NewHashtagHandler builds the production handler. The cache
// is created here so routes.go does not have to know about it.
func NewHashtagHandler(queries *db.Queries, r2 *shared.R2Client, cfg *shared.APIConfig) (*HashtagHandler, error) {
	if queries == nil {
		return nil, fmt.Errorf("NewHashtagHandler: queries is nil")
	}
	if r2 == nil {
		return nil, fmt.Errorf("NewHashtagHandler: r2 is nil")
	}
	if cfg == nil {
		return nil, fmt.Errorf("NewHashtagHandler: cfg is nil")
	}
	return &HashtagHandler{Queries: queries, R2: r2, Cfg: cfg, Cache: newHashtagCache()}, nil
}

// newHashtagHandlerForTest builds the handler directly from
// interfaces; the cache is optional.
func newHashtagHandlerForTest(store hashtagStore, r2 r2ObjectStore, cfg *shared.APIConfig) *HashtagHandler {
	return &HashtagHandler{Queries: store, R2: r2, Cfg: cfg, Cache: newHashtagCache()}
}

type hashtagSummary struct {
	Name        string `json:"name"`
	VideosCount int64  `json:"videos_count"`
}

func (h *HashtagHandler) enabled(c echo.Context) bool {
	if h == nil || h.Cfg == nil || !h.Cfg.HashtagsEnabled {
		_ = shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "hashtag feature disabled"))
		return false
	}
	return true
}

// GetHashtag returns metadata for one canonical tag.
func (h *HashtagHandler) GetHashtag(c echo.Context) error {
	if !h.enabled(c) {
		return nil
	}
	if h.Queries == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "hashtag handler not configured"))
	}

	name := hashtag.NormalizeName(c.Param("name"))
	if !hashtag.ValidName(name) {
		return shared.RespondError(c, shared.NewAPIError(shared.CodeValidationError, "invalid hashtag name").
			WithDetails(shared.FieldError{Field: "name", Message: "must be 1-100 letters, digits or underscores without '#'"}))
	}

	viewerID, hasViewer := middleware.UserIDFromContext(c)
	c.Response().Header().Add(echo.HeaderVary, "Authorization")

	ctx := c.Request().Context()
	row, err := h.Queries.GetHashtagByName(ctx, name)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "hashtag not found"))
		}
		slog.Error("GetHashtagByName failed", "err", err, "name", name)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load hashtag"))
	}

	cacheKey := fmt.Sprintf("hashtag:count:%s:%s", name, viewerKey(viewerID, hasViewer))
	if cached, ok := h.Cache.get(cacheKey); ok {
		if summary, ok := cached.(hashtagSummary); ok {
			return shared.RespondOK(c, summary)
		}
	}

	count, err := h.Queries.CountVisibleVideosByHashtag(ctx, db.CountVisibleVideosByHashtagParams{
		HashtagID: row.ID,
		ViewerID:  uuid.NullUUID{UUID: viewerID, Valid: hasViewer},
	})
	if err != nil {
		slog.Error("CountVisibleVideosByHashtag failed", "err", err, "name", name)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "count hashtag videos"))
	}

	summary := hashtagSummary{Name: row.Name, VideosCount: count}
	h.Cache.set(cacheKey, summary, hashtagCacheTTL)
	return shared.RespondOK(c, summary)
}

// ListHashtagVideos returns a cursor-paginated page of visible
// videos linked to the tag.
func (h *HashtagHandler) ListHashtagVideos(c echo.Context) error {
	if !h.enabled(c) {
		return nil
	}
	if h.Queries == nil || h.R2 == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "hashtag handler not configured"))
	}

	name := hashtag.NormalizeName(c.Param("name"))
	if !hashtag.ValidName(name) {
		return shared.RespondError(c, shared.NewAPIError(shared.CodeValidationError, "invalid hashtag name").
			WithDetails(shared.FieldError{Field: "name", Message: "must be 1-100 letters, digits or underscores without '#'"}))
	}

	limit, err := parseLimit(c.QueryParam("limit"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, err.Error()))
	}
	cursorTS, cursorID, err := shared.DecodeCursor(c.QueryParam("cursor"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid cursor"))
	}

	viewerID, hasViewer := middleware.UserIDFromContext(c)
	c.Response().Header().Add(echo.HeaderVary, "Authorization")

	ctx := c.Request().Context()
	tag, err := h.Queries.GetHashtagByName(ctx, name)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "hashtag not found"))
		}
		slog.Error("GetHashtagByName failed", "err", err, "name", name)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load hashtag"))
	}

	params := db.ListVideosByHashtagParams{
		ViewerID:  uuid.NullUUID{UUID: viewerID, Valid: hasViewer},
		HashtagID: tag.ID,
		PageLimit: int32(limit),
	}
	if !cursorTS.IsZero() {
		params.CursorCreated = sql.NullTime{Time: cursorTS, Valid: true}
		params.CursorID = uuid.NullUUID{UUID: cursorID, Valid: true}
	}

	rows, err := h.Queries.ListVideosByHashtag(ctx, params)
	if err != nil {
		slog.Error("ListVideosByHashtag failed", "err", err, "name", name)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load hashtag videos"))
	}

	items := make([]VideoObject, 0, len(rows))
	for _, r := range rows {
		item, err := videoObjectFromHashtagRow(ctx, h.R2, h.Cfg, r, viewerID, hasViewer)
		if err != nil {
			slog.Error("presign hashtag video owner avatar failed", "err", err, "user_id", r.UserID2)
			return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load hashtag video avatar URLs"))
		}
		items = append(items, item)
	}

	var nextCursor *string
	if len(rows) == limit {
		nc := shared.EncodeCursor(rows[len(rows)-1].CreatedAt, rows[len(rows)-1].ID)
		nextCursor = &nc
	}
	return shared.RespondList(c, items, nextCursor)
}

// SearchHashtags returns prefix matches ordered by visible
// video count. An invalid prefix yields an empty list rather
// than an error so the autocomplete field never flashes a 400
// while the user is typing.
func (h *HashtagHandler) SearchHashtags(c echo.Context) error {
	if !h.enabled(c) {
		return nil
	}
	if h.Queries == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "hashtag handler not configured"))
	}

	prefix := hashtag.NormalizeName(c.QueryParam("q"))
	if prefix == "" {
		return shared.RespondList(c, []hashtagSummary{}, nil)
	}
	// NormalizeName only trims/lowercases; a non-tag rune means
	// the prefix cannot match any stored name.
	for _, r := range prefix {
		if !hashtag.ValidName(string(r)) {
			return shared.RespondList(c, []hashtagSummary{}, nil)
		}
	}
	if len([]rune(prefix)) > hashtag.MaxLength {
		return shared.RespondList(c, []hashtagSummary{}, nil)
	}

	limit, err := parseLimit(c.QueryParam("limit"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, err.Error()))
	}

	viewerID, hasViewer := middleware.UserIDFromContext(c)
	c.Response().Header().Add(echo.HeaderVary, "Authorization")

	rows, err := h.Queries.SearchHashtags(c.Request().Context(), db.SearchHashtagsParams{
		Prefix:    escapeSQLWildcards(prefix),
		ViewerID:  uuid.NullUUID{UUID: viewerID, Valid: hasViewer},
		PageLimit: int32(limit),
	})
	if err != nil {
		slog.Error("SearchHashtags failed", "err", err)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "search hashtags"))
	}
	return shared.RespondList(c, hashtagSummaries(rows), nil)
}

// TrendingHashtags returns the top tags by visible video count
// in the last 24 hours. The result is cached for 60s per
// viewer scope.
func (h *HashtagHandler) TrendingHashtags(c echo.Context) error {
	if !h.enabled(c) {
		return nil
	}
	if h.Queries == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "hashtag handler not configured"))
	}

	limit, err := parseLimit(c.QueryParam("limit"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, err.Error()))
	}

	viewerID, hasViewer := middleware.UserIDFromContext(c)
	c.Response().Header().Add(echo.HeaderVary, "Authorization")

	cacheKey := fmt.Sprintf("hashtag:trending:%s:%d", viewerKey(viewerID, hasViewer), limit)
	if cached, ok := h.Cache.get(cacheKey); ok {
		if items, ok := cached.([]hashtagSummary); ok {
			return shared.RespondList(c, items, nil)
		}
	}

	rows, err := h.Queries.ListTrendingHashtags(c.Request().Context(), db.ListTrendingHashtagsParams{
		ViewerID:  uuid.NullUUID{UUID: viewerID, Valid: hasViewer},
		PageLimit: int32(limit),
	})
	if err != nil {
		slog.Error("ListTrendingHashtags failed", "err", err)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load trending hashtags"))
	}
	items := trendingSummaries(rows)
	h.Cache.set(cacheKey, items, hashtagCacheTTL)
	return shared.RespondList(c, items, nil)
}

func hashtagSummaries(rows []db.SearchHashtagsRow) []hashtagSummary {
	items := make([]hashtagSummary, 0, len(rows))
	for _, r := range rows {
		items = append(items, hashtagSummary{Name: r.Name, VideosCount: r.VideosCount})
	}
	return items
}

func trendingSummaries(rows []db.ListTrendingHashtagsRow) []hashtagSummary {
	items := make([]hashtagSummary, 0, len(rows))
	for _, r := range rows {
		items = append(items, hashtagSummary{Name: r.Name, VideosCount: r.VideosCount})
	}
	return items
}

func viewerKey(viewerID uuid.UUID, hasViewer bool) string {
	if !hasViewer {
		return "anon"
	}
	return viewerID.String()
}

func videoObjectFromHashtagRow(ctx context.Context, r2 r2ObjectStore, cfg *shared.APIConfig, r db.ListVideosByHashtagRow, viewerID uuid.UUID, hasViewer bool) (VideoObject, error) {
	isOwner := hasViewer && r.UserID == viewerID
	out := VideoObject{
		ID:            r.ID,
		UserID:        r.UserID,
		Status:        r.Status,
		RetryCount:    ownerRetryCount(isOwner, r.RetryCount),
		LikesCount:    int(r.LikesCount),
		ViewsCount:    int(r.ViewsCount),
		CommentsCount: int(r.CommentsCount),
		CreatedAt:     formatVideoTime(r.CreatedAt),
		LikedByMe:     r.LikedByMe,
		SavedByMe:     r.SavedByMe,
		IsOwner:       isOwner,
		Hashtags:      wireHashtags(r.Hashtags),
		CanDownload:   canDownload(hasViewer, isOwner, r.Status, r.DownloadKey, r.AllowDownload),
		AllowDownload: ownerAllowDownload(isOwner, r.AllowDownload),
	}
	if r.Title.Valid {
		v := r.Title.String
		out.Title = &v
	}
	if r.Description.Valid {
		v := r.Description.String
		out.Description = &v
	}
	if r.DurationSeconds.Valid {
		v := int(r.DurationSeconds.Int32)
		out.DurationSeconds = &v
	}
	out.ThumbnailURL = buildThumbnailURL(ctx, r2, cfg, r.ThumbnailKey, r.Status)
	out.HLSPlaylistURL = buildPlaylistURL(cfg, r.ID, r.Status)
	out.ShareURL = buildShareURL(cfg, r.ID, r.Status, r.UserIsPrivate)
	user, err := userSummaryFromRow(ctx, r2, cfg, r.UserDisplayName, r.UserAvatarUrl, r.UserAvatarKey, r.UserID2, r.UserUsername, r.UserIsPrivate)
	if err != nil {
		return VideoObject{}, err
	}
	out.User = userSummaryPtr(user)
	return out, nil
}
