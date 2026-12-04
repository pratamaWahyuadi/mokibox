// Command backfill_downloads creates the issue #121 MP4
// download artifact for READY videos that predate the
// download feature (download_key IS NULL).
//
// Raw uploads are deleted after a successful transcode, so
// the only source left is the 720p HLS variant. The tool
// downloads that variant from R2, remuxes it to MP4 with
// `-c copy -movflags +faststart -bsf:a aac_adtstoasc` (no
// re-encode), uploads downloads/<video_id>/video.mp4 and
// fills videos.download_key with the READY-guarded query.
//
// Usage:
//
//	WORKER_DATABASE_URL=postgres://tiktok_worker:...@host/tiktok \
//	R2_ACCOUNT_ID=... R2_ACCESS_KEY_ID=... R2_SECRET_ACCESS_KEY=... \
//	R2_BUCKET=... R2_ENDPOINT=... \
//	  go run ./scripts/backfill_downloads
//
// Flags:
//
//	-dry-run   list candidates and their object counts only
//	-batch     rows fetched per page (default 100)
//	-limit     stop after N videos (0 = all)
//
// Safe to re-run: SetVideoDownloadKeyIfReady only fills a
// READY row whose key is still empty, so a second run skips
// everything and a concurrent run cannot clobber the first
// artifact.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

func main() {
	dryRun := flag.Bool("dry-run", false, "list candidates only; do not write")
	batch := flag.Int("batch", 100, "rows fetched per page")
	limit := flag.Int("limit", 0, "stop after N videos (0 = all)")
	flag.Parse()

	if *batch <= 0 {
		slog.Error("backfill-downloads: -batch must be > 0")
		os.Exit(2)
	}
	if *limit < 0 {
		slog.Error("backfill-downloads: -limit must be >= 0")
		os.Exit(2)
	}
	dsn := os.Getenv("WORKER_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		slog.Error("backfill-downloads: WORKER_DATABASE_URL or DATABASE_URL is required")
		os.Exit(2)
	}

	ctx := context.Background()
	sqlDB, err := shared.NewSQLDB(ctx, dsn, 2, 1)
	if err != nil {
		slog.Error("backfill-downloads: open db", "err", err)
		os.Exit(1)
	}
	defer func() { _ = sqlDB.Close() }()

	r2, err := shared.NewR2Client(ctx, shared.R2Config{
		AccountID:       os.Getenv("R2_ACCOUNT_ID"),
		AccessKeyID:     os.Getenv("R2_ACCESS_KEY_ID"),
		SecretAccessKey: os.Getenv("R2_SECRET_ACCESS_KEY"),
		Bucket:          os.Getenv("R2_BUCKET"),
		Endpoint:        os.Getenv("R2_ENDPOINT"),
	})
	if err != nil {
		slog.Error("backfill-downloads: init R2", "err", err)
		os.Exit(1)
	}

	stats, err := run(ctx, db.New(sqlDB), r2, *dryRun, *batch, *limit)
	if err != nil {
		slog.Error("backfill-downloads: run failed", "err", err, "stats", stats)
		os.Exit(1)
	}
	slog.Info("backfill-downloads: done",
		"scanned", stats.scanned,
		"created", stats.created,
		"skipped", stats.skipped,
		"failed", stats.failed,
		"dry_run", *dryRun,
	)
	if stats.failed > 0 {
		os.Exit(1)
	}
}

type stats struct {
	scanned int
	created int
	skipped int
	failed  int
}

