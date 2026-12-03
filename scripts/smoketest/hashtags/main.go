// Hashtag smoke test (issue #110): real HTTP + real
// Postgres, no external services.
//
// It spins up the actual HashtagHandler behind the real
// middleware.AuthenticateOptional and asserts the acceptance
// criteria that cannot be proven by a unit test alone:
//
//  1. HASHTAGS_ENABLED=false returns 404 on all four read
//     endpoints (the write path is exercised elsewhere).
//  2. A missing tag is 404, an invalid name is 400.
//  3. Anonymous and logged-in counts differ exactly by the
//     videos the viewer is allowed to see: their own videos
//     and private accounts they follow. PENDING_UPLOAD
//     videos and unfollowed private accounts never appear.
//  4. 55 videos paged with limit=20 produce 20/20/15 with no
//     duplicate or skipped id and no next_cursor on page 3.
//  5. Autocomplete returns prefix matches, an invalid prefix
//     is an empty 200 (never a 400), and trending is capped
//     at the requested limit, is stable across the 60s cache
//     window, and excludes tags whose only videos are older
//     than 24h.
//  6. VideoObject.hashtags is always an array and carries the
//     linked tag names.
//  7. A present-but-invalid bearer token fails closed (401).
//
// Redis is not a dependency of the hashtag read path (the
// cache is process-local), so the trending assertion also
// proves the endpoints stay 200 with no Redis.
//
// Usage (requires a migrated Postgres, 019 included):
//
//	DATABASE_URL=postgres://... go run ./scripts/smoketest/hashtags
//
// It runs twice back-to-back and cleans its own seed data.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/handlers"
	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

const usernamePrefix = "smoke-test-hashtag-"

// Tag names are fixed (not random) so the assertions stay
// readable; cleanup removes exactly this prefix. All are
// lowercase, which the schema CHECK requires.
const (
	goTag     = "smokehashgo"
	kopiTag   = "smokehashkopi"
	pageTag   = "smokehashpage"
	trendTag  = "smokehashtrend"
	oldTag    = "smokehashold"
	missing   = "smokehashmissing"
	badName   = "bad-name"
	pageCount = 55
)

type stubTokenVerifier struct{}

func (v *stubTokenVerifier) CheckToken(_ context.Context, rawToken string) (string, error) {
	if rawToken == "" || strings.HasPrefix(rawToken, "invalid") {
		return "", errors.New("unauthorized token")
	}
	return rawToken, nil
}

func main() {
	log.Println("Running hashtag smoke test run 1...")
	if err := runSmoke(); err != nil {
		log.Fatalf("FAIL (run 1): %v", err)
	}
	log.Println("Running hashtag smoke test run 2 (back-to-back)...")
	if err := runSmoke(); err != nil {
		log.Fatalf("FAIL (run 2): %v", err)
	}
	log.Println("PASS hashtags (2x back-to-back PASS)")
}

type seed struct {
	viewerID         uuid.UUID
	viewerToken      string
	vPublic          uuid.UUID
	vFollowedPrivate uuid.UUID
	vStrangerPrivate uuid.UUID
	vPending         uuid.UUID
	vTrendNew        uuid.UUID
	vTrendOld        uuid.UUID
}

