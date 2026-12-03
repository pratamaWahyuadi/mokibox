//go:build integration

package handlers

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

func newHashtagTestDB(t *testing.T) (*sql.DB, *db.Queries) {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is required for hashtag concurrency integration tests")
	}
	d, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	d.SetMaxOpenConns(32)
	if err := d.Ping(); err != nil {
		t.Fatal(err)
	}
	return d, db.New(d)
}

// uniqueTag returns a fresh canonical tag name so iterations never
// collide with each other or with leftovers of an aborted run.
func uniqueTag(prefix string) string {
	return prefix + uuid.NewString()[:8]
}

func cleanupTags(t *testing.T, d *sql.DB, names ...string) {
	t.Helper()
	t.Cleanup(func() {
		for _, n := range names {
			_, _ = d.ExecContext(context.Background(), `DELETE FROM hashtags WHERE name = $1`, n)
		}
	})
}

func newHashtagTestVideo(t *testing.T, d *sql.DB, q *db.Queries) uuid.UUID {
	t.Helper()
	suffix := uuid.NewString()[:13]
	u, err := q.CreateUser(context.Background(), db.CreateUserParams{
		ZitadelID: "ht-" + suffix,
		Username:  "ht_" + suffix,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	var vid uuid.UUID
	if err := d.QueryRowContext(context.Background(),
		`INSERT INTO videos (user_id, r2_key) VALUES ($1, $2) RETURNING id`,
		u.ID, "ht/"+suffix).Scan(&vid); err != nil {
		t.Fatalf("insert video: %v", err)
	}
	t.Cleanup(func() {
		_, _ = d.ExecContext(context.Background(), `DELETE FROM users WHERE id = $1`, u.ID)
	})
	return vid
}

// TestUpsertHashtagConcurrentSameNewTag: N transactions upsert the
// same brand-new tag at once and hold their tx open, so every
// caller but the first starts its statement while the inserting tx
// is still uncommitted. Every call must still return the row.
func TestUpsertHashtagConcurrentSameNewTag(t *testing.T) {
	d, q := newHashtagTestDB(t)
	ctx := context.Background()
	const workers = 8
	for iter := 0; iter < 5; iter++ {
		name := uniqueTag("race")
		cleanupTags(t, d, name)

		start := make(chan struct{})
		var wg sync.WaitGroup
		ids := make([]uuid.UUID, workers)
		errs := make([]error, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				tx, err := d.BeginTx(ctx, nil)
				if err != nil {
					errs[i] = err
					return
				}
				defer func() { _ = tx.Rollback() }()
				<-start
				row, err := q.WithTx(tx).UpsertHashtag(ctx, name)
				if err != nil {
					errs[i] = err
					return
				}
				ids[i] = row.ID
				time.Sleep(150 * time.Millisecond) // keep the inserter uncommitted
				errs[i] = tx.Commit()
			}(i)
		}
		close(start)
		wg.Wait()

		for i := 0; i < workers; i++ {
			if errs[i] != nil {
				t.Fatalf("iter %d worker %d: %v", iter, i, errs[i])
			}
			if ids[i] != ids[0] || ids[i] == uuid.Nil {
				t.Fatalf("iter %d worker %d: id %s differs from %s", iter, i, ids[i], ids[0])
			}
		}
		var n int
		if err := d.QueryRowContext(ctx, `SELECT count(*) FROM hashtags WHERE name = $1`, name).Scan(&n); err != nil || n != 1 {
			t.Fatalf("iter %d: want exactly 1 hashtag row, got %d (err %v)", iter, n, err)
		}
	}
}

// barrierStore forces both transactions to finish their FIRST tag
// upsert before either starts the second, which makes an inconsistent
// lock order deadlock deterministically instead of by luck. The
// wait is bounded: with a consistent order the second transaction
// is blocked on the first one's row lock and never reaches the
// barrier, so the timeout lets the first proceed.
type barrierStore struct {
	hashtagLinkStore
	arrived chan struct{}
	peers   <-chan struct{}
	once    sync.Once
}

func (b *barrierStore) UpsertHashtag(ctx context.Context, name string) (db.Hashtag, error) {
	row, err := b.hashtagLinkStore.UpsertHashtag(ctx, name)
	b.once.Do(func() {
		close(b.arrived)
		select {
		case <-b.peers:
		case <-time.After(250 * time.Millisecond):
		}
	})
	return row, err
}

// TestLinkVideoHashtagsOppositeOrderNoDeadlock: two confirms whose
// captions list the same NEW tags in opposite order must not
// deadlock. Fresh tag names each iteration.
func TestLinkVideoHashtagsOppositeOrderNoDeadlock(t *testing.T) {
	d, q := newHashtagTestDB(t)
	ctx := context.Background()
	videoA := newHashtagTestVideo(t, d, q)
	videoB := newHashtagTestVideo(t, d, q)

	const iterations = 50
	for iter := 0; iter < iterations; iter++ {
		x, y := uniqueTag("da"), uniqueTag("db")
		cleanupTags(t, d, x, y)
		descA := sql.NullString{String: fmt.Sprintf("#%s #%s", x, y), Valid: true}
		descB := sql.NullString{String: fmt.Sprintf("#%s #%s", y, x), Valid: true}

		arrA, arrB := make(chan struct{}), make(chan struct{})
		run := func(video uuid.UUID, desc sql.NullString, arrived chan struct{}, peers <-chan struct{}) error {
			tx, err := d.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback() }()
			store := &barrierStore{hashtagLinkStore: q.WithTx(tx), arrived: arrived, peers: peers}
			if err := linkVideoHashtags(ctx, store, video, desc); err != nil {
				return err
			}
			return tx.Commit()
		}
		var wg sync.WaitGroup
		var errA, errB error
		wg.Add(2)
		go func() { defer wg.Done(); errA = run(videoA, descA, arrA, arrB) }()
		go func() { defer wg.Done(); errB = run(videoB, descB, arrB, arrA) }()
		wg.Wait()
		if errA != nil || errB != nil {
			t.Fatalf("iter %d: confirm failed (deadlock?): A=%v B=%v", iter, errA, errB)
		}
		for _, v := range []uuid.UUID{videoA, videoB} {
			var n int
			if err := d.QueryRowContext(ctx, `SELECT count(*) FROM video_hashtags WHERE video_id = $1`, v).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 2*(iter+1) {
				t.Fatalf("iter %d: video %s has %d links, want %d", iter, v, n, 2*(iter+1))
			}
		}
	}
}

