// Package handlers - hashtag_test.go covers the hashtag
// read surface (issue #110): feature flag, name validation,
// visibility-aware metadata, cursor pagination,
// autocomplete prefix escaping, and the 24h trending cache.
package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// mockHashtagStore scripts every hashtagStore method. Each
// field is optional; an unscripted method fails the request
// instead of silently returning zero values.
type mockHashtagStore struct {
	getHashtagFn  func(ctx context.Context, name string) (db.Hashtag, error)
	countFn       func(ctx context.Context, arg db.CountVisibleVideosByHashtagParams) (int64, error)
	listVideosFn  func(ctx context.Context, arg db.ListVideosByHashtagParams) ([]db.ListVideosByHashtagRow, error)
	searchFn      func(ctx context.Context, arg db.SearchHashtagsParams) ([]db.SearchHashtagsRow, error)
	trendingFn    func(ctx context.Context, arg db.ListTrendingHashtagsParams) ([]db.ListTrendingHashtagsRow, error)
	searchCalls   int
	trendingCalls int
}

func (m *mockHashtagStore) GetHashtagByName(ctx context.Context, name string) (db.Hashtag, error) {
	if m.getHashtagFn == nil {
		return db.Hashtag{}, errors.New("mockHashtagStore: getHashtag not scripted")
	}
	return m.getHashtagFn(ctx, name)
}

func (m *mockHashtagStore) CountVisibleVideosByHashtag(ctx context.Context, arg db.CountVisibleVideosByHashtagParams) (int64, error) {
	if m.countFn == nil {
		return 0, errors.New("mockHashtagStore: count not scripted")
	}
	return m.countFn(ctx, arg)
}

func (m *mockHashtagStore) ListVideosByHashtag(ctx context.Context, arg db.ListVideosByHashtagParams) ([]db.ListVideosByHashtagRow, error) {
	if m.listVideosFn == nil {
		return nil, errors.New("mockHashtagStore: listVideos not scripted")
	}
	return m.listVideosFn(ctx, arg)
}

func (m *mockHashtagStore) SearchHashtags(ctx context.Context, arg db.SearchHashtagsParams) ([]db.SearchHashtagsRow, error) {
	m.searchCalls++
	if m.searchFn == nil {
		return nil, errors.New("mockHashtagStore: search not scripted")
	}
	return m.searchFn(ctx, arg)
}

func (m *mockHashtagStore) ListTrendingHashtags(ctx context.Context, arg db.ListTrendingHashtagsParams) ([]db.ListTrendingHashtagsRow, error) {
	m.trendingCalls++
	if m.trendingFn == nil {
		return nil, errors.New("mockHashtagStore: trending not scripted")
	}
	return m.trendingFn(ctx, arg)
}

func hashtagTestConfig(enabled bool) *shared.APIConfig {
	cfg := testConfig()
	cfg.HashtagsEnabled = enabled
	return cfg
}

func hashtagContext(method, target string, user *db.User, params map[string]string) (echo.Context, *httptest.ResponseRecorder) {
	c, rec := setupSearchTestContext(method, target, user)
	if len(params) > 0 {
		names := make([]string, 0, len(params))
		values := make([]string, 0, len(params))
		for k, v := range params {
			names = append(names, k)
			values = append(values, v)
		}
		c.SetParamNames(names...)
		c.SetParamValues(values...)
	}
	return c, rec
}

type hashtagEnvelope struct {
	Data       hashtagSummary `json:"data"`
	Pagination struct {
		NextCursor *string `json:"next_cursor"`
	} `json:"pagination"`
}

type hashtagListEnvelope struct {
	Data       []hashtagSummary `json:"data"`
	Pagination struct {
		NextCursor *string `json:"next_cursor"`
	} `json:"pagination"`
}

func decodeHashtagEnvelope(t *testing.T, rec *httptest.ResponseRecorder) hashtagEnvelope {
	t.Helper()
	var resp hashtagEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal single envelope: %v; body=%s", err, rec.Body.String())
	}
	return resp
}

func decodeHashtagListEnvelope(t *testing.T, rec *httptest.ResponseRecorder) hashtagListEnvelope {
	t.Helper()
	var resp hashtagListEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal list envelope: %v; body=%s", err, rec.Body.String())
	}
	return resp
}

