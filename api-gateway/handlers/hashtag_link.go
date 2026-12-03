// Package handlers - hashtag_link.go owns the write-side
// hashtag pipeline used by upload confirm.
//
// Linking happens in the SAME transaction as the
// PENDING_UPLOAD -> PROCESSING transition: a video that is
// confirmed but has no hashtag rows would be permanently
// undiscoverable, and there is no reconciliation job for
// hashtags. Any failure here aborts the tx and the video stays
// PENDING_UPLOAD so the client can retry.
package handlers

import (
	"context"
	"database/sql"
	"log/slog"
	"slices"

	"github.com/google/uuid"

	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
	"github.com/pratamaWahyuadi/mokibox/shared/hashtag"
)

// hashtagLinkStore is the subset of the tx-bound sqlc querier
// needed to persist the parsed tags.
type hashtagLinkStore interface {
	UpsertHashtag(ctx context.Context, name string) (db.Hashtag, error)
	InsertVideoHashtag(ctx context.Context, arg db.InsertVideoHashtagParams) error
}

// linkVideoHashtags parses the video description and links
// every canonical tag to the video. A NULL/empty description
// is a no-op. The parser caps the result at
// hashtag.MaxPerVideo.
func linkVideoHashtags(ctx context.Context, q hashtagLinkStore, videoID uuid.UUID, description sql.NullString) error {
	if !description.Valid || description.String == "" {
		return nil
	}
	tags := hashtag.Extract(description.String)
	if len(tags) == 0 {
		return nil
	}
	// Upsert in a deterministic (sorted) order. Each new tag
	// row stays locked until commit, so two confirms that list
	// the same new tags in opposite order ("#a #b" vs "#b #a")
	// would otherwise deadlock. The caption order carries no
	// meaning in video_hashtags, so sorting changes nothing
	// observable.
	tags = slices.Clone(tags)
	slices.Sort(tags)
	for _, tag := range tags {
		row, err := q.UpsertHashtag(ctx, tag)
		if err != nil {
			slog.Error("upsert hashtag failed", "err", err, "video_id", videoID, "tag", tag)
			return shared.Wrap(shared.ErrInternal, "upsert hashtag")
		}
		if err := q.InsertVideoHashtag(ctx, db.InsertVideoHashtagParams{
			VideoID:   videoID,
			HashtagID: row.ID,
		}); err != nil {
			slog.Error("link hashtag failed", "err", err, "video_id", videoID, "tag", tag)
			return shared.Wrap(shared.ErrInternal, "link hashtag")
		}
	}
	slog.Info("hashtags linked", "video_id", videoID, "count", len(tags))
	return nil
}
