package db_test

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// TestListForYouFeedPagination is an integration test that
// runs only when FYP_INTEGRATION_DSN is set (the CI
// "apply migrations" job). It proves the two pagination
// guarantees of the For-You cursor:
//
//  1. page 1 and page 2 never share a video;
//  2. engagement written BETWEEN the two requests (a like or
//     a view event with created_at > as_of) does not reorder
//     page 2, because the cursor freezes as_of.
func TestListForYouFeedPagination(t *testing.T) {
	dsn := os.Getenv("FYP_INTEGRATION_DSN")
	if dsn == "" {
		t.Skip("FYP_INTEGRATION_DSN not set")
	}
	ctx := context.Background()
	sqlDB, err := shared.NewSQLDB(ctx, dsn, 4, 1)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	viewer, asOf := seedForyouFixture(t, ctx, sqlDB)
	q := db.New(sqlDB)
	params := db.ListForYouFeedVideosParams{
		AsOf:       asOf,
		SeedKey:    "ci-pagination",
		Seed:       42,
		PageOffset: 0,
		PageLimit:  10,
		ViewerID:   uuid.NullUUID{UUID: viewer, Valid: true},
	}

	page1, err := q.ListForYouFeedVideos(ctx, params)
	if err != nil {
		t.Fatalf("page1: %v", err)
	}
	if len(page1) != 10 {
		t.Fatalf("page1 rows = %d, want 10", len(page1))
	}
	params.PageOffset = 10
	page2a, err := q.ListForYouFeedVideos(ctx, params)
	if err != nil {
		t.Fatalf("page2a: %v", err)
	}
	if len(page2a) != 10 {
		t.Fatalf("page2a rows = %d, want 10", len(page2a))
	}
	assertDisjoint(t, page1, page2a)

	// Engagement after as_of must be invisible to this cursor.
	after := asOf.Add(time.Minute)
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT INTO likes (user_id, video_id, created_at) VALUES ($1, $2, $3)`,
		viewer, page1[0].ID, after); err != nil {
		t.Fatalf("insert like: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT INTO video_view_events (user_id, video_id, watch_time_ms, completed, created_at)
		 VALUES ($1, $2, 10000, TRUE, $3)`,
		viewer, page2a[0].ID, after); err != nil {
		t.Fatalf("insert view event: %v", err)
	}

	page2b, err := q.ListForYouFeedVideos(ctx, params)
	if err != nil {
		t.Fatalf("page2b: %v", err)
	}
	if got, want := idsOf(page2b), idsOf(page2a); !equalIDs(got, want) {
		t.Fatalf("page2 reordered by between-page engagement:\n got %v\nwant %v", got, want)
	}
}

func seedForyouFixture(t *testing.T, ctx context.Context, sqlDB *sql.DB) (viewer uuid.UUID, asOf time.Time) {
	t.Helper()
	asOf = time.Now().UTC().Add(-time.Minute)
	viewer = uuid.New()
	owner := uuid.New()

	mustExec := func(query string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed exec: %v\n%s", err, query)
		}
	}

	mustExec(`INSERT INTO users (id, zitadel_id, username, display_name, is_active, is_private)
	          VALUES ($1, $2, $3, $4, TRUE, FALSE)`,
		owner, "ci-owner-"+owner.String(), "ci_owner_"+owner.String()[:8], "CI Owner")
	mustExec(`INSERT INTO users (id, zitadel_id, username, display_name, is_active, is_private)
	          VALUES ($1, $2, $3, $4, TRUE, FALSE)`,
		viewer, "ci-viewer-"+viewer.String(), "ci_viewer_"+viewer.String()[:8], "CI Viewer")

	tagIDs := make([]uuid.UUID, 10)
	for i := range tagIDs {
		tagIDs[i] = uuid.New()
		mustExec(`INSERT INTO hashtags (id, name) VALUES ($1, $2)`,
			tagIDs[i], "ci_tag_"+tagIDs[i].String()[:8])
	}

	for i := 0; i < 30; i++ {
		videoID := uuid.New()
		mustExec(`INSERT INTO videos (id, user_id, title, r2_key, status, created_at)
		          VALUES ($1, $2, $3, $4, 'READY', $5)`,
			videoID, owner, "CI video", "raw/"+videoID.String()+".mp4",
			asOf.Add(-time.Duration(i)*time.Hour))
		for k := 0; k < 3; k++ {
			mustExec(`INSERT INTO video_hashtags (video_id, hashtag_id) VALUES ($1, $2)`,
				videoID, tagIDs[(i+k)%len(tagIDs)])
		}
	}
	return viewer, asOf
}

