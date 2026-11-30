//go:build integration

package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestLiveStreamQueriesIntegration(t *testing.T) {
	sqlDB, q := newIntegrationDB(t)
	ctx := context.Background()
	host := newTempUser(t, sqlDB, q)
	path := "u" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if len(path) < 8 || len(path) > 64 {
		t.Fatalf("generated test path length = %d", len(path))
	}

	stream, err := q.CreateLiveStream(ctx, CreateLiveStreamParams{
		HostUserID: host.ID,
		Path:       path,
		Title:      "Integration live",
	})
	if err != nil {
		t.Fatalf("CreateLiveStream: %v", err)
	}
	if stream.Status != "created" || stream.EndedAt.Valid {
		t.Fatalf("new stream = %+v", stream)
	}

	byID, err := q.GetLiveStream(ctx, stream.ID)
	if err != nil || byID.Path != path {
		t.Fatalf("GetLiveStream = %+v, err=%v", byID, err)
	}
	byPath, err := q.GetLiveStreamByPath(ctx, path)
	if err != nil || byPath.ID != stream.ID {
		t.Fatalf("GetLiveStreamByPath = %+v, err=%v", byPath, err)
	}
	withHost, err := q.GetLiveStreamWithHost(ctx, stream.ID)
	if err != nil || withHost.Username != host.Username {
		t.Fatalf("GetLiveStreamWithHost = %+v, err=%v", withHost, err)
	}
	assertLiveListed(t, q, stream.ID, true)

	if _, err := q.EndLiveStream(ctx, EndLiveStreamParams{ID: stream.ID, HostUserID: uuid.New()}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("EndLiveStream wrong host error = %v, want sql.ErrNoRows", err)
	}
	ended, err := q.EndLiveStream(ctx, EndLiveStreamParams{ID: stream.ID, HostUserID: host.ID})
	if err != nil {
		t.Fatalf("EndLiveStream: %v", err)
	}
	if ended.Status != "ended" || !ended.EndedAt.Valid {
		t.Fatalf("ended stream = %+v", ended)
	}
	if _, err := q.EndLiveStream(ctx, EndLiveStreamParams{ID: stream.ID, HostUserID: host.ID}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("second EndLiveStream error = %v, want sql.ErrNoRows", err)
	}
	assertLiveListed(t, q, stream.ID, false)
	recent, err := q.ListRecentLiveStreams(ctx, 100)
	if err != nil {
		t.Fatalf("ListRecentLiveStreams: %v", err)
	}
	foundEnded := false
	for _, row := range recent {
		if row.ID == stream.ID && row.Status == "ended" {
			foundEnded = true
		}
	}
	if !foundEnded {
		t.Fatal("ended stream is missing from the replay listing")
	}

	second, err := q.CreateLiveStream(ctx, CreateLiveStreamParams{
		HostUserID: host.ID,
		Path:       path + "_two",
	})
	if err != nil {
		t.Fatalf("CreateLiveStream second: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, "UPDATE users SET is_active = FALSE WHERE id = $1", host.ID); err != nil {
		t.Fatalf("deactivate host: %v", err)
	}
	assertLiveListed(t, q, second.ID, false)
	// MediaMTX publish auth uses GetLiveStreamByPath: an inactive host must
	// look exactly like an unknown path so no publisher can be authorized.
	if _, err := q.GetLiveStreamByPath(ctx, second.Path); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetLiveStreamByPath for inactive host error = %v, want sql.ErrNoRows", err)
	}

	if _, err := sqlDB.ExecContext(ctx, "DELETE FROM users WHERE id = $1", host.ID); err != nil {
		t.Fatalf("delete host: %v", err)
	}
	var count int
	if err := sqlDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM live_streams WHERE host_user_id = $1", host.ID).Scan(&count); err != nil {
		t.Fatalf("count cascaded streams: %v", err)
	}
	if count != 0 {
		t.Fatalf("stream count after host deletion = %d, want 0", count)
	}
}

func assertLiveListed(t *testing.T, q *Queries, id uuid.UUID, want bool) {
	t.Helper()
	rows, err := q.ListActiveLiveStreams(context.Background(), 100)
	if err != nil {
		t.Fatalf("ListActiveLiveStreams: %v", err)
	}
	got := false
	for _, row := range rows {
		if row.ID == id {
			got = true
			break
		}
	}
	if got != want {
		t.Fatalf("stream %s listed = %v, want %v", id, got, want)
	}
}