func TestHashtagEndpointsDisabled404(t *testing.T) {
	store := &mockHashtagStore{}
	h := newHashtagHandlerForTest(store, &mockR2Store{}, hashtagTestConfig(false))

	cases := []struct {
		name   string
		target string
		params map[string]string
		call   func(echo.Context) error
	}{
		{"get", "/api/hashtags/go", map[string]string{"name": "go"}, h.GetHashtag},
		{"videos", "/api/hashtags/go/videos", map[string]string{"name": "go"}, h.ListHashtagVideos},
		{"search", "/api/hashtags/search?q=go", nil, h.SearchHashtags},
		{"trending", "/api/hashtags/trending", nil, h.TrendingHashtags},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := hashtagContext(http.MethodGet, tc.target, nil, tc.params)
			if err := tc.call(c); err != nil {
				t.Fatalf("handler returned error: %v", err)
			}
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404 when the flag is off", rec.Code)
			}
		})
	}
}

func TestGetHashtag_NormalizesNameAndCountsVisibleVideos(t *testing.T) {
	tagID := uuid.New()
	store := &mockHashtagStore{
		getHashtagFn: func(ctx context.Context, name string) (db.Hashtag, error) {
			if name != "go" {
				t.Errorf("GetHashtagByName name = %q, want normalized %q", name, "go")
			}
			return db.Hashtag{ID: tagID, Name: "go"}, nil
		},
		countFn: func(ctx context.Context, arg db.CountVisibleVideosByHashtagParams) (int64, error) {
			if arg.HashtagID != tagID {
				t.Errorf("count hashtag_id = %s, want %s", arg.HashtagID, tagID)
			}
			if !arg.ViewerID.Valid {
				t.Error("viewer id must be forwarded for visibility")
			}
			return 7, nil
		},
	}
	h := newHashtagHandlerForTest(store, &mockR2Store{}, hashtagTestConfig(true))
	viewer := &db.User{ID: uuid.New(), Username: "viewer"}
	c, rec := hashtagContext(http.MethodGet, "/api/hashtags/Go", viewer, map[string]string{"name": "Go"})

	if err := h.GetHashtag(c); err != nil {
		t.Fatalf("GetHashtag: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	resp := decodeHashtagEnvelope(t, rec)
	if resp.Data.Name != "go" || resp.Data.VideosCount != 7 {
		t.Errorf("data = %+v, want name=go count=7", resp.Data)
	}
	if vary := rec.Header().Get(echo.HeaderVary); !strings.Contains(vary, "Authorization") {
		t.Errorf("Vary = %q, want Authorization", vary)
	}
}

func TestGetHashtag_InvalidName400(t *testing.T) {
	store := &mockHashtagStore{
		getHashtagFn: func(ctx context.Context, name string) (db.Hashtag, error) {
			t.Fatal("store must not be called for an invalid name")
			return db.Hashtag{}, nil
		},
	}
	h := newHashtagHandlerForTest(store, &mockR2Store{}, hashtagTestConfig(true))
	c, rec := hashtagContext(http.MethodGet, "/api/hashtags/go-bar", nil, map[string]string{"name": "go-bar"})

	if err := h.GetHashtag(c); err != nil {
		t.Fatalf("GetHashtag: %v", err)
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestGetHashtag_NotFound404(t *testing.T) {
	store := &mockHashtagStore{
		getHashtagFn: func(ctx context.Context, name string) (db.Hashtag, error) {
			return db.Hashtag{}, sql.ErrNoRows
		},
	}
	h := newHashtagHandlerForTest(store, &mockR2Store{}, hashtagTestConfig(true))
	c, rec := hashtagContext(http.MethodGet, "/api/hashtags/missing", nil, map[string]string{"name": "missing"})

	if err := h.GetHashtag(c); err != nil {
		t.Fatalf("GetHashtag: %v", err)
	}
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func hashtagVideoRow(videoID, ownerID uuid.UUID, tags []string) db.ListVideosByHashtagRow {
	return db.ListVideosByHashtagRow{
		ID:              videoID,
		UserID:          ownerID,
		Title:           sql.NullString{String: "a video", Valid: true},
		Description:     sql.NullString{String: "desc #go", Valid: true},
		R2Key:           "videos/source.mp4",
		ThumbnailKey:    sql.NullString{String: "thumb.jpg", Valid: true},
		DurationSeconds: sql.NullInt32{Int32: 12, Valid: true},
		Status:          "READY",
		CreatedAt:       time.Now().Add(-time.Minute),
		UserID2:         ownerID,
		UserUsername:    "owner",
		Hashtags:        tags,
	}
}

func TestListHashtagVideos_PaginatesAndMapsVideoObject(t *testing.T) {
	tagID := uuid.New()
	viewerID := uuid.New()
	ownerID := viewerID // own video: is_owner must be true
	videoID := uuid.New()
	store := &mockHashtagStore{
		getHashtagFn: func(ctx context.Context, name string) (db.Hashtag, error) {
			return db.Hashtag{ID: tagID, Name: name}, nil
		},
		listVideosFn: func(ctx context.Context, arg db.ListVideosByHashtagParams) ([]db.ListVideosByHashtagRow, error) {
			if arg.HashtagID != tagID || arg.PageLimit != 2 {
				t.Errorf("params = %+v, want hashtag=%s limit=2", arg, tagID)
			}
			if !arg.ViewerID.Valid || arg.ViewerID.UUID != viewerID {
				t.Errorf("viewer = %+v, want %s", arg.ViewerID, viewerID)
			}
			return []db.ListVideosByHashtagRow{
				hashtagVideoRow(videoID, ownerID, []string{"go", "kopi"}),
				hashtagVideoRow(uuid.New(), ownerID, nil),
			}, nil
		},
	}
	h := newHashtagHandlerForTest(store, &mockR2Store{}, hashtagTestConfig(true))
	viewer := &db.User{ID: viewerID, Username: "viewer"}
	c, rec := hashtagContext(http.MethodGet, "/api/hashtags/go/videos?limit=2", viewer, map[string]string{"name": "go"})

	if err := h.ListHashtagVideos(c); err != nil {
		t.Fatalf("ListHashtagVideos: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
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
	if len(resp.Data) != 2 {
		t.Fatalf("data length = %d, want 2", len(resp.Data))
	}
	if got := resp.Data[0]; got.ID != videoID || !got.IsOwner {
		t.Errorf("first item = %+v, want own video", got)
	}
	if got := resp.Data[0].Hashtags; len(got) != 2 || got[0] != "go" || got[1] != "kopi" {
		t.Errorf("hashtags = %v, want [go kopi]", got)
	}
	// A null SQL array must still serialize as [] on the wire.
	if resp.Data[1].Hashtags == nil || len(resp.Data[1].Hashtags) != 0 {
		t.Errorf("null hashtags must become an empty array, got %#v", resp.Data[1].Hashtags)
	}
	if resp.Pagination.NextCursor == nil {
		t.Error("a full page must emit next_cursor")
	}
}

func TestListHashtagVideos_InvalidCursor400(t *testing.T) {
	store := &mockHashtagStore{
		getHashtagFn: func(ctx context.Context, name string) (db.Hashtag, error) {
			t.Fatal("store must not be called with a bad cursor")
			return db.Hashtag{}, nil
		},
	}
	h := newHashtagHandlerForTest(store, &mockR2Store{}, hashtagTestConfig(true))
	c, rec := hashtagContext(http.MethodGet, "/api/hashtags/go/videos?cursor=not-a-cursor", nil, map[string]string{"name": "go"})

	if err := h.ListHashtagVideos(c); err != nil {
		t.Fatalf("ListHashtagVideos: %v", err)
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestSearchHashtags_EscapesLikeWildcards(t *testing.T) {
	viewerID := uuid.New()
	var got db.SearchHashtagsParams
	store := &mockHashtagStore{
		searchFn: func(ctx context.Context, arg db.SearchHashtagsParams) ([]db.SearchHashtagsRow, error) {
			got = arg
			return []db.SearchHashtagsRow{{Name: "go_lang", VideosCount: 3}}, nil
		},
	}
	h := newHashtagHandlerForTest(store, &mockR2Store{}, hashtagTestConfig(true))
	viewer := &db.User{ID: viewerID, Username: "viewer"}
	c, rec := hashtagContext(http.MethodGet, "/api/hashtags/search?q=Go_", viewer, nil)

	if err := h.SearchHashtags(c); err != nil {
		t.Fatalf("SearchHashtags: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if got.Prefix != `go\_` {
		t.Errorf("prefix = %q, want escaped %q", got.Prefix, `go\_`)
	}
	if !got.ViewerID.Valid || got.ViewerID.UUID != viewerID {
		t.Errorf("viewer = %+v, want %s", got.ViewerID, viewerID)
	}
	resp := decodeHashtagListEnvelope(t, rec)
	if len(resp.Data) != 1 || resp.Data[0].Name != "go_lang" || resp.Data[0].VideosCount != 3 {
		t.Errorf("data = %+v", resp.Data)
	}
}

func TestSearchHashtags_InvalidPrefixReturnsEmptyWithoutQuery(t *testing.T) {
	store := &mockHashtagStore{
		searchFn: func(ctx context.Context, arg db.SearchHashtagsParams) ([]db.SearchHashtagsRow, error) {
			t.Fatal("invalid prefix must not hit the database")
			return nil, nil
		},
	}
	h := newHashtagHandlerForTest(store, &mockR2Store{}, hashtagTestConfig(true))
	c, rec := hashtagContext(http.MethodGet, "/api/hashtags/search?q=go%25", nil, nil)

	if err := h.SearchHashtags(c); err != nil {
		t.Fatalf("SearchHashtags: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	resp := decodeHashtagListEnvelope(t, rec)
	if len(resp.Data) != 0 {
		t.Errorf("data = %+v, want empty", resp.Data)
	}
	if store.searchCalls != 0 {
		t.Errorf("search calls = %d, want 0", store.searchCalls)
	}
}

func TestTrendingHashtags_CachesPerViewerScope(t *testing.T) {
	store := &mockHashtagStore{
		trendingFn: func(ctx context.Context, arg db.ListTrendingHashtagsParams) ([]db.ListTrendingHashtagsRow, error) {
			return []db.ListTrendingHashtagsRow{{Name: "go", VideosCount: 9}}, nil
		},
	}
	h := newHashtagHandlerForTest(store, &mockR2Store{}, hashtagTestConfig(true))

	for i := 0; i < 2; i++ {
		c, rec := hashtagContext(http.MethodGet, "/api/hashtags/trending?limit=5", nil, nil)
		if err := h.TrendingHashtags(c); err != nil {
			t.Fatalf("TrendingHashtags #%d: %v", i, err)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		resp := decodeHashtagListEnvelope(t, rec)
		if len(resp.Data) != 1 || resp.Data[0].Name != "go" || resp.Data[0].VideosCount != 9 {
			t.Errorf("data = %+v", resp.Data)
		}
	}
	if store.trendingCalls != 1 {
		t.Errorf("trending queries = %d, want 1 (second read must hit the cache)", store.trendingCalls)
	}
}

func TestHashtagCache_ExpiresEntries(t *testing.T) {
	now := time.Now()
	cache := newHashtagCache()
	cache.now = func() time.Time { return now }
	cache.set("k", "v", time.Minute)

	if v, ok := cache.get("k"); !ok || v != "v" {
		t.Fatalf("fresh entry = %v, %v; want v, true", v, ok)
	}
	now = now.Add(time.Minute)
	if _, ok := cache.get("k"); ok {
		t.Fatal("expired entry must be evicted")
	}
}

func TestHashtagCache_CapsEntryCount(t *testing.T) {
	cache := newHashtagCache()
	for i := 0; i < hashtagCacheMaxEntries+50; i++ {
		cache.set(string(rune('a'+i%26))+string(rune(i)), i, time.Minute)
	}
	cache.mu.Lock()
	n := len(cache.entries)
	cache.mu.Unlock()
	if n > hashtagCacheMaxEntries {
		t.Fatalf("cache entries = %d, want <= %d", n, hashtagCacheMaxEntries)
	}
}
