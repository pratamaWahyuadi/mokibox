package handlers

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

const testDownloadKey = "downloads/33333333-3333-3333-3333-333333333333/video.mp4"

func downloadTestCfg() *shared.APIConfig {
	return &shared.APIConfig{DownloadURLTTL: 7 * time.Minute}
}

func downloadableVideo(ownerID uuid.UUID, allow bool, key string) db.Video {
	v := db.Video{
		ID:            testVideoID,
		UserID:        ownerID,
		Title:         sql.NullString{String: "Kucing lucu", Valid: true},
		Status:        "READY",
		AllowDownload: allow,
	}
	if key != "" {
		v.DownloadKey = sql.NullString{String: key, Valid: true}
	}
	return v
}

func newDownloadTestHandler(video db.Video, ownerActive bool, r2 *stubR2) *VideoHandler {
	store := &stubVideoStore{
		getVideoByID: func(context.Context, uuid.UUID) (db.Video, error) {
			return video, nil
		},
		getUserByID: func(context.Context, uuid.UUID) (db.User, error) {
			return db.User{ID: video.UserID, IsActive: ownerActive, Username: "owner"}, nil
		},
	}
	if r2 == nil {
		r2 = &stubR2{}
	}
	return newVideoHandlerForTest(store, &stubVideoTxRunner{tx: &stubVideoTx{}}, r2, &stubEnqueuer{}, downloadTestCfg())
}

