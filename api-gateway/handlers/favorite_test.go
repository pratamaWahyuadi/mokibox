package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

type stubFavoriteStore struct {
	stubSocialStore
	inserted []db.InsertFavoriteParams
	deleted  []db.DeleteFavoriteParams
	rows     []db.ListFavoriteVideosRow
	listArg  db.ListFavoriteVideosParams
}

func (s *stubFavoriteStore) InsertFavorite(_ context.Context, arg db.InsertFavoriteParams) error {
	s.inserted = append(s.inserted, arg)
	return nil
}

func (s *stubFavoriteStore) DeleteFavorite(_ context.Context, arg db.DeleteFavoriteParams) error {
	s.deleted = append(s.deleted, arg)
	return nil
}

func (s *stubFavoriteStore) ListFavoriteVideos(_ context.Context, arg db.ListFavoriteVideosParams) ([]db.ListFavoriteVideosRow, error) {
	s.listArg = arg
	return s.rows, nil
}

func favoriteStoreFor(video db.Video, owner db.User, following bool) *stubFavoriteStore {
	return &stubFavoriteStore{stubSocialStore: stubSocialStore{
		getVideoByID: func(context.Context, uuid.UUID) (db.Video, error) { return video, nil },
		getUserByID:  func(context.Context, uuid.UUID) (db.User, error) { return owner, nil },
		isFollowing:  func(context.Context, db.IsFollowingParams) (bool, error) { return following, nil },
	}}
}

func favoriteEcho(store *stubFavoriteStore) *echo.Echo {
	h := &FavoriteHandler{Queries: store, R2: newShareR2(nil), Cfg: testShareCfg}
	e := newSocialTestEcho(store, nil, viewerUser(), http.MethodPost, "/api/videos/:id/save", h.SaveVideo)
	e.DELETE("/api/videos/:id/save", h.UnsaveVideo)
	e.GET("/api/me/saved", h.ListSaved)
	return e
}

func TestSaveVideo_Visibility(t *testing.T) {
	cases := []struct {
		name      string
		video     db.Video
		private   bool
		following bool
		want      int
	}{
		{"public", db.Video{ID: testVideoID, UserID: testOwnerID, Status: "READY"}, false, false, http.StatusNoContent},
		{"private followed", db.Video{ID: testVideoID, UserID: testOwnerID, Status: "READY"}, true, true, http.StatusNoContent},
		{"private not followed", db.Video{ID: testVideoID, UserID: testOwnerID, Status: "READY"}, true, false, http.StatusNotFound},
		{"not ready", db.Video{ID: testVideoID, UserID: testOwnerID, Status: "PROCESSING"}, false, false, http.StatusNotFound},
		{"own processing", db.Video{ID: testVideoID, UserID: testViewerID, Status: "PROCESSING"}, false, false, http.StatusNoContent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := favoriteStoreFor(tc.video, db.User{ID: testOwnerID, IsActive: true, IsPrivate: tc.private}, tc.following)
			rec := doJSON(favoriteEcho(store), http.MethodPost, "/api/videos/"+testVideoID.String()+"/save", "")
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.want, rec.Body.String())
			}
			wantInserts := 0
			if tc.want == http.StatusNoContent {
				wantInserts = 1
			}
			if len(store.inserted) != wantInserts {
				t.Fatalf("inserts = %+v, want %d", store.inserted, wantInserts)
			}
			if wantInserts == 1 && store.inserted[0] != (db.InsertFavoriteParams{UserID: testViewerID, VideoID: testVideoID}) {
				t.Fatalf("insert arg = %+v", store.inserted[0])
			}
		})
	}
}

// A saved video can turn private later; unsaving must still
// work, so no visibility lookup is scripted here.
func TestUnsaveVideo_SkipsVisibility(t *testing.T) {
	store := &stubFavoriteStore{}
	rec := doJSON(favoriteEcho(store), http.MethodDelete, "/api/videos/"+testVideoID.String()+"/save", "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}
	if len(store.deleted) != 1 || store.deleted[0] != (db.DeleteFavoriteParams{UserID: testViewerID, VideoID: testVideoID}) {
		t.Fatalf("deleted = %+v", store.deleted)
	}
}

func TestListSaved_MapsRowsAndPagesBySavedAt(t *testing.T) {
	savedAt := time.Date(2026, 12, 20, 8, 0, 0, 123000, time.UTC)
	store := &stubFavoriteStore{rows: []db.ListFavoriteVideosRow{{
		ID: testVideoID, UserID: testOwnerID, Status: "READY", UserID2: testOwnerID, UserUsername: "owner",
		Title: nullStringFixture("Judul"), LikesCount: 7, LikedByMe: true,
		CreatedAt: savedAt.Add(-48 * time.Hour), SavedAt: savedAt,
	}}}
	rec := doJSON(favoriteEcho(store), http.MethodGet, "/api/me/saved?limit=1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Data       []VideoObject `json:"data"`
		Pagination struct {
			NextCursor *string `json:"next_cursor"`
		} `json:"pagination"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Data) != 1 || !got.Data[0].SavedByMe || !got.Data[0].LikedByMe || got.Data[0].LikesCount != 7 ||
		got.Data[0].User == nil || got.Data[0].User.Username != "owner" {
		t.Fatalf("data = %+v", got.Data)
	}
	if got.Pagination.NextCursor == nil {
		t.Fatal("next_cursor missing on a full page")
	}
	ts, id, err := shared.DecodeCursor(*got.Pagination.NextCursor)
	if err != nil || !ts.Equal(savedAt) || id != testVideoID {
		t.Fatalf("cursor = %v %v %v, want saved_at and video id", ts, id, err)
	}

	store.rows = nil
	rec = doJSON(favoriteEcho(store), http.MethodGet, "/api/me/saved?cursor="+*got.Pagination.NextCursor, "")
	if rec.Code != http.StatusOK || !store.listArg.CursorSaved.Valid || !store.listArg.CursorSaved.Time.Equal(savedAt) {
		t.Fatalf("status = %d, list arg = %+v", rec.Code, store.listArg)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Data == nil {
		t.Fatalf("an empty list must be [], body=%s", rec.Body.String())
	}
}
