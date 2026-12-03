// Command backfill_hashtags re-parses every video description
// through the canonical hashtag parser and reconciles the
// video_hashtags junction (issue #110).
//
// It exists because the hashtag write path was added to
// POST /api/videos/confirm after videos already existed. The
// confirm path keeps new rows in sync; this tool covers the
// rows that predate it. It is safe to re-run: for each video the
// desired tag set (parsed caption) is diffed against the
// existing links and ONLY the difference is written (missing
// links inserted, stale links deleted) inside one transaction,
// so a crashed or interrupted run leaves every video either
// fully reconciled or untouched, and a second run writes
// nothing.
//
// Usage:
//
//	DATABASE_URL=postgres://tiktok_api:...@host/tiktok \
//	  go run ./scripts/backfill_hashtags
//
// Flags:
//
//	-dry-run     parse, diff and report only; write nothing
//	-batch       rows fetched per page (default 500)
//	-limit       stop after N videos; 0 = all
//
// The tool deliberately does not create hashtag names that the
// parser would reject, so it can never widen the vocabulary the
// API accepts. Orphan hashtags (a tag no video references any
// more) are out of scope; they are harmless and are not
// garbage-collected here.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"slices"

	"github.com/google/uuid"

	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
	"github.com/pratamaWahyuadi/mokibox/shared/hashtag"
)

type videoRow struct {
	id          uuid.UUID
	description string
}

func main() {
	dryRun := flag.Bool("dry-run", false, "parse and report only; do not write")
	batch := flag.Int("batch", 500, "videos fetched per page")
	limit := flag.Int("limit", 0, "stop after N videos (0 = all)")
	flag.Parse()

	if *batch <= 0 {
		slog.Error("backfill-hashtags: -batch must be > 0")
		os.Exit(2)
	}
	if *limit < 0 {
		slog.Error("backfill-hashtags: -limit must be >= 0")
		os.Exit(2)
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		slog.Error("backfill-hashtags: DATABASE_URL is required")
		os.Exit(2)
	}

	ctx := context.Background()
	sqlDB, err := shared.NewSQLDB(ctx, dsn, 4, 1)
	if err != nil {
		slog.Error("backfill-hashtags: open db", "err", err)
		os.Exit(1)
	}
	defer func() { _ = sqlDB.Close() }()

	stats, err := run(ctx, sqlDB, db.New(sqlDB), *dryRun, *batch, *limit)
	if err != nil {
		slog.Error("backfill-hashtags: run failed", "err", err)
		os.Exit(1)
	}
	slog.Info("backfill-hashtags: done",
		"videos", stats.videos,
		"tags", stats.tags,
		"links", stats.links,
		"links_added", stats.added,
		"links_removed", stats.removed,
		"videos_changed", stats.changed,
		"dry_run", *dryRun,
	)
}

type stats struct {
	videos  int
	tags    int // desired tags parsed from captions
	links   int // desired links (equals tags; kept for log continuity)
	added   int // links inserted (or that would be, in dry-run)
	removed int // links deleted (or that would be, in dry-run)
	changed int // videos with at least one added/removed link
}