// TestLinkVideoHashtagsFailureRollsBackBoth: a failure after the first
// tag was upserted (FK violation: the video id does not exist) must
// leave neither hashtags nor video_hashtags rows behind once the
// transaction is rolled back, as confirm does.
func TestLinkVideoHashtagsFailureRollsBackBoth(t *testing.T) {
	d, q := newHashtagTestDB(t)
	ctx := context.Background()
	x, y := uniqueTag("rb"), uniqueTag("rb")
	cleanupTags(t, d, x, y)

	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	missingVideo := uuid.New()
	err = linkVideoHashtags(ctx, q.WithTx(tx), missingVideo,
		sql.NullString{String: fmt.Sprintf("#%s #%s", x, y), Valid: true})
	if err == nil {
		_ = tx.Rollback()
		t.Fatal("expected FK failure for a missing video, got nil")
	}
	_ = tx.Rollback()

	var tags, links int
	if err := d.QueryRowContext(ctx, `SELECT count(*) FROM hashtags WHERE name IN ($1,$2)`, x, y).Scan(&tags); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRowContext(ctx, `SELECT count(*) FROM video_hashtags WHERE video_id = $1`, missingVideo).Scan(&links); err != nil {
		t.Fatal(err)
	}
	if tags != 0 || links != 0 {
		t.Fatalf("rollback left rows behind: hashtags=%d video_hashtags=%d", tags, links)
	}
}