func runSmoke() error {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return fmt.Errorf("DATABASE_URL environment variable is required")
	}

	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("sql.Open: %w", err)
	}
	defer sqlDB.Close()
	if err := sqlDB.PingContext(ctx); err != nil {
		return fmt.Errorf("ping postgres: %w", err)
	}

	if err := cleanupSeedData(ctx, sqlDB); err != nil {
		return fmt.Errorf("cleanup seed data: %w", err)
	}
	defer func() { _ = cleanupSeedData(context.Background(), sqlDB) }()

	q := db.New(sqlDB)
	r2, err := shared.NewR2Client(context.Background(), shared.R2Config{
		AccountID:       "dummy",
		AccessKeyID:     "dummy",
		SecretAccessKey: "dummy",
		Bucket:          "mokibox",
		Endpoint:        "https://r2.example.com",
	})
	if err != nil {
		return fmt.Errorf("NewR2Client: %w", err)
	}

	s, err := seedData(ctx, sqlDB, q)
	if err != nil {
		return fmt.Errorf("seed data: %w", err)
	}

	onCfg := &shared.APIConfig{
		APIBaseURL:       "http://localhost:8080",
		MediaTokenSecret: "secret-key-1234567890-secret-key-1234567890",
		MediaTokenTTL:    15 * time.Minute,
		HashtagsEnabled:  true,
	}
	onServer, err := newServer(onCfg, q, r2)
	if err != nil {
		return err
	}
	defer onServer.Close()

	offCfg := *onCfg
	offCfg.HashtagsEnabled = false
	offServer, err := newServer(&offCfg, q, r2)
	if err != nil {
		return err
	}
	defer offServer.Close()

	// 1. Feature flag off hides the whole read surface.
	for _, path := range []string{
		"/api/hashtags/search?q=" + goTag,
		"/api/hashtags/trending",
		"/api/hashtags/" + goTag,
		"/api/hashtags/" + goTag + "/videos",
	} {
		if status, _, _ := get(offServer, path, ""); status != http.StatusNotFound {
			return fmt.Errorf("flag off: GET %s = %d, want 404", path, status)
		}
	}

	// 2. Metadata: anon sees only the public video, the
	// viewer sees the followed private one too.
	anonMeta, err := getMeta(onServer, goTag, "")
	if err != nil {
		return err
	}
	if anonMeta.Name != goTag || anonMeta.VideosCount != 1 {
		return fmt.Errorf("anon meta = %+v, want name=%s count=1", anonMeta, goTag)
	}
	if status, _, _ := get(onServer, "/api/hashtags/"+missing, ""); status != http.StatusNotFound {
		return fmt.Errorf("missing hashtag = %d, want 404", status)
	}
	if status, _, _ := get(onServer, "/api/hashtags/"+badName, ""); status != http.StatusBadRequest {
		return fmt.Errorf("invalid hashtag name = %d, want 400", status)
	}
	if status, _, _ := get(onServer, "/api/hashtags/"+goTag, "invalid-token"); status != http.StatusUnauthorized {
		return fmt.Errorf("invalid bearer token = %d, want 401", status)
	}

	viewerMeta, err := getMeta(onServer, goTag, s.viewerToken)
	if err != nil {
		return err
	}
	if viewerMeta.VideosCount != 2 {
		return fmt.Errorf("viewer meta count = %d, want 2", viewerMeta.VideosCount)
	}

	// 3. Video list visibility. Anon: vPublic only.
	// Viewer: vPublic + followed private. Never stranger
	// private, never PENDING_UPLOAD.
	anonVideos, err := getVideos(onServer, goTag, "", 50, "")
	if err != nil {
		return err
	}
	if ids := idSet(anonVideos.Data); len(ids) != 1 || !hasID(ids, s.vPublic) {
		return fmt.Errorf("anon list ids = %v, want only %s", ids, s.vPublic)
	}
	if anonVideos.Data[0].Hashtags == nil {
		return fmt.Errorf("hashtags field is null, want an array")
	}
	if !contains(anonVideos.Data[0].Hashtags, goTag) || !contains(anonVideos.Data[0].Hashtags, kopiTag) {
		return fmt.Errorf("public video hashtags = %v, want %s and %s", anonVideos.Data[0].Hashtags, goTag, kopiTag)
	}

	viewerVideos, err := getVideos(onServer, goTag, s.viewerToken, 50, "")
	if err != nil {
		return err
	}
	viewerIDs := idSet(viewerVideos.Data)
	if len(viewerIDs) != 2 || !hasID(viewerIDs, s.vPublic) || !hasID(viewerIDs, s.vFollowedPrivate) {
		return fmt.Errorf("viewer list ids = %v, want %s and %s", viewerIDs, s.vPublic, s.vFollowedPrivate)
	}
	if hasID(viewerIDs, s.vStrangerPrivate) || hasID(viewerIDs, s.vPending) {
		return fmt.Errorf("viewer list leaked stranger-private or pending video: %v", viewerIDs)
	}

	// 4. Pagination: 55 videos, limit 20 -> 20/20/15.
	wantSizes := []int{20, 20, 15}
	all := make(map[uuid.UUID]struct{}, pageCount)
	cursor := ""
	for page, want := range wantSizes {
		resp, err := getVideos(onServer, pageTag, "", 20, cursor)
		if err != nil {
			return err
		}
		if len(resp.Data) != want {
			return fmt.Errorf("page %d size = %d, want %d", page+1, len(resp.Data), want)
		}
		for _, v := range resp.Data {
			if _, dup := all[v.ID]; dup {
				return fmt.Errorf("page %d repeated video %s", page+1, v.ID)
			}
			all[v.ID] = struct{}{}
		}
		last := page == len(wantSizes)-1
		if last && resp.Pagination.NextCursor != nil {
			return fmt.Errorf("last page has next_cursor %q, want none", *resp.Pagination.NextCursor)
		}
		if !last && resp.Pagination.NextCursor == nil {
			return fmt.Errorf("page %d missing next_cursor", page+1)
		}
		if !last {
			cursor = *resp.Pagination.NextCursor
		}
	}
	if len(all) != pageCount {
		return fmt.Errorf("pagination saw %d unique videos, want %d", len(all), pageCount)
	}

	// 5. Autocomplete and trending.
	search, err := getSearch(onServer, goTag, "")
	if err != nil {
		return err
	}
	found := false
	for _, item := range search.Data {
		if item.Name == goTag {
			found = true
			if item.VideosCount != 1 {
				return fmt.Errorf("anon search count = %d, want 1", item.VideosCount)
			}
		}
	}
	if !found {
		return fmt.Errorf("search prefix %q did not return %q", goTag, goTag)
	}
	badSearch, err := getSearch(onServer, badName, "")
	if err != nil {
		return err
	}
	if len(badSearch.Data) != 0 {
		return fmt.Errorf("invalid prefix returned %d rows, want 0", len(badSearch.Data))
	}

	firstTrend, firstBody, err := getTrendingBody(onServer, 50, "")
	if err != nil {
		return err
	}
	_, secondBody, err := getTrendingBody(onServer, 50, "")
	if err != nil {
		return err
	}
	if string(firstBody) != string(secondBody) {
		return fmt.Errorf("trending changed inside the cache window")
	}
	if len(firstTrend.Data) > 50 {
		return fmt.Errorf("trending returned %d rows, want <= 50", len(firstTrend.Data))
	}
	seenTrend := false
	for _, item := range firstTrend.Data {
		if item.Name == oldTag {
			return fmt.Errorf("trending included %q (only a 25h-old video)", oldTag)
		}
		if item.Name == trendTag {
			seenTrend = true
			if item.VideosCount != 1 {
				return fmt.Errorf("trending count for %q = %d, want 1", trendTag, item.VideosCount)
			}
		}
	}
	if !seenTrend {
		return fmt.Errorf("trending did not include recent %q", trendTag)
	}

	return nil
}

