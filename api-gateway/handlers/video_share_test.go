// video_share_test.go covers issue #120: anonymous video
// detail, canonical share_url, private-field redaction, the
// Open Graph page, the stable thumbnail endpoint, and the
// per-IP throttle wiring.
package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"golang.org/x/time/rate"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

var testShareCfg = &shared.APIConfig{
	APIBaseURL:       "https://api.example.com",
	PublicWebURL:     "https://share.example.com",
	PublicAppURL:     "",
	MediaTokenSecret: "test-secret",
	MediaTokenTTL:    15 * time.Minute,
}

func shareDetailRow(status string, private bool) db.GetVideoDetailRow {
	return db.GetVideoDetailRow{
		ID:            testVideoID,
		UserID:        testOwnerID,
		Title:         nullStringFixture("Judul video"),
		Description:   nullStringFixture("Deskripsi video"),
		Status:        status,
		ThumbnailKey:  nullStringFixture("thumbs/" + testOwnerID.String() + "/" + testVideoID.String() + "/thumb.jpg"),
		UserID2:       testOwnerID,
		UserUsername:  "owner",
		UserIsPrivate: private,
		CreatedAt:     time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
	}
}

func nullStringFixture(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func newShareR2(body []byte) *stubR2 {
	return &stubR2{
		presignGet: func(_ context.Context, key string, _ time.Duration) (string, error) {
			return "https://r2.example/" + key + "?sig=abc", nil
		},
		getObject: func(_ context.Context, key string, _ int64) ([]byte, error) {
			return body, nil
		},
	}
}

func anonymousRequest(e *echo.Echo, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func TestGetVideoDetail_AnonymousPublicReady(t *testing.T) {
	store := &stubUserStore{
		getVideoDetail: func(_ context.Context, arg db.GetVideoDetailParams) (db.GetVideoDetailRow, error) {
			if arg.ViewerID.Valid {
				t.Errorf("anonymous detail must pass an invalid ViewerID, got %+v", arg.ViewerID)
			}
			return shareDetailRow("READY", false), nil
		},
		getUserByID: func(_ context.Context, id uuid.UUID) (db.User, error) {
			return activePublicOwner(), nil
		},
	}
	r2 := newShareR2(nil)
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, r2, &stubEnqueuer{}, testShareCfg)
	e := echo.New()
	e.GET("/api/videos/:id", vh.GetVideoDetail)

	rec := anonymousRequest(e, http.MethodGet, "/api/videos/"+testVideoID.String(), map[string]string{
		"Host": "evil.example", // share_url must ignore the request Host
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}

	var got VideoObject
	decodeData(t, rec, &got)
	if got.IsOwner || got.LikedByMe {
		t.Errorf("anonymous flags = is_owner:%v liked_by_me:%v, want false/false", got.IsOwner, got.LikedByMe)
	}
	if got.RetryCount != nil {
		t.Errorf("anonymous detail leaked retry_count: %v", *got.RetryCount)
	}
	wantShare := "https://share.example.com/v/" + testVideoID.String()
	if got.ShareURL == nil || *got.ShareURL != wantShare {
		t.Errorf("share_url = %v, want %q", got.ShareURL, wantShare)
	}
	if cc := rec.Header().Get(echo.HeaderCacheControl); cc != "public, max-age=0, must-revalidate" {
		t.Errorf("cache-control = %q", cc)
	}
	if vary := rec.Header().Get(echo.HeaderVary); !strings.Contains(vary, "Authorization") {
		t.Errorf("Vary = %q, want Authorization", vary)
	}
}

func TestGetVideoDetail_ShareURLFallsBackToAPIBaseURL(t *testing.T) {
	cfg := *testShareCfg
	cfg.PublicWebURL = ""
	store := &stubUserStore{
		getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) {
			return shareDetailRow("READY", false), nil
		},
		getUserByID: func(context.Context, uuid.UUID) (db.User, error) { return activePublicOwner(), nil },
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, newShareR2(nil), &stubEnqueuer{}, &cfg)
	e := echo.New()
	e.GET("/api/videos/:id", vh.GetVideoDetail)

	rec := anonymousRequest(e, http.MethodGet, "/api/videos/"+testVideoID.String(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var got VideoObject
	decodeData(t, rec, &got)
	want := "https://api.example.com/v/" + testVideoID.String()
	if got.ShareURL == nil || *got.ShareURL != want {
		t.Errorf("share_url = %v, want %q", got.ShareURL, want)
	}
}

func TestGetVideoDetail_AnonymousPrivateOwner404NoFollowProbe(t *testing.T) {
	store := &stubUserStore{
		getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) {
			return shareDetailRow("READY", true), nil
		},
		getUserByID: func(_ context.Context, id uuid.UUID) (db.User, error) {
			return db.User{ID: id, IsActive: true, IsPrivate: true, Username: "private"}, nil
		},
		isFollowing: func(context.Context, db.IsFollowingParams) (bool, error) {
			t.Error("anonymous private-owner detail must not probe the follow table")
			return false, nil
		},
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, newShareR2(nil), &stubEnqueuer{}, testShareCfg)
	e := echo.New()
	e.GET("/api/videos/:id", vh.GetVideoDetail)

	rec := anonymousRequest(e, http.MethodGet, "/api/videos/"+testVideoID.String(), nil)
	assertErrCode(t, rec, http.StatusNotFound, shared.CodeNotFound)
	if cc := rec.Header().Get(echo.HeaderCacheControl); cc != "no-store" {
		t.Errorf("404 cache-control = %q, want no-store", cc)
	}
}

func TestGetVideoDetail_AnonymousVisibilityMatrix(t *testing.T) {
	cases := []struct {
		name       string
		status     string
		owner      db.User
		ownerErr   error
		wantStatus int
	}{
		{name: "non-ready", status: "PROCESSING", owner: activePublicOwner(), wantStatus: http.StatusNotFound},
		{name: "inactive", status: "READY", owner: db.User{ID: testOwnerID, IsActive: false}, wantStatus: http.StatusNotFound},
		{name: "deleted", status: "DELETED", owner: activePublicOwner(), wantStatus: http.StatusNotFound},
		{name: "owner missing", status: "READY", ownerErr: errors.New("missing"), wantStatus: http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &stubUserStore{
				getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) {
					return shareDetailRow(tc.status, false), nil
				},
				getUserByID: func(_ context.Context, id uuid.UUID) (db.User, error) {
					if tc.ownerErr != nil && tc.owner.ID == uuid.Nil {
						return db.User{}, tc.ownerErr
					}
					return tc.owner, nil
				},
			}
			vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, newShareR2(nil), &stubEnqueuer{}, testShareCfg)
			e := echo.New()
			e.GET("/api/videos/:id", vh.GetVideoDetail)
			rec := anonymousRequest(e, http.MethodGet, "/api/videos/"+testVideoID.String(), nil)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestGetVideoDetail_PrivateFollowerRegression(t *testing.T) {
	store := &stubUserStore{
		getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) {
			return shareDetailRow("READY", true), nil
		},
		getUserByID: func(_ context.Context, id uuid.UUID) (db.User, error) {
			return db.User{ID: id, IsActive: true, IsPrivate: true, Username: "private"}, nil
		},
		isFollowing: func(_ context.Context, arg db.IsFollowingParams) (bool, error) {
			if arg.FollowerID != testViewerID || arg.FolloweeID != testOwnerID {
				t.Errorf("IsFollowing args = %+v", arg)
			}
			return true, nil
		},
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, newShareR2(nil), &stubEnqueuer{}, testShareCfg)
	e := harnessAuthEcho(viewerUser(), http.MethodGet, "/api/videos/:id", vh.GetVideoDetail)

	rec := doJSON(e, http.MethodGet, "/api/videos/"+testVideoID.String(), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var got VideoObject
	decodeData(t, rec, &got)
	if got.RetryCount != nil {
		t.Error("follower must not see retry_count")
	}
	if got.ShareURL != nil {
		t.Errorf("private-owner video must not expose share_url, got %v", *got.ShareURL)
	}
	if cc := rec.Header().Get(echo.HeaderCacheControl); cc != "private, no-store" {
		t.Errorf("authenticated cache-control = %q", cc)
	}
}

func TestGetVideoDetail_OwnerStillSeesRetryCount(t *testing.T) {
	store := &stubUserStore{
		getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) {
			row := shareDetailRow("PROCESSING", false)
			row.RetryCount = 2
			return row, nil
		},
		getUserByID: func(context.Context, uuid.UUID) (db.User, error) { return activePublicOwner(), nil },
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, newShareR2(nil), &stubEnqueuer{}, testShareCfg)
	e := harnessAuthEcho(db.User{ID: testOwnerID, IsActive: true, Username: "owner"},
		http.MethodGet, "/api/videos/:id", vh.GetVideoDetail)

	rec := doJSON(e, http.MethodGet, "/api/videos/"+testVideoID.String(), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var got VideoObject
	decodeData(t, rec, &got)
	if got.RetryCount == nil || *got.RetryCount != 2 {
		t.Errorf("owner retry_count = %v, want 2", got.RetryCount)
	}
	if !got.IsOwner {
		t.Error("owner is_owner = false")
	}
}

func TestSharePage_RendersEscapedOpenGraph(t *testing.T) {
	row := shareDetailRow("READY", false)
	row.Title = nullStringFixture(`<script>"'& judul`)
	row.Description = nullStringFixture(`deskripsi <script>alert(1)</script> & " kutip`)
	store := &stubUserStore{
		getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) { return row, nil },
		getUserByID:    func(context.Context, uuid.UUID) (db.User, error) { return activePublicOwner(), nil },
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, newShareR2([]byte("\xff\xd8\xffjpeg")), &stubEnqueuer{}, testShareCfg)
	e := echo.New()
	e.GET("/v/:id", vh.SharePage)

	rec := anonymousRequest(e, http.MethodGet, "/v/"+testVideoID.String(), map[string]string{
		"User-Agent": "WhatsApp/2",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`property="og:type" content="video.other"`,
		`name="twitter:card" content="summary_large_image"`,
		`rel="canonical" href="https://share.example.com/v/` + testVideoID.String() + `"`,
		`property="og:image" content="https://share.example.com/v/` + testVideoID.String() + `/thumbnail"`,
		`&lt;script&gt;&#34;&#39;&amp; judul`,
		`&lt;script&gt;alert(1)&lt;/script&gt; &amp; &#34; kutip`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("share HTML missing %q\nbody=%s", want, body)
		}
	}
	if strings.Contains(body, "<script>alert(1)") {
		t.Error("share HTML contains unescaped user script")
	}
	if cc := rec.Header().Get(echo.HeaderCacheControl); cc != "public, max-age=0, must-revalidate" {
		t.Errorf("cache-control = %q", cc)
	}
}

func TestSharePage_HumanRedirectsToApp(t *testing.T) {
	cfg := *testShareCfg
	cfg.PublicAppURL = "https://mokibox.example"
	store := &stubUserStore{
		getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) {
			return shareDetailRow("READY", false), nil
		},
		getUserByID: func(context.Context, uuid.UUID) (db.User, error) { return activePublicOwner(), nil },
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, newShareR2(nil), &stubEnqueuer{}, &cfg)
	e := echo.New()
	e.GET("/v/:id", vh.SharePage)

	rec := anonymousRequest(e, http.MethodGet, "/v/"+testVideoID.String(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	want := `location.replace("https://mokibox.example/v/` + testVideoID.String() + `")`
	if !strings.Contains(rec.Body.String(), want) {
		t.Errorf("human redirect missing %q\nbody=%s", want, rec.Body.String())
	}
}

func TestSharePage_Private404WithoutMetadata(t *testing.T) {
	row := shareDetailRow("READY", true)
	row.Title = nullStringFixture("Rahasia banget")
	store := &stubUserStore{
		getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) { return row, nil },
		getUserByID: func(_ context.Context, id uuid.UUID) (db.User, error) {
			return db.User{ID: id, IsActive: true, IsPrivate: true}, nil
		},
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, newShareR2(nil), &stubEnqueuer{}, testShareCfg)
	e := echo.New()
	e.GET("/v/:id", vh.SharePage)

	rec := anonymousRequest(e, http.MethodGet, "/v/"+testVideoID.String(), map[string]string{
		"User-Agent": "facebookexternalhit/1.1",
	})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "Rahasia") {
		t.Error("404 body leaked the video title")
	}
	if cc := rec.Header().Get(echo.HeaderCacheControl); cc != "no-store" {
		t.Errorf("404 cache-control = %q", cc)
	}
}

func TestSharePage_DBErrorReturns503NoMetadata(t *testing.T) {
	store := &stubUserStore{
		getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) {
			return db.GetVideoDetailRow{}, errors.New("db down")
		},
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, newShareR2(nil), &stubEnqueuer{}, testShareCfg)
	e := echo.New()
	e.GET("/v/:id", vh.SharePage)

	rec := anonymousRequest(e, http.MethodGet, "/v/"+testVideoID.String(), nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(strings.ToLower(rec.Body.String()), "db down") {
		t.Error("503 body leaked internal error")
	}
	if cc := rec.Header().Get(echo.HeaderCacheControl); cc != "no-store" {
		t.Errorf("503 cache-control = %q", cc)
	}
	if ra := rec.Header().Get("Retry-After"); ra != "30" {
		t.Errorf("503 retry-after = %q, want 30", ra)
	}
}

func TestShareThumbnail_StreamsStableImage(t *testing.T) {
	jpeg := []byte("\xff\xd8\xff\xe0test-jpeg-bytes")
	store := &stubUserStore{
		getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) {
			return shareDetailRow("READY", false), nil
		},
		getUserByID: func(context.Context, uuid.UUID) (db.User, error) { return activePublicOwner(), nil },
	}
	r2 := &stubR2{
		getObject: func(_ context.Context, key string, maxBytes int64) ([]byte, error) {
			if key != shareDetailRow("READY", false).ThumbnailKey.String {
				t.Errorf("thumbnail key = %q", key)
			}
			return jpeg, nil
		},
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, r2, &stubEnqueuer{}, testShareCfg)
	e := echo.New()
	e.GET("/v/:id/thumbnail", vh.ShareThumbnail)

	rec := anonymousRequest(e, http.MethodGet, "/v/"+testVideoID.String()+"/thumbnail", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if !bytes.Equal(rec.Body.Bytes(), jpeg) {
		t.Error("thumbnail body mismatch")
	}
	if ct := rec.Header().Get(echo.HeaderContentType); !strings.HasPrefix(ct, "image/") {
		t.Errorf("content-type = %q", ct)
	}
	if cc := rec.Header().Get(echo.HeaderCacheControl); cc != "public, max-age=0, must-revalidate" {
		t.Errorf("cache-control = %q", cc)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag")
	}
	req := httptest.NewRequest(http.MethodGet, "/v/"+testVideoID.String()+"/thumbnail", nil)
	req.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	e.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("conditional status = %d, want 304", rec2.Code)
	}
}