func TestDownloadVideo_HappyPath(t *testing.T) {
	var gotKey, gotFilename, gotContentType string
	var gotTTL time.Duration
	r2 := &stubR2{
		headObject: func(_ context.Context, key string) (int64, error) {
			if key != testDownloadKey {
				t.Fatalf("HeadObject key = %q, want %q", key, testDownloadKey)
			}
			return 12_345, nil
		},
		presignGetAttachment: func(_ context.Context, key, filename, contentType string, ttl time.Duration) (string, error) {
			gotKey, gotFilename, gotContentType, gotTTL = key, filename, contentType, ttl
			return "https://r2.example/download", nil
		},
	}
	// Non-owner on a READY, download-enabled video.
	video := downloadableVideo(uuid.New(), true, testDownloadKey)
	vh := newDownloadTestHandler(video, true, r2)
	e := newVideoEcho(vh, http.MethodGet, "/api/videos/:id/download", vh.DownloadVideo)

	rec := doJSON(e, http.MethodGet, "/api/videos/"+testVideoID.String()+"/download", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var got videoDownloadResponse
	decodeData(t, rec, &got)
	if got.DownloadURL != "https://r2.example/download" || got.SizeBytes != 12_345 {
		t.Fatalf("response = %+v", got)
	}
	if got.ExpiresInSeconds != int((7 * time.Minute).Seconds()) {
		t.Errorf("expires_in_seconds = %d", got.ExpiresInSeconds)
	}
	if gotKey != testDownloadKey || gotContentType != "video/mp4" {
		t.Errorf("presign args key=%q content-type=%q", gotKey, gotContentType)
	}
	if gotTTL != 7*time.Minute {
		t.Errorf("presign ttl = %s, want 7m", gotTTL)
	}
	wantFilename := "Kucing-lucu-" + testVideoID.String()[:8] + ".mp4"
	if gotFilename != wantFilename || got.Filename != wantFilename {
		t.Errorf("filename = %q / %q, want %q", gotFilename, got.Filename, wantFilename)
	}
}

func TestDownloadVideo_DisabledIs403(t *testing.T) {
	vh := newDownloadTestHandler(downloadableVideo(uuid.New(), false, testDownloadKey), true, nil)
	e := newVideoEcho(vh, http.MethodGet, "/api/videos/:id/download", vh.DownloadVideo)

	rec := doJSON(e, http.MethodGet, "/api/videos/"+testVideoID.String()+"/download", "")
	assertErrCode(t, rec, http.StatusForbidden, shared.CodeDownloadDisabled)
}

func TestDownloadVideo_NotFoundIs404(t *testing.T) {
	store := &stubVideoStore{
		getVideoByID: func(context.Context, uuid.UUID) (db.Video, error) {
			return db.Video{}, sql.ErrNoRows
		},
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{tx: &stubVideoTx{}}, &stubR2{}, &stubEnqueuer{}, downloadTestCfg())
	e := newVideoEcho(vh, http.MethodGet, "/api/videos/:id/download", vh.DownloadVideo)

	rec := doJSON(e, http.MethodGet, "/api/videos/"+testVideoID.String()+"/download", "")
	assertErrCode(t, rec, http.StatusNotFound, shared.CodeNotFound)
}

func TestDownloadVideo_NotReadyIs409(t *testing.T) {
	// Owner bypasses the visibility READY gate, so the handler
	// itself must return 409 while the MP4 does not exist.
	video := downloadableVideo(testViewerID, true, "")
	video.Status = "PROCESSING"
	vh := newDownloadTestHandler(video, true, nil)
	e := newVideoEcho(vh, http.MethodGet, "/api/videos/:id/download", vh.DownloadVideo)

	rec := doJSON(e, http.MethodGet, "/api/videos/"+testVideoID.String()+"/download", "")
	assertErrCode(t, rec, http.StatusConflict, shared.CodeDownloadNotReady)
}

func TestDownloadVideo_MissingObjectIs409(t *testing.T) {
	video := downloadableVideo(testViewerID, true, testDownloadKey)
	r2 := &stubR2{
		headObject: func(context.Context, string) (int64, error) {
			return 0, shared.Wrap(shared.ErrNotFound, "gone")
		},
	}
	vh := newDownloadTestHandler(video, true, r2)
	e := newVideoEcho(vh, http.MethodGet, "/api/videos/:id/download", vh.DownloadVideo)

	rec := doJSON(e, http.MethodGet, "/api/videos/"+testVideoID.String()+"/download", "")
	assertErrCode(t, rec, http.StatusConflict, shared.CodeDownloadNotReady)
}

func TestDownloadVideo_InvalidKeyIs500(t *testing.T) {
	video := downloadableVideo(testViewerID, true, "uploads/evil/source.mp4")
	vh := newDownloadTestHandler(video, true, nil)
	e := newVideoEcho(vh, http.MethodGet, "/api/videos/:id/download", vh.DownloadVideo)

	rec := doJSON(e, http.MethodGet, "/api/videos/"+testVideoID.String()+"/download", "")
	assertErrCode(t, rec, http.StatusInternalServerError, shared.CodeInternalError)
}

func TestUpdateDownloadPermission_OwnerOK(t *testing.T) {
	store := &stubVideoStore{
		updateDownloadPermission: func(_ context.Context, arg db.UpdateVideoDownloadPermissionParams) (db.Video, error) {
			if arg.ID != testVideoID || arg.UserID != testViewerID || arg.AllowDownload {
				t.Fatalf("params = %+v", arg)
			}
			return db.Video{ID: arg.ID, AllowDownload: arg.AllowDownload}, nil
		},
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{tx: &stubVideoTx{}}, &stubR2{}, &stubEnqueuer{}, downloadTestCfg())
	e := newVideoEcho(vh, http.MethodPatch, "/api/videos/:id/download-permission", vh.UpdateDownloadPermission)

	rec := doJSON(e, http.MethodPatch, "/api/videos/"+testVideoID.String()+"/download-permission", `{"allow_download":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var got updateDownloadPermissionResponse
	decodeData(t, rec, &got)
	if got.AllowDownload || got.VideoID != testVideoID {
		t.Fatalf("response = %+v", got)
	}
}

func TestUpdateDownloadPermission_NonOwner404(t *testing.T) {
	store := &stubVideoStore{
		updateDownloadPermission: func(context.Context, db.UpdateVideoDownloadPermissionParams) (db.Video, error) {
			return db.Video{}, sql.ErrNoRows
		},
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{tx: &stubVideoTx{}}, &stubR2{}, &stubEnqueuer{}, downloadTestCfg())
	e := newVideoEcho(vh, http.MethodPatch, "/api/videos/:id/download-permission", vh.UpdateDownloadPermission)

	rec := doJSON(e, http.MethodPatch, "/api/videos/"+testVideoID.String()+"/download-permission", `{"allow_download":true}`)
	assertErrCode(t, rec, http.StatusNotFound, shared.CodeNotFound)
}

func TestUpdateDownloadPermission_MissingField400(t *testing.T) {
	vh := newVideoHandlerForTest(&stubVideoStore{}, &stubVideoTxRunner{tx: &stubVideoTx{}}, &stubR2{}, &stubEnqueuer{}, downloadTestCfg())
	e := newVideoEcho(vh, http.MethodPatch, "/api/videos/:id/download-permission", vh.UpdateDownloadPermission)

	rec := doJSON(e, http.MethodPatch, "/api/videos/"+testVideoID.String()+"/download-permission", `{}`)
	assertErrCode(t, rec, http.StatusBadRequest, shared.CodeValidationError)
}

func TestDownloadFilename_SanitizesUnsafeInput(t *testing.T) {
	got := downloadFilename(sql.NullString{String: `../../etc/passwd "x"` + "\r\n", Valid: true}, testVideoID)
	if strings.ContainsAny(got, `/\")`+"\r\n\t") {
		t.Fatalf("filename still contains unsafe characters: %q", got)
	}
	if !strings.HasSuffix(got, ".mp4") || strings.Contains(got, "..") {
		t.Fatalf("filename = %q", got)
	}

	empty := downloadFilename(sql.NullString{}, testVideoID)
	if !strings.HasPrefix(empty, "video-") {
		t.Fatalf("empty-title filename = %q", empty)
	}
}

func TestDownloadFilename_Unicode(t *testing.T) {
	short := testVideoID.String()[:8]
	for _, tc := range []struct{ name, title, want string }{
		{"indonesian accents", "Résumé kucing lucu", "Résumé-kucing-lucu-" + short + ".mp4"},
		{"cjk", "猫の動画", "猫の動画-" + short + ".mp4"},
		{"emoji dropped", "Lucu 😂😂 banget", "Lucu-banget-" + short + ".mp4"},
		{"only emoji", "😂😂", "video-" + short + ".mp4"},
		{"bidi override cannot spoof extension", "evil\u202Egpj.exe", "evil-gpj-exe-" + short + ".mp4"},
		{"path and crlf", "a/b\\c\r\nd", "a-b-c-d-" + short + ".mp4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := downloadFilename(sql.NullString{String: tc.title, Valid: true}, testVideoID)
			if got != tc.want {
				t.Fatalf("filename = %q, want %q", got, tc.want)
			}
			if strings.ContainsAny(got, "\u202E\u202D\u200E\u200F") {
				t.Fatalf("filename contains bidi control: %q", got)
			}
		})
	}
	long := downloadFilename(sql.NullString{String: strings.Repeat("é", 200), Valid: true}, testVideoID)
	if n := len([]rune(long)); n > 60+1+8+4 {
		t.Fatalf("long title not capped: %d runes", n)
	}
}