type meta struct {
	Name        string `json:"name"`
	VideosCount int64  `json:"videos_count"`
}

type metaResp struct {
	Data meta `json:"data"`
}

type videoItem struct {
	ID       uuid.UUID `json:"id"`
	Hashtags []string  `json:"hashtags"`
}

type videoListResp struct {
	Data       []videoItem `json:"data"`
	Pagination struct {
		NextCursor *string `json:"next_cursor"`
	} `json:"pagination"`
}

type hashtagListResp struct {
	Data       []meta `json:"data"`
	Pagination struct {
		NextCursor *string `json:"next_cursor"`
	} `json:"pagination"`
}

func newServer(cfg *shared.APIConfig, q *db.Queries, r2 *shared.R2Client) (*httptest.Server, error) {
	h, err := handlers.NewHashtagHandler(q, r2, cfg)
	if err != nil {
		return nil, fmt.Errorf("NewHashtagHandler: %w", err)
	}
	auth := middleware.AuthenticateOptional(middleware.AuthenticateConfig{
		Verifier: &stubTokenVerifier{},
		Queries:  q,
	})
	e := echo.New()
	e.GET("/api/hashtags/search", h.SearchHashtags, auth)
	e.GET("/api/hashtags/trending", h.TrendingHashtags, auth)
	e.GET("/api/hashtags/:name", h.GetHashtag, auth)
	e.GET("/api/hashtags/:name/videos", h.ListHashtagVideos, auth)
	return httptest.NewServer(e), nil
}

