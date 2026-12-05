// Package handlers - feed_foryou.go implements the
// request-time personalised feed:
//
//	GET /api/feed/for-you
//
// The chronological home feed (/api/feed/home) is unchanged.
// This endpoint ranks the same visible READY set with a
// lightweight, fully database-side formula; see
// sqlc/queries/videos.sql (ListForYouFeedVideos) for the
// scoring contract. There is no Redis, worker, or precomputed
// affinity table: likes and view events affect the next
// request immediately.
//
// Pagination is offset based because ranking is score based,
// not key based. The cursor freezes the per-session random
// seed and the as_of clock so every page ranks against the
// same values; otherwise page 2 would shuffle and could
// repeat or skip videos.
package handlers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// timeNowUTC is a package var so tests can freeze the
// ranking clock without sleeping.
var timeNowUTC = func() time.Time { return time.Now().UTC() }

const (
	forYouDefaultLimit = 10
	forYouMaxLimit     = 20
	forYouMaxOffset    = 200
)

// forYouStore is the consumer-side interface the personalised
// feed needs. *db.Queries satisfies it.
type forYouStore interface {
	ListForYouFeedVideos(ctx context.Context, arg db.ListForYouFeedVideosParams) ([]db.ListForYouFeedVideosRow, error)
}

// ForYouHandler holds the dependencies for the For-You feed.
type ForYouHandler struct {
	Queries forYouStore
	R2      r2ObjectStore
	Cfg     *shared.APIConfig
}

// NewForYouHandler builds a ForYouHandler. Each dependency is
// required; a nil would surface as a 500 in production, so
// catch it at startup.
func NewForYouHandler(queries *db.Queries, r2 *shared.R2Client, cfg *shared.APIConfig) (*ForYouHandler, error) {
	if queries == nil {
		return nil, fmt.Errorf("NewForYouHandler: queries is nil")
	}
	if r2 == nil {
		return nil, fmt.Errorf("NewForYouHandler: r2 is nil")
	}
	if cfg == nil {
		return nil, fmt.Errorf("NewForYouHandler: cfg is nil")
	}
	return &ForYouHandler{Queries: queries, R2: r2, Cfg: cfg}, nil
}

// newForYouHandlerForTest lets the test suite build the
// handler directly from interfaces.
func newForYouHandlerForTest(store forYouStore, r2 r2ObjectStore, cfg *shared.APIConfig) *ForYouHandler {
	return &ForYouHandler{Queries: store, R2: r2, Cfg: cfg}
}

// ForYouFeed returns one ranked page. Auth is OPTIONAL like
// the home feed: anonymous callers get popularity + freshness
// + jitter only, authenticated callers additionally get topic
// and author affinity plus the seen penalty.
func (h *ForYouHandler) ForYouFeed(c echo.Context) error {
	if h.Queries == nil || h.R2 == nil || h.Cfg == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "for-you handler not configured"))
	}

	viewerID, hasViewer := middleware.UserIDFromContext(c)
	c.Response().Header().Add(echo.HeaderVary, "Authorization")

	limit, err := parseForYouLimit(c.QueryParam("limit"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, err.Error()))
	}
	cur, err := shared.DecodeForYouCursor(c.QueryParam("cursor"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid cursor"))
	}
	if cur.Offset > forYouMaxOffset {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "cursor offset out of range"))
	}
	if cur.Offset > 0 && cur.AsOf.IsZero() {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid cursor"))
	}

	// First page: mint a session seed and freeze the ranking
	// clock. Subsequent pages reuse both from the cursor.
	if cur.AsOf.IsZero() {
		seed, serr := randomForYouSeed()
		if serr != nil {
			slog.Error("ForYouFeed: generate seed", "err", serr)
			return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "rank feed"))
		}
		cur = shared.ForYouCursor{Seed: seed, AsOf: timeNowUTC()}
	}

	seedKey := "anon"
	if hasViewer {
		seedKey = "user:" + viewerID.String()
	}

	params := db.ListForYouFeedVideosParams{
		AsOf:       cur.AsOf,
		SeedKey:    seedKey,
		Seed:       int64(cur.Seed),
		ViewerID:   uuid.NullUUID{UUID: viewerID, Valid: hasViewer},
		PageOffset: int32(cur.Offset),
		PageLimit:  int32(limit),
	}

	ctx := c.Request().Context()
	rows, err := h.Queries.ListForYouFeedVideos(ctx, params)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondList(c, []VideoObject{}, nil)
		}
		slog.Error("ListForYouFeedVideos failed", "err", err, "viewer_id", viewerLogValue(viewerID, hasViewer))
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load for-you feed"))
	}

	items := make([]VideoObject, 0, len(rows))
	for _, r := range rows {
		item, merr := videoObjectFromForYouRow(ctx, h.R2, h.Cfg, r, viewerID, hasViewer)
		if merr != nil {
			slog.Error("presign for-you owner avatar failed", "err", merr, "user_id", r.UserID2)
			return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load for-you avatar URLs"))
		}
		items = append(items, item)
	}

	var nextCursor *string
	nextOffset := cur.Offset + len(rows)
	if len(rows) == limit && nextOffset <= forYouMaxOffset {
		nc := shared.EncodeForYouCursor(shared.ForYouCursor{
			Offset: nextOffset,
			Seed:   cur.Seed,
			AsOf:   cur.AsOf,
		})
		nextCursor = &nc
	}
	return shared.RespondList(c, items, nextCursor)
}

// videoObjectFromForYouRow maps the ranking row into the same
// wire VideoObject as the home feed. The adapter keeps a
// single mapper (videoObjectFromFeedRow) as the source of
// truth for every field except the score, which is not part
// of the public contract.
func videoObjectFromForYouRow(ctx context.Context, r2 r2ObjectStore, cfg *shared.APIConfig, r db.ListForYouFeedVideosRow, viewerID uuid.UUID, hasViewer bool) (VideoObject, error) {
	return videoObjectFromFeedRow(ctx, r2, cfg, db.ListFeedVideosRow{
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
		Hashtags:        r.Hashtags,
	}, viewerID, hasViewer)
}

func parseForYouLimit(raw string) (int, error) {
	if raw == "" {
		return forYouDefaultLimit, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("limit must be an integer")
	}
	if n <= 0 {
		return 0, fmt.Errorf("limit must be > 0")
	}
	if n > forYouMaxLimit {
		n = forYouMaxLimit
	}
	return n, nil
}

func randomForYouSeed() (uint64, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(b[:]), nil
}
