//go:build integration

package main

import (
	"context"
	"database/sql"
	"os"
	"slices"
	"testing"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

func linkNames(t *testing.T, d *sql.DB, videoID uuid.UUID) []string {
	t.Helper()
	rows, err := d.QueryContext(context.Background(), `
		SELECT h.name FROM video_hashtags vh JOIN hashtags h ON h.id = vh.hashtag_id
		WHERE vh.video_id = $1 ORDER BY h.name`, videoID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// linkXmins returns the row version (xmin) of every link of the
// video, keyed by tag name. A re-written row gets a new xmin.
func linkXmins(t *testing.T, d *sql.DB, videoID uuid.UUID) map[string]string {
	t.Helper()
	rows, err := d.QueryContext(context.Background(), `
		SELECT h.name, vh.xmin::text FROM video_hashtags vh JOIN hashtags h ON h.id = vh.hashtag_id
		WHERE vh.video_id = $1`, videoID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var n, x string
		if err := rows.Scan(&n, &x); err != nil {
			t.Fatal(err)
		}
		out[n] = x
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestBackfillWritesOnlyTheDifference(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is required for backfill integration test")
	}
	d, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ctx := context.Background()
	q := db.New(d)

	suffix := uuid.NewString()[:8]
	keep, add, gone := "bfkeep"+suffix, "bfadd"+suffix, "bfgone"+suffix
	t.Cleanup(func() {
		for _, n := range []string{keep, add, gone} {
			_, _ = d.ExecContext(context.Background(), `DELETE FROM hashtags WHERE name = $1`, n)
		}
	})

	u, err := q.CreateUser(ctx, db.CreateUserParams{ZitadelID: "bf-" + suffix, Username: "bf_" + suffix})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.ExecContext(context.Background(), `DELETE FROM users WHERE id = $1`, u.ID) })

	var vid uuid.UUID
	if err := d.QueryRowContext(ctx,
		`INSERT INTO videos (user_id, r2_key, description) VALUES ($1, $2, $3) RETURNING id`,
		u.ID, "bf/"+suffix, "x #"+keep+" #"+add).Scan(&vid); err != nil {
		t.Fatal(err)
	}
	// Pre-existing state: one correct link (keep) and one stale link (gone).
	for _, n := range []string{keep, gone} {
		tag, err := q.UpsertHashtag(ctx, n)
		if err != nil {
			t.Fatal(err)
		}
		if err := q.InsertVideoHashtag(ctx, db.InsertVideoHashtagParams{VideoID: vid, HashtagID: tag.ID}); err != nil {
			t.Fatal(err)
		}
	}
	keepBefore := linkXmins(t, d, vid)[keep]

	// Dry-run must report the difference and write nothing.
	dry, err := run(ctx, d, q, true, 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	if dry.added < 1 || dry.removed < 1 {
		t.Fatalf("dry-run should see >=1 add and >=1 remove, got %+v", dry)
	}
	if got, want := linkNames(t, d, vid), []string{gone, keep}; !slices.Equal(got, want) {
		t.Fatalf("dry-run wrote: links = %v, want %v", got, want)
	}

	first, err := run(ctx, d, q, false, 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	if first.added < 1 || first.removed < 1 || first.changed < 1 {
		t.Fatalf("first run should add and remove, got %+v", first)
	}
	if got, want := linkNames(t, d, vid), []string{add, keep}; !slices.Equal(got, want) {
		t.Fatalf("after first run links = %v, want %v", got, want)
	}
	if after := linkXmins(t, d, vid)[keep]; after != keepBefore {
		t.Fatalf("unchanged link was rewritten: xmin %s -> %s", keepBefore, after)
	}

	xminsBefore := linkXmins(t, d, vid)
	second, err := run(ctx, d, q, false, 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	if second.added != 0 || second.removed != 0 || second.changed != 0 {
		t.Fatalf("second run must change nothing, got %+v", second)
	}
	xminsAfter := linkXmins(t, d, vid)
	for n, x := range xminsBefore {
		if xminsAfter[n] != x {
			t.Fatalf("second run rewrote link %q: xmin %s -> %s", n, x, xminsAfter[n])
		}
	}
}