func get(srv *httptest.Server, path, token string) (int, []byte, error) {
	req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
	if err != nil {
		return 0, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	return res.StatusCode, body, err
}

func getMeta(srv *httptest.Server, name, token string) (meta, error) {
	status, body, err := get(srv, "/api/hashtags/"+url.PathEscape(name), token)
	if err != nil {
		return meta{}, err
	}
	if status != http.StatusOK {
		return meta{}, fmt.Errorf("GET metadata %q = %d: %s", name, status, body)
	}
	var out metaResp
	if err := json.Unmarshal(body, &out); err != nil {
		return meta{}, fmt.Errorf("decode metadata: %w", err)
	}
	return out.Data, nil
}

func getVideos(srv *httptest.Server, name, token string, limit int, cursor string) (videoListResp, error) {
	path := fmt.Sprintf("/api/hashtags/%s/videos?limit=%d", url.PathEscape(name), limit)
	if cursor != "" {
		path += "&cursor=" + url.QueryEscape(cursor)
	}
	status, body, err := get(srv, path, token)
	if err != nil {
		return videoListResp{}, err
	}
	if status != http.StatusOK {
		return videoListResp{}, fmt.Errorf("GET videos %q = %d: %s", name, status, body)
	}
	var out videoListResp
	if err := json.Unmarshal(body, &out); err != nil {
		return videoListResp{}, fmt.Errorf("decode videos: %w", err)
	}
	return out, nil
}

func getSearch(srv *httptest.Server, q, token string) (hashtagListResp, error) {
	status, body, err := get(srv, "/api/hashtags/search?q="+url.QueryEscape(q), token)
	if err != nil {
		return hashtagListResp{}, err
	}
	if status != http.StatusOK {
		return hashtagListResp{}, fmt.Errorf("GET search %q = %d: %s", q, status, body)
	}
	var out hashtagListResp
	if err := json.Unmarshal(body, &out); err != nil {
		return hashtagListResp{}, fmt.Errorf("decode search: %w", err)
	}
	return out, nil
}

func getTrendingBody(srv *httptest.Server, limit int, token string) (hashtagListResp, []byte, error) {
	status, body, err := get(srv, fmt.Sprintf("/api/hashtags/trending?limit=%d", limit), token)
	if err != nil {
		return hashtagListResp{}, nil, err
	}
	if status != http.StatusOK {
		return hashtagListResp{}, nil, fmt.Errorf("GET trending = %d: %s", status, body)
	}
	var out hashtagListResp
	if err := json.Unmarshal(body, &out); err != nil {
		return hashtagListResp{}, nil, fmt.Errorf("decode trending: %w", err)
	}
	return out, body, nil
}

func idSet(items []videoItem) map[uuid.UUID]struct{} {
	out := make(map[uuid.UUID]struct{}, len(items))
	for _, v := range items {
		out[v.ID] = struct{}{}
	}
	return out
}

func hasID(set map[uuid.UUID]struct{}, id uuid.UUID) bool {
	_, ok := set[id]
	return ok
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func seedData(ctx context.Context, sqlDB *sql.DB, q *db.Queries) (seed, error) {
	var s seed

	publicID, err := seedUser(ctx, sqlDB, usernamePrefix+"public", false, true)
	if err != nil {
		return s, err
	}
	followedID, err := seedUser(ctx, sqlDB, usernamePrefix+"followed", true, true)
	if err != nil {
		return s, err
	}
	strangerID, err := seedUser(ctx, sqlDB, usernamePrefix+"stranger", true, true)
	if err != nil {
		return s, err
	}
	s.viewerID, s.viewerToken, err = seedUserWithToken(ctx, sqlDB, usernamePrefix+"viewer", false, true)
	if err != nil {
		return s, err
	}
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT INTO follows (follower_id, followee_id) VALUES ($1, $2)`,
		s.viewerID, followedID); err != nil {
		return s, fmt.Errorf("follow: %w", err)
	}

	mkVideo := func(userID uuid.UUID, label, status string, age time.Duration) (uuid.UUID, error) {
		id := uuid.New()
		_, err := sqlDB.ExecContext(ctx, `
			INSERT INTO videos (id, user_id, r2_key, title, description, status, thumbnail_key, hls_prefix, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW() - $9::interval)`,
			id, userID, "videos/"+id.String()+"/source.mp4", usernamePrefix+label,
			usernamePrefix+label+" #"+goTag, status,
			"thumbs/"+id.String()+".jpg", "hls/"+id.String(),
			fmt.Sprintf("%d seconds", int(age.Seconds())))
		return id, err
	}

	if s.vPublic, err = mkVideo(publicID, "public", "READY", 3*time.Second); err != nil {
		return s, err
	}
	if s.vFollowedPrivate, err = mkVideo(followedID, "followed", "READY", 2*time.Second); err != nil {
		return s, err
	}
	if s.vStrangerPrivate, err = mkVideo(strangerID, "stranger", "READY", time.Second); err != nil {
		return s, err
	}
	if s.vPending, err = mkVideo(publicID, "pending", "PENDING_UPLOAD", 0); err != nil {
		return s, err
	}
	if s.vTrendNew, err = mkVideo(publicID, "trend-new", "READY", 0); err != nil {
		return s, err
	}
	if s.vTrendOld, err = mkVideo(publicID, "trend-old", "READY", 25*time.Hour); err != nil {
		return s, err
	}

	link := func(tag string, videos ...uuid.UUID) error {
		row, err := q.UpsertHashtag(ctx, tag)
		if err != nil {
			return fmt.Errorf("upsert tag %q: %w", tag, err)
		}
		for _, videoID := range videos {
			if err := q.InsertVideoHashtag(ctx, db.InsertVideoHashtagParams{
				VideoID:   videoID,
				HashtagID: row.ID,
			}); err != nil {
				return fmt.Errorf("link %q to %s: %w", tag, videoID, err)
			}
		}
		return nil
	}

	if err := link(goTag, s.vPublic, s.vFollowedPrivate, s.vStrangerPrivate, s.vPending); err != nil {
		return s, err
	}
	if err := link(kopiTag, s.vPublic); err != nil {
		return s, err
	}
	if err := link(trendTag, s.vTrendNew, s.vTrendOld); err != nil {
		return s, err
	}
	if err := link(oldTag, s.vTrendOld); err != nil {
		return s, err
	}

	// 55 extra public videos for the pagination assertions.
	pageVideos, err := seedPageVideos(ctx, sqlDB, publicID)
	if err != nil {
		return s, err
	}
	if err := link(pageTag, pageVideos...); err != nil {
		return s, err
	}
	return s, nil
}

func seedPageVideos(ctx context.Context, sqlDB *sql.DB, userID uuid.UUID) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, 0, pageCount)
	for i := 1; i <= pageCount; i++ {
		id := uuid.New()
		if _, err := sqlDB.ExecContext(ctx, `
			INSERT INTO videos (id, user_id, r2_key, title, status, thumbnail_key, hls_prefix, created_at)
			VALUES ($1, $2, $3, $4, 'READY', $5, $6, NOW() - $7::interval)`,
			id, userID, "videos/"+id.String()+"/source.mp4",
			fmt.Sprintf("%spage-%02d", usernamePrefix, i),
			"thumbs/"+id.String()+".jpg", "hls/"+id.String(),
			fmt.Sprintf("%d seconds", i)); err != nil {
			return nil, fmt.Errorf("seed page video %d: %w", i, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func seedUser(ctx context.Context, sqlDB *sql.DB, username string, isPrivate, isActive bool) (uuid.UUID, error) {
	id, _, err := seedUserWithToken(ctx, sqlDB, username, isPrivate, isActive)
	return id, err
}

func seedUserWithToken(ctx context.Context, sqlDB *sql.DB, username string, isPrivate, isActive bool) (uuid.UUID, string, error) {
	id := uuid.New()
	zitadelID := "zitadel-" + id.String()
	_, err := sqlDB.ExecContext(ctx, `
		INSERT INTO users (id, zitadel_id, username, display_name, is_private, is_active)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		id, zitadelID, username, username, isPrivate, isActive)
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("seed user %q: %w", username, err)
	}
	return id, zitadelID, nil
}

func cleanupSeedData(ctx context.Context, sqlDB *sql.DB) error {
	if _, err := sqlDB.ExecContext(ctx,
		`DELETE FROM users WHERE username LIKE $1`, usernamePrefix+"%"); err != nil {
		return err
	}
	_, err := sqlDB.ExecContext(ctx,
		`DELETE FROM hashtags WHERE name LIKE 'smokehash%'`)
	return err
}