func TestShareThumbnail_ConditionalWeakAndList(t *testing.T) {
	jpeg := []byte("\xff\xd8\xff\xe0test-jpeg-bytes")
	store := &stubUserStore{
		getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) {
			return shareDetailRow("READY", false), nil
		},
		getUserByID: func(context.Context, uuid.UUID) (db.User, error) { return activePublicOwner(), nil },
	}
	r2 := &stubR2{
		getObject: func(context.Context, string, int64) ([]byte, error) { return jpeg, nil },
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, r2, &stubEnqueuer{}, testShareCfg)
	e := echo.New()
	e.GET("/v/:id/thumbnail", vh.ShareThumbnail)

	rec := anonymousRequest(e, http.MethodGet, "/v/"+testVideoID.String()+"/thumbnail", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag")
	}

	header := func(value string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v/"+testVideoID.String()+"/thumbnail", nil)
		req.Header.Set("If-None-Match", value)
		r := httptest.NewRecorder()
		e.ServeHTTP(r, req)
		return r
	}

	for name, value := range map[string]string{
		"weak":         "W/" + etag,
		"list":         `"unrelated", ` + etag,
		"wildcard":     "*",
		"padded-list":  "  " + `"a"` + " , " + etag + "  ",
		"weak-in-list": `"a", W/` + etag,
	} {
		if r := header(value); r.Code != http.StatusNotModified {
			t.Errorf("%s: status = %d, want 304", name, r.Code)
		} else if got := r.Header().Get("ETag"); got != etag {
			t.Errorf("%s: 304 ETag = %q, want %q", name, got, etag)
		}
	}

	for name, value := range map[string]string{
		"empty":           "",
		"other":           `"unrelated", W/"also-unrelated"`,
		"prefix":          `"` + etag[1:len(etag)-1] + `0"`,
		"comma-in-quotes": `"` + etag[1:len(etag)-1] + `,x"`,
	} {
		if r := header(value); r.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200", name, r.Code)
		}
	}
}

