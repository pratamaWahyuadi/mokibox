package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

type mockForYouStore struct {
	listFn func(ctx context.Context, arg db.ListForYouFeedVideosParams) ([]db.ListForYouFeedVideosRow, error)
}

func (m *mockForYouStore) ListForYouFeedVideos(ctx context.Context, arg db.ListForYouFeedVideosParams) ([]db.ListForYouFeedVideosRow, error) {
	if m.listFn != nil {
		return m.listFn(ctx, arg)
	}
	return nil, nil
}

func forYouRow(videoID, ownerID uuid.UUID) db.ListForYouFeedVideosRow {
	return db.ListForYouFeedVideosRow{
		ID:            videoID,
		UserID:        ownerID,
		Status:        "READY",
		CreatedAt:     time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
		UserID2:       ownerID,
		UserUsername:  "owner",
		AllowDownload: true,
		DownloadKey:   nullStringFixture("downloads/" + videoID.String() + "/video.mp4"),
		Score:         0.87,
	}
}

func TestForYouFeed_Anonymous(t *testing.T) {
	videoID := uuid.New()
	ownerID := uuid.New()
	var captured db.ListForYouFeedVideosParams
	store := &mockForYouStore{listFn: func(_ context.Context, arg db.ListForYouFeedVideosParams) ([]db.ListForYouFeedVideosRow, error) {
		captured = arg
		return []db.ListForYouFeedVideosRow{forYouRow(videoID, ownerID)}, nil
	}}
	h := newForYouHandlerForTest(store, &mockR2Store{}, testConfig())

	c, rec := setupFeedTestContext(http.MethodGet, "/api/feed/for-you", nil)
	if err := h.ForYouFeed(c); err != nil {
		t.Fatalf("unexpected handler error: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if captured.ViewerID.Valid {
		t.Errorf("anonymous viewer_id must be NULL, got %+v", captured.ViewerID)
	}
	if captured.SeedKey != "anon" {
		t.Errorf("anonymous seed_key = %q, want anon", captured.SeedKey)
	}
	if captured.AsOf.IsZero() || captured.Seed == 0 {
		t.Errorf("first page must mint as_of and seed, got %+v", captured)
	}
	if captured.PageLimit != forYouDefaultLimit || captured.PageOffset != 0 {
		t.Errorf("default page = limit %d offset %d", captured.PageLimit, captured.PageOffset)
	}
	if vary := strings.Join(rec.Header().Values("Vary"), ","); !strings.Contains(vary, "Authorization") {
		t.Errorf("Vary = %q, want Authorization", vary)
	}

	var resp struct {
		Data       []VideoObject `json:"data"`
		Pagination struct {
			NextCursor *string `json:"next_cursor"`
		} `json:"pagination"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Data) != 1 || resp.Data[0].ID != videoID {
		t.Fatalf("data = %+v", resp.Data)
	}
	if resp.Pagination.NextCursor != nil {
		t.Error("short page must not emit next_cursor")
	}
}

func TestForYouFeed_ViewerAndLimitCap(t *testing.T) {
	viewerID := uuid.New()
	viewer := &db.User{ID: viewerID, Username: "viewer"}
	var captured db.ListForYouFeedVideosParams
	store := &mockForYouStore{listFn: func(_ context.Context, arg db.ListForYouFeedVideosParams) ([]db.ListForYouFeedVideosRow, error) {
		captured = arg
		return nil, nil
	}}
	h := newForYouHandlerForTest(store, &mockR2Store{}, testConfig())

	c, rec := setupFeedTestContext(http.MethodGet, "/api/feed/for-you?limit=999", viewer)
	if err := h.ForYouFeed(c); err != nil {
		t.Fatalf("unexpected handler error: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !captured.ViewerID.Valid || captured.ViewerID.UUID != viewerID {
		t.Errorf("viewer_id = %+v", captured.ViewerID)
	}
	if captured.SeedKey != "user:"+viewerID.String() {
		t.Errorf("seed_key = %q", captured.SeedKey)
	}
	if captured.PageLimit != forYouMaxLimit {
		t.Errorf("limit cap = %d, want %d", captured.PageLimit, forYouMaxLimit)
	}
}

func TestForYouFeed_CursorFreezesSeedClockAndOffset(t *testing.T) {
	viewerID := uuid.New()
	viewer := &db.User{ID: viewerID, Username: "viewer"}
	videoID := uuid.New()
	ownerID := uuid.New()

	var calls []db.ListForYouFeedVideosParams
	store := &mockForYouStore{listFn: func(_ context.Context, arg db.ListForYouFeedVideosParams) ([]db.ListForYouFeedVideosRow, error) {
		calls = append(calls, arg)
		if arg.PageOffset == 0 {
			return []db.ListForYouFeedVideosRow{
				forYouRow(videoID, ownerID),
				forYouRow(uuid.New(), ownerID),
			}, nil
		}
		return nil, nil
	}}
	h := newForYouHandlerForTest(store, &mockR2Store{}, testConfig())

	c1, rec1 := setupFeedTestContext(http.MethodGet, "/api/feed/for-you?limit=2", viewer)
	if err := h.ForYouFeed(c1); err != nil {
		t.Fatalf("page 1: %v", err)
	}
	var page1 struct {
		Pagination struct {
			NextCursor *string `json:"next_cursor"`
		} `json:"pagination"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &page1); err != nil {
		t.Fatalf("unmarshal page 1: %v", err)
	}
	if page1.Pagination.NextCursor == nil || *page1.Pagination.NextCursor == "" {
		t.Fatal("full page must emit next_cursor")
	}

	c2, rec2 := setupFeedTestContext(http.MethodGet, "/api/feed/for-you?limit=2&cursor="+*page1.Pagination.NextCursor, viewer)
	if err := h.ForYouFeed(c2); err != nil {
		t.Fatalf("page 2: %v", err)
	}
	if rec2.Code != http.StatusOK {
		t.Fatalf("page 2 status = %d", rec2.Code)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 store calls, got %d", len(calls))
	}
	if calls[1].PageOffset != 2 {
		t.Errorf("page 2 offset = %d, want 2", calls[1].PageOffset)
	}
	if calls[1].Seed != calls[0].Seed {
		t.Errorf("seed changed across pages: %d -> %d", calls[0].Seed, calls[1].Seed)
	}
	if !calls[1].AsOf.Equal(calls[0].AsOf) {
		t.Errorf("as_of changed across pages: %s -> %s", calls[0].AsOf, calls[1].AsOf)
	}
}

func TestForYouFeed_InvalidCursorAndLimit(t *testing.T) {
	h := newForYouHandlerForTest(&mockForYouStore{}, &mockR2Store{}, testConfig())
	cases := []string{
		"/api/feed/for-you?cursor=not-a-cursor",
		"/api/feed/for-you?limit=0",
		"/api/feed/for-you?limit=abc",
		"/api/feed/for-you?limit=10abc",
		"/api/feed/for-you?limit=10.5",
		"/api/feed/for-you?cursor=" + shared.EncodeForYouCursor(shared.ForYouCursor{
			Offset: forYouMaxOffset + 1,
			Seed:   1,
			AsOf:   time.Now().UTC(),
		}),
		"/api/feed/for-you?cursor=" + shared.EncodeForYouCursor(shared.ForYouCursor{
			Offset: 10,
			Seed:   1,
			AsOf:   time.Time{},
		}),
	}
	for _, target := range cases {
		c, rec := setupFeedTestContext(http.MethodGet, target, nil)
		if err := h.ForYouFeed(c); err != nil {
			t.Fatalf("%s: unexpected handler error: %v", target, err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400; body=%s", target, rec.Code, rec.Body.String())
		}
	}
}

func TestForYouFeed_StoreErrorIs500(t *testing.T) {
	store := &mockForYouStore{listFn: func(context.Context, db.ListForYouFeedVideosParams) ([]db.ListForYouFeedVideosRow, error) {
		return nil, errors.New("boom")
	}}
	h := newForYouHandlerForTest(store, &mockR2Store{}, testConfig())
	c, rec := setupFeedTestContext(http.MethodGet, "/api/feed/for-you", nil)
	if err := h.ForYouFeed(c); err != nil {
		t.Fatalf("unexpected handler error: %v", err)
	}
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}