// run walks videos in primary-key order so the keyset pagination
// is deterministic without OFFSET drift. It reads a page fully
// before opening per-video transactions: a single connection
// cannot stream rows and run writes at the same time.
func run(ctx context.Context, sqlDB *sql.DB, q *db.Queries, dryRun bool, batch, limit int) (stats, error) {
	var out stats
	page := make([]videoRow, 0, batch)
	// uuid.Nil sorts before every real UUID, so the first
	// "id > $1" page starts at the beginning.
	lastID := uuid.Nil

	for {
		page = page[:0]
		rows, err := sqlDB.QueryContext(ctx, `
			SELECT id, description
			FROM videos
			WHERE description IS NOT NULL
			  AND description <> ''
			  AND id > $1
			ORDER BY id
			LIMIT $2`, lastID, batch)
		if err != nil {
			return out, fmt.Errorf("list videos after %s: %w", lastID, err)
		}
		for rows.Next() {
			var v videoRow
			if err := rows.Scan(&v.id, &v.description); err != nil {
				_ = rows.Close()
				return out, fmt.Errorf("scan video: %w", err)
			}
			page = append(page, v)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return out, fmt.Errorf("iterate videos: %w", err)
		}
		if err := rows.Close(); err != nil {
			return out, fmt.Errorf("close videos: %w", err)
		}
		if len(page) == 0 {
			return out, nil
		}

		for _, v := range page {
			tags := hashtag.Extract(v.description)
			out.videos++
			out.tags += len(tags)
			out.links += len(tags)
			added, removed, err := syncVideo(ctx, sqlDB, q, v.id, tags, dryRun)
			if err != nil {
				return out, fmt.Errorf("sync video %s: %w", v.id, err)
			}
			out.added += added
			out.removed += removed
			if added+removed > 0 {
				out.changed++
				if dryRun {
					slog.Info("backfill-hashtags: would change", "video_id", v.id, "add", added, "remove", removed)
				}
			}

			if limit > 0 && out.videos >= limit {
				return out, nil
			}
		}
		lastID = page[len(page)-1].id
		if len(page) < batch {
			return out, nil
		}
	}
}

// linkDiff computes what must change so a video's links equal
// the desired tag set: names to link (sorted, so tag rows are
// locked in the same order as the confirm path) and the ids of
// links whose tag is no longer in the caption.
func linkDiff(existing []db.ListVideoHashtagLinksRow, desired []string) (missing []string, staleIDs []uuid.UUID) {
	want := make(map[string]struct{}, len(desired))
	for _, name := range desired {
		want[name] = struct{}{}
	}
	have := make(map[string]struct{}, len(existing))
	for _, l := range existing {
		have[l.Name] = struct{}{}
		if _, ok := want[l.Name]; !ok {
			staleIDs = append(staleIDs, l.HashtagID)
		}
	}
	for name := range want {
		if _, ok := have[name]; !ok {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	return missing, staleIDs
}

// syncVideo reconciles one video's links with its parsed tags
// and returns how many links were added and removed. It writes
// only the difference, so a video that is already correct costs
// one read and no writes. With dryRun it reads and reports the
// difference without writing.
func syncVideo(ctx context.Context, sqlDB *sql.DB, q *db.Queries, videoID uuid.UUID, tags []string, dryRun bool) (added, removed int, err error) {
	if dryRun {
		existing, err := q.ListVideoHashtagLinks(ctx, videoID)
		if err != nil {
			return 0, 0, fmt.Errorf("list links: %w", err)
		}
		missing, stale := linkDiff(existing, tags)
		return len(missing), len(stale), nil
	}

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	qtx := q.WithTx(tx)
	existing, err := qtx.ListVideoHashtagLinks(ctx, videoID)
	if err != nil {
		return 0, 0, fmt.Errorf("list links: %w", err)
	}
	missing, stale := linkDiff(existing, tags)

	if len(stale) > 0 {
		n, err := qtx.DeleteVideoHashtagLinks(ctx, db.DeleteVideoHashtagLinksParams{
			VideoID:    videoID,
			HashtagIds: stale,
		})
		if err != nil {
			return 0, 0, fmt.Errorf("delete stale links: %w", err)
		}
		removed = int(n)
	}
	// missing is sorted: same lock order as the confirm path.
	for _, name := range missing {
		tag, err := qtx.UpsertHashtag(ctx, name)
		if err != nil {
			return 0, 0, fmt.Errorf("upsert %q: %w", name, err)
		}
		if err := qtx.InsertVideoHashtag(ctx, db.InsertVideoHashtagParams{
			VideoID:   videoID,
			HashtagID: tag.ID,
		}); err != nil {
			return 0, 0, fmt.Errorf("link %q: %w", name, err)
		}
		added++
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, fmt.Errorf("commit: %w", err)
	}
	committed = true
	return added, removed, nil
}