func TestIfNoneMatch(t *testing.T) {
	const etag = `"abc123"`
	cases := []struct {
		header string
		want   bool
	}{
		{``, false},
		{`"abc123"`, true},
		{`W/"abc123"`, true},
		{`W/"abc123" , "zzz"`, true},
		{`"zzz", W/"abc123"`, true},
		{`*`, true},
		{` * `, true},
		{`"zzz"`, false},
		{`W/"zzz"`, false},
		// An entity-tag may contain a comma; splitting on it would
		// fabricate the tag "abc123" out of `"abc,123"`.
		{`"abc,123"`, false},
		{`"abc,123", "zzz"`, false},
	}
	for _, tc := range cases {
		if got := ifNoneMatch(tc.header, etag); got != tc.want {
			t.Errorf("ifNoneMatch(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
}

func TestShareThumbnail_Private404(t *testing.T) {
	store := &stubUserStore{
		getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) {
			return shareDetailRow("READY", true), nil
		},
		getUserByID: func(_ context.Context, id uuid.UUID) (db.User, error) {
			return db.User{ID: id, IsActive: true, IsPrivate: true}, nil
		},
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, newShareR2(nil), &stubEnqueuer{}, testShareCfg)
	e := echo.New()
	e.GET("/v/:id/thumbnail", vh.ShareThumbnail)

	rec := anonymousRequest(e, http.MethodGet, "/v/"+testVideoID.String()+"/thumbnail", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestGetVideoDetail_AnonymousRateLimit429(t *testing.T) {
	store := &stubUserStore{
		getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) {
			return shareDetailRow("READY", false), nil
		},
		getUserByID: func(context.Context, uuid.UUID) (db.User, error) { return activePublicOwner(), nil },
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, newShareR2(nil), &stubEnqueuer{}, testShareCfg)
	limiter, err := middleware.NewRateLimitOptionalAuth(middleware.RateLimitConfig{
		Rate: rate.Limit(1), Burst: 1,
		TTL: time.Minute, SweepInterval: time.Minute,
	}, "")
	if err != nil {
		t.Fatalf("limiter: %v", err)
	}
	e := echo.New()
	e.GET("/api/videos/:id", vh.GetVideoDetail, limiter)

	if rec := anonymousRequest(e, http.MethodGet, "/api/videos/"+testVideoID.String(), nil); rec.Code != http.StatusOK {
		t.Fatalf("first request = %d, want 200", rec.Code)
	}
	rec := anonymousRequest(e, http.MethodGet, "/api/videos/"+testVideoID.String(), nil)
	assertErrCode(t, rec, http.StatusTooManyRequests, shared.CodeRateLimited)
}

// TestShare_HeadMirrorsGetWithoutBody pins issue #145 against a
// real HTTP server (httptest.ResponseRecorder does not strip the
// body of a HEAD response the way net/http does).
func TestShare_HeadMirrorsGetWithoutBody(t *testing.T) {
	jpeg := []byte("\xff\xd8\xff\xe0test-jpeg-bytes")
	store := &stubUserStore{
		getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) {
			return shareDetailRow("READY", false), nil
		},
		getUserByID: func(context.Context, uuid.UUID) (db.User, error) { return activePublicOwner(), nil },
	}
	r2 := &stubR2{
		getObject: func(context.Context, string, int64) ([]byte, error) { return jpeg, nil },
	}
	vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, r2, &stubEnqueuer{}, testShareCfg)
	e := echo.New()
	methods := []string{http.MethodGet, http.MethodHead}
	e.Match(methods, "/v/:id", vh.SharePage)
	e.Match(methods, "/v/:id/thumbnail", vh.ShareThumbnail)
	srv := httptest.NewServer(e)
	defer srv.Close()

	for _, path := range []string{"/v/" + testVideoID.String(), "/v/" + testVideoID.String() + "/thumbnail"} {
		get, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		getBody, _ := io.ReadAll(get.Body)
		get.Body.Close()

		head, err := http.Head(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		headBody, _ := io.ReadAll(head.Body)
		head.Body.Close()

		if head.StatusCode != http.StatusOK || get.StatusCode != http.StatusOK {
			t.Fatalf("%s: GET=%d HEAD=%d, want both 200", path, get.StatusCode, head.StatusCode)
		}
		if len(headBody) != 0 {
			t.Errorf("%s: HEAD returned a %d-byte body", path, len(headBody))
		}
		if len(getBody) == 0 {
			t.Errorf("%s: GET returned an empty body", path)
		}
		for _, h := range []string{"Cache-Control", "Content-Type", "Etag"} {
			if get.Header.Get(h) != head.Header.Get(h) {
				t.Errorf("%s: header %s differs: GET=%q HEAD=%q", path, h, get.Header.Get(h), head.Header.Get(h))
			}
		}
	}
}

// #146: dimensions come from the stored thumbnail; an unreadable
// image omits the tags without failing the page.
func TestSharePage_OGImageDimensions(t *testing.T) {
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 48, 85)), nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		thumb []byte
		want  bool
	}{
		{"jpeg", jpg.Bytes(), true},
		{"corrupt", []byte("not an image"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &stubUserStore{
				getVideoDetail: func(context.Context, db.GetVideoDetailParams) (db.GetVideoDetailRow, error) {
					return shareDetailRow("READY", false), nil
				},
				getUserByID: func(context.Context, uuid.UUID) (db.User, error) { return activePublicOwner(), nil },
			}
			vh := newVideoHandlerForTest(store, &stubVideoTxRunner{}, newShareR2(tc.thumb), &stubEnqueuer{}, testShareCfg)
			e := echo.New()
			e.GET("/v/:id", vh.SharePage)

			rec := anonymousRequest(e, http.MethodGet, "/v/"+testVideoID.String(), nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d", rec.Code)
			}
			body := rec.Body.String()
			got := strings.Contains(body, `property="og:image:width" content="48"`) &&
				strings.Contains(body, `property="og:image:height" content="85"`)
			if got != tc.want {
				t.Errorf("dimension tags present = %v, want %v\n%s", got, tc.want, body)
			}
		})
	}
}