func idsOf(rows []db.ListForYouFeedVideosRow) []uuid.UUID {
	out := make([]uuid.UUID, len(rows))
	for i := range rows {
		out[i] = rows[i].ID
	}
	return out
}

func equalIDs(a, b []uuid.UUID) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func assertDisjoint(t *testing.T, a, b []db.ListForYouFeedVideosRow) {
	t.Helper()
	seen := make(map[uuid.UUID]struct{}, len(a))
	for _, row := range a {
		seen[row.ID] = struct{}{}
	}
	for _, row := range b {
		if _, ok := seen[row.ID]; ok {
			t.Fatalf("video %s appears on both pages", row.ID)
		}
	}
}

// #141: a very large author signal must not underflow exp().
// #142: repeated identical views must not pile up rows.
func TestForYouSignalLimits(t *testing.T) {
	dsn := os.Getenv("FYP_INTEGRATION_DSN")
	if dsn == "" {
		t.Skip("FYP_INTEGRATION_DSN not set")
	}
	ctx := context.Background()
	sqlDB, err := shared.NewSQLDB(ctx, dsn, 4, 1)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	viewer, asOf := seedForyouFixture(t, ctx, sqlDB)
	q := db.New(sqlDB)
	var videoID, owner uuid.UUID
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT id, user_id FROM videos WHERE title = 'CI video' ORDER BY created_at DESC LIMIT 1`,
	).Scan(&videoID, &owner); err != nil {
		t.Fatalf("pick video: %v", err)
	}

	count := func() (n int) {
		t.Helper()
		if err := sqlDB.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM video_view_events WHERE user_id = $1 AND video_id = $2`,
			viewer, videoID).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}
	record := func(completed bool) {
		t.Helper()
		if err := q.InsertVideoViewEvent(ctx, db.InsertVideoViewEventParams{
			UserID: viewer, VideoID: videoID, WatchTimeMs: 1000, Completed: completed,
		}); err != nil {
			t.Fatalf("insert event: %v", err)
		}
	}
	for i := 0; i < 40; i++ {
		record(false)
	}
	if n := count(); n != 1 {
		t.Fatalf("rows after 40 partial views = %d, want 1", n)
	}
	for i := 0; i < 5; i++ {
		record(true)
		record(false)
	}
	if n := count(); n != 2 {
		t.Fatalf("rows after completing = %d, want 2", n)
	}

	// 1300 liked + completed videos of one author: signal 3900.
	for _, query := range []string{
		`INSERT INTO videos (user_id, title, r2_key, status, created_at)
		 SELECT $1, 'CI bulk', 'raw/bulk-' || gen_random_uuid(), 'READY', $3::timestamptz - interval '1 day'
		 FROM generate_series(1, 1300) WHERE $2::uuid IS NOT NULL`,
		`INSERT INTO likes (user_id, video_id, created_at)
		 SELECT $2, id, $3::timestamptz - interval '1 hour' FROM videos WHERE user_id = $1 AND title = 'CI bulk'`,
		`INSERT INTO video_view_events (user_id, video_id, completed, created_at)
		 SELECT $2, id, TRUE, $3::timestamptz - interval '1 hour' FROM videos WHERE user_id = $1 AND title = 'CI bulk'`,
	} {
		if _, err := sqlDB.ExecContext(ctx, query, owner, viewer, asOf); err != nil {
			t.Fatalf("bulk seed: %v", err)
		}
	}
	if _, err := q.ListForYouFeedVideos(ctx, db.ListForYouFeedVideosParams{
		AsOf: asOf, SeedKey: "ci", Seed: 1, PageLimit: 10,
		ViewerID: uuid.NullUUID{UUID: viewer, Valid: true},
	}); err != nil {
		t.Fatalf("feed with huge author signal: %v", err)
	}
}