func run(ctx context.Context, q *db.Queries, r2 *shared.R2Client, dryRun bool, batch, limit int) (stats, error) {
	var out stats
	lastID := uuid.Nil
	for {
		rows, err := q.ListReadyVideosMissingDownloadKey(ctx, db.ListReadyVideosMissingDownloadKeyParams{
			ID:    lastID,
			Limit: int32(batch),
		})
		if err != nil {
			return out, fmt.Errorf("list candidates: %w", err)
		}
		if len(rows) == 0 {
			return out, nil
		}
		for _, row := range rows {
			if limit > 0 && out.scanned >= limit {
				return out, nil
			}
			out.scanned++
			lastID = row.ID
			if !row.HlsPrefix.Valid || row.HlsPrefix.String == "" {
				out.skipped++
				slog.Warn("backfill-downloads: READY row without hls_prefix",
					"video_id", row.ID)
				continue
			}
			keys, err := r2.ListObjectsByPrefix(ctx, row.HlsPrefix.String+"/720p/", 0)
			if err != nil {
				out.failed++
				slog.Error("backfill-downloads: list 720p objects",
					"err", err, "video_id", row.ID)
				continue
			}
			if dryRun {
				slog.Info("backfill-downloads: DRY RUN candidate",
					"video_id", row.ID, "objects", len(keys))
				continue
			}
			if len(keys) == 0 {
				out.skipped++
				slog.Warn("backfill-downloads: no 720p objects, skip", "video_id", row.ID)
				continue
			}
			if err := processVideo(ctx, q, r2, row, keys); err != nil {
				out.failed++
				slog.Error("backfill-downloads: video failed",
					"err", err, "video_id", row.ID)
				continue
			}
			out.created++
		}
		if len(rows) < batch {
			return out, nil
		}
	}
}

func processVideo(ctx context.Context, q *db.Queries, r2 *shared.R2Client, row db.ListReadyVideosMissingDownloadKeyRow, keys []string) error {
	workDir, err := os.MkdirTemp("", "backfill-download-*")
	if err != nil {
		return fmt.Errorf("mkdir temp: %w", err)
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	for _, key := range keys {
		name := path.Base(key)
		if name == "" || name == "." || name == "/" {
			return fmt.Errorf("unsafe object name %q", key)
		}
		if err := r2.Download(ctx, key, filepath.Join(workDir, name)); err != nil {
			return fmt.Errorf("download %s: %w", key, err)
		}
	}

	playlist := filepath.Join(workDir, "index.m3u8")
	if _, err := os.Stat(playlist); err != nil {
		return fmt.Errorf("720p index.m3u8 missing: %w", err)
	}
	mp4Path := filepath.Join(workDir, "video.mp4")

	ffctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ffctx, "ffmpeg",
		"-y",
		"-i", playlist,
		"-c", "copy",
		"-bsf:a", "aac_adtstoasc",
		"-movflags", "+faststart",
		"-f", "mp4",
		mp4Path,
	)
	cmd.Dir = workDir
	if out, err := cmd.CombinedOutput(); err != nil {
		tail := string(out)
		if len(tail) > 1024 {
			tail = tail[len(tail)-1024:]
		}
		return fmt.Errorf("ffmpeg remux: %w (stderr: %s)", err, tail)
	}

	downloadKey := fmt.Sprintf("downloads/%s/video.mp4", row.ID)
	if err := r2.UploadFile(ctx, downloadKey, mp4Path, "video/mp4"); err != nil {
		return fmt.Errorf("upload artifact: %w", err)
	}

	updated, err := q.SetVideoDownloadKeyIfReady(ctx, db.SetVideoDownloadKeyIfReadyParams{
		ID:          row.ID,
		DownloadKey: sql.NullString{String: downloadKey, Valid: true},
	})
	if err != nil {
		_ = r2.DeleteObjects(ctx, []string{downloadKey})
		return fmt.Errorf("persist key: %w", err)
	}
	if updated == 0 {
		// Another worker/run filled the key first, or the
		// row stopped being READY. Remove our duplicate
		// artifact rather than leaking it.
		_ = r2.DeleteObjects(ctx, []string{downloadKey})
		slog.Info("backfill-downloads: row already handled, artifact removed",
			"video_id", row.ID)
	}
	return nil
}