func TestCanDownload(t *testing.T) {
	key := sql.NullString{String: testDownloadKey, Valid: true}
	for _, tc := range []struct {
		name      string
		hasViewer bool
		isOwner   bool
		status    string
		key       sql.NullString
		allow     bool
		want      bool
	}{
		{name: "anonymous never", hasViewer: false, isOwner: false, status: "READY", key: key, allow: true, want: false},
		{name: "owner ready", hasViewer: true, isOwner: true, status: "READY", key: key, allow: false, want: true},
		{name: "viewer allowed", hasViewer: true, isOwner: false, status: "READY", key: key, allow: true, want: true},
		{name: "viewer disabled", hasViewer: true, isOwner: false, status: "READY", key: key, allow: false, want: false},
		{name: "no artifact", hasViewer: true, isOwner: true, status: "READY", key: sql.NullString{}, allow: true, want: false},
		{name: "not ready", hasViewer: true, isOwner: true, status: "PROCESSING", key: key, allow: true, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := canDownload(tc.hasViewer, tc.isOwner, tc.status, tc.key, tc.allow); got != tc.want {
				t.Fatalf("canDownload = %v, want %v", got, tc.want)
			}
		})
	}
}

// Ensure the stubs still satisfy the interfaces after the
// issue #121 additions.
var (
	_ r2ObjectStore = (*stubR2)(nil)
	_ videoStore    = (*stubVideoStore)(nil)
)

func TestDownloadVideo_DeletedIs404ForOwner(t *testing.T) {
	video := downloadableVideo(testViewerID, true, testDownloadKey)
	video.Status = "DELETED"
	vh := newDownloadTestHandler(video, true, nil)
	e := newVideoEcho(vh, http.MethodGet, "/api/videos/:id/download", vh.DownloadVideo)
	rec := doJSON(e, http.MethodGet, "/api/videos/"+testVideoID.String()+"/download", "")
	assertErrCode(t, rec, http.StatusNotFound, shared.CodeNotFound)
}
