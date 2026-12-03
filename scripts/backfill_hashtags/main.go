// Command backfill_hashtags re-parses every video description
// through the canonical hashtag parser and rewrites the
// video_hashtags junction (issue #110).
//
// It exists because the hashtag write path was added to
// POST /api/videos/confirm after videos already existed. The
// confirm path keeps new rows in sync; this tool covers the
// rows that predate it. It is safe to re-run: each video's
// links are deleted and rebuilt inside one transaction, so a
// crashed or interrupted run leaves every video either fully
// linked or untouched.
//
// Usage:
//
//	DATABASE_URL=postgres://tiktok_api:...@host/tiktok \
//	  go run ./scripts/backfill_hashtags
//
// Flags:
//
//	-dry-run     parse and report only; write nothing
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
		"dry_run", *dryRun,
	)
}

type stats struct {
	videos int
	tags   int
	links  int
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
			if dryRun {
				out.links += len(tags)
				if len(tags) > 0 {
					slog.Info("backfill-hashtags: would link", "video_id", v.id, "tags", tags)
				}
			} else if err := relinkVideo(ctx, sqlDB, q, v.id, tags); err != nil {
				return out, fmt.Errorf("relink video %s: %w", v.id, err)
			} else {
				out.links += len(tags)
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

// relinkVideo replaces one video's links atomically. Delete +
// re-insert (rather than upsert-only) is what makes a re-run
// converge after the caption changed or a tag was removed.
func relinkVideo(ctx context.Context, sqlDB *sql.DB, q *db.Queries, videoID uuid.UUID, tags []string) error {
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	qtx := q.WithTx(tx)
	if err := qtx.DeleteVideoHashtags(ctx, videoID); err != nil {
		return fmt.Errorf("delete links: %w", err)
	}
	// Sorted upsert order keeps lock acquisition consistent
	// with the confirm path (and with concurrent backfills).
	tags = slices.Clone(tags)
	slices.Sort(tags)
	for _, name := range tags {
		tag, err := qtx.UpsertHashtag(ctx, name)
		if err != nil {
			return fmt.Errorf("upsert %q: %w", name, err)
		}
		if err := qtx.InsertVideoHashtag(ctx, db.InsertVideoHashtagParams{
			VideoID:   videoID,
			HashtagID: tag.ID,
		}); err != nil {
			return fmt.Errorf("link %q: %w", name, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	committed = true
	return nil
}
