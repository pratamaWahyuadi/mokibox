//go:build integration

package handlers

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// TestFavoritesAgainstDatabase covers what the stubs cannot:
// idempotency, ordering, per-user isolation, and which saved
// videos stay visible.
func TestFavoritesAgainstDatabase(t *testing.T) {
	d, q := newHashtagTestDB(t)
	ctx := context.Background()

	newUser := func(name string) uuid.UUID {
		s := uuid.NewString()[:13]
		u, err := q.CreateUser(ctx, db.CreateUserParams{ZitadelID: "fav-" + s, Username: name + "_" + s})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = d.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, u.ID) })
		return u.ID
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := d.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	newVideo := func(owner uuid.UUID) uuid.UUID {
		id := uuid.New()
		exec(`INSERT INTO videos (id, user_id, r2_key, status, hls_prefix) VALUES ($1, $2, $3, 'READY', 'hls/x/')`, id, owner, "fav/"+id.String())
		return id
	}
	list := func(viewer uuid.UUID, p db.ListFavoriteVideosParams) []uuid.UUID {
		t.Helper()
		p.ViewerID = viewer
		if p.PageLimit == 0 {
			p.PageLimit = 50
		}
		rows, err := q.ListFavoriteVideos(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]uuid.UUID, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		return ids
	}
	want := func(label string, got []uuid.UUID, ids ...uuid.UUID) {
		t.Helper()
		if len(got) != len(ids) {
			t.Fatalf("%s: got %v, want %v", label, got, ids)
		}
		for i := range ids {
			if got[i] != ids[i] {
				t.Fatalf("%s: got %v, want %v", label, got, ids)
			}
		}
	}

	owner, viewer, other := newUser("owner"), newUser("viewer"), newUser("other")
	a, b := newVideo(owner), newVideo(owner)

	viewerRow, err := q.GetUserByID(ctx, viewer)
	if err != nil {
		t.Fatal(err)
	}
	h := &FavoriteHandler{Queries: q, R2: newShareR2(nil), Cfg: testShareCfg}
	e := newSocialTestEcho(nil, nil, viewerRow, http.MethodPost, "/api/videos/:id/save", h.SaveVideo)
	e.DELETE("/api/videos/:id/save", h.UnsaveVideo)
	call := func(method string, id uuid.UUID, code int) {
		t.Helper()
		if rec := doJSON(e, method, "/api/videos/"+id.String()+"/save", ""); rec.Code != code {
			t.Fatalf("%s %s = %d, want %d; body=%s", method, id, rec.Code, code, rec.Body.String())
		}
	}

	call(http.MethodPost, a, 204)
	call(http.MethodPost, b, 204)
	call(http.MethodPost, a, 204) // idempotent, must not move a to the top
	call(http.MethodPost, uuid.New(), 404)
	want("order", list(viewer, db.ListFavoriteVideosParams{}), b, a)
	want("isolation", list(other, db.ListFavoriteVideosParams{}))

	first, err := q.ListFavoriteVideos(ctx, db.ListFavoriteVideosParams{ViewerID: viewer, PageLimit: 1})
	if err != nil || len(first) != 1 {
		t.Fatalf("page 1 = %v, %v", first, err)
	}
	p2 := db.ListFavoriteVideosParams{PageLimit: 1}
	p2.CursorSaved.Time, p2.CursorSaved.Valid = first[0].SavedAt, true
	p2.CursorID = uuid.NullUUID{UUID: first[0].ID, Valid: true}
	want("page 2", list(viewer, p2), a)

	for _, tc := range []struct {
		who   uuid.UUID
		saved bool
	}{{viewer, true}, {other, false}} {
		row, err := q.GetVideoDetail(ctx, db.GetVideoDetailParams{ID: a, ViewerID: uuid.NullUUID{UUID: tc.who, Valid: true}})
		if err != nil || row.SavedByMe != tc.saved {
			t.Fatalf("saved_by_me = %v (%v), want %v", row.SavedByMe, err, tc.saved)
		}
	}
	anon, err := q.GetVideoDetail(ctx, db.GetVideoDetailParams{ID: a})
	if err != nil || anon.SavedByMe {
		t.Fatalf("anonymous saved_by_me = %v (%v), want false", anon.SavedByMe, err)
	}

	exec(`UPDATE videos SET status = 'DELETED', deleted_at = NOW() WHERE id = $1`, b)
	want("tombstoned hidden", list(viewer, db.ListFavoriteVideosParams{}), a)
	exec(`UPDATE users SET is_private = TRUE WHERE id = $1`, owner)
	want("private owner hidden", list(viewer, db.ListFavoriteVideosParams{}))
	exec(`INSERT INTO follows (follower_id, followee_id) VALUES ($1, $2)`, viewer, owner)
	want("followed private owner", list(viewer, db.ListFavoriteVideosParams{}), a)

	call(http.MethodDelete, a, 204)
	call(http.MethodDelete, a, 204)
	want("unsaved", list(viewer, db.ListFavoriteVideosParams{}))

	call(http.MethodPost, a, 204)
	if err := q.DeleteFavoritesByUser(ctx, viewer); err != nil {
		t.Fatal(err)
	}
	want("account delete", list(viewer, db.ListFavoriteVideosParams{}))
}
