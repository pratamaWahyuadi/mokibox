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
	"github.com/hibiken/asynq"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// ---------------------------------------------------------------------------
// Admin handler test doubles.
// ---------------------------------------------------------------------------

type adminReadFake struct {
	video           db.Video
	videoErr        error
	comment         db.GetCommentByIDRow
	commentErr      error
	user            db.GetUserProfileWithStatsRow
	userErr         error
	target          db.User
	targetErr       error
	videos          []db.ListVideosByUserForAdminRow
	videosErr       error
	lastListArg     db.ListVideosByUserForAdminParams
	appeal          db.BanAppeal
	appealErr       error
	appealDetail    db.GetBanAppealByIDWithUserRow
	appealDetailErr error
	appeals         []db.ListBanAppealsRow
	appealsErr      error
	lastAppealsArg  *db.ListBanAppealsParams
}

func (f *adminReadFake) GetVideoByID(context.Context, uuid.UUID) (db.Video, error) {
	if f.videoErr != nil {
		return db.Video{}, f.videoErr
	}
	return f.video, nil
}

func (f *adminReadFake) GetUserByID(context.Context, uuid.UUID) (db.User, error) {
	if f.targetErr != nil {
		return db.User{}, f.targetErr
	}
	return f.target, nil
}

func (f *adminReadFake) GetBanAppealByID(context.Context, uuid.UUID) (db.BanAppeal, error) {
	if f.appealErr != nil {
		return db.BanAppeal{}, f.appealErr
	}
	return f.appeal, nil
}

func (f *adminReadFake) GetBanAppealByIDWithUser(context.Context, uuid.UUID) (db.GetBanAppealByIDWithUserRow, error) {
	if f.appealDetailErr != nil {
		return db.GetBanAppealByIDWithUserRow{}, f.appealDetailErr
	}
	return f.appealDetail, nil
}

func (f *adminReadFake) ListBanAppeals(_ context.Context, arg db.ListBanAppealsParams) ([]db.ListBanAppealsRow, error) {
	f.lastAppealsArg = &arg
	if f.appealsErr != nil {
		return nil, f.appealsErr
	}
	return f.appeals, nil
}

func (f *adminReadFake) GetCommentByID(context.Context, uuid.UUID) (db.GetCommentByIDRow, error) {
	if f.commentErr != nil {
		return db.GetCommentByIDRow{}, f.commentErr
	}
	return f.comment, nil
}

func (f *adminReadFake) GetUserProfileWithStats(context.Context, db.GetUserProfileWithStatsParams) (db.GetUserProfileWithStatsRow, error) {
	if f.userErr != nil {
		return db.GetUserProfileWithStatsRow{}, f.userErr
	}
	return f.user, nil
}

func (f *adminReadFake) ListVideosByUserForAdmin(_ context.Context, arg db.ListVideosByUserForAdminParams) ([]db.ListVideosByUserForAdminRow, error) {
	f.lastListArg = arg
	if f.videosErr != nil {
		return nil, f.videosErr
	}
	return f.videos, nil
}

type adminTxFake struct {
	markDeletedFn  func(ctx context.Context, arg db.MarkVideoDeletedParams) (db.Video, error)
	countFn        func(ctx context.Context, id uuid.UUID) (int32, error)
	deleteFn       func(ctx context.Context, id uuid.UUID) error
	decrementFn    func(ctx context.Context, arg db.DecrementCommentsCountByParams) error
	banFn          func(ctx context.Context, arg db.BanUserParams) (db.User, error)
	unbanFn        func(ctx context.Context, id uuid.UUID) (db.User, error)
	supersedeFn    func(ctx context.Context, userID uuid.UUID) error
	closeAppealsFn func(ctx context.Context, banID uuid.UUID) error
	reviewAppealFn func(ctx context.Context, arg db.ReviewBanAppealParams) (db.BanAppeal, error)
	auditFn        func(ctx context.Context, arg db.InsertAdminAuditParams) (db.AdminAuditLog, error)

	markDeletedArgs  *db.MarkVideoDeletedParams
	deletedComment   *uuid.UUID
	decrementArgs    *db.DecrementCommentsCountByParams
	banArgs          *db.BanUserParams
	unbanArgs        *uuid.UUID
	supersededFor    []uuid.UUID
	closedBans       []uuid.UUID
	reviewAppealArgs *db.ReviewBanAppealParams
	audits           []db.InsertAdminAuditParams
}

func (f *adminTxFake) MarkVideoDeleted(ctx context.Context, arg db.MarkVideoDeletedParams) (db.Video, error) {
	f.markDeletedArgs = &arg
	if f.markDeletedFn != nil {
		return f.markDeletedFn(ctx, arg)
	}
	return db.Video{ID: arg.ID, UserID: arg.UserID, Status: "DELETED"}, nil
}

func (f *adminTxFake) CountCommentSubtree(ctx context.Context, id uuid.UUID) (int32, error) {
	if f.countFn != nil {
		return f.countFn(ctx, id)
	}
	return 1, nil
}

func (f *adminTxFake) DeleteCommentByID(ctx context.Context, id uuid.UUID) error {
	f.deletedComment = &id
	if f.deleteFn != nil {
		return f.deleteFn(ctx, id)
	}
	return nil
}

func (f *adminTxFake) DecrementCommentsCountBy(ctx context.Context, arg db.DecrementCommentsCountByParams) error {
	f.decrementArgs = &arg
	if f.decrementFn != nil {
		return f.decrementFn(ctx, arg)
	}
	return nil
}

func (f *adminTxFake) InsertAdminAudit(ctx context.Context, arg db.InsertAdminAuditParams) (db.AdminAuditLog, error) {
	f.audits = append(f.audits, arg)
	if f.auditFn != nil {
		return f.auditFn(ctx, arg)
	}
	return db.AdminAuditLog{}, nil
}

func (f *adminTxFake) BanUser(ctx context.Context, arg db.BanUserParams) (db.User, error) {
	f.banArgs = &arg
	if f.banFn != nil {
		return f.banFn(ctx, arg)
	}
	now := time.Now().UTC()
	row := db.User{
		ID:          arg.ID,
		Username:    "target",
		Role:        "user",
		IsActive:    true,
		BannedAt:    sql.NullTime{Time: now, Valid: true},
		BanReason:   arg.Reason,
		BanID:       uuid.NullUUID{UUID: arg.BanID, Valid: true},
		BannedUntil: sql.NullTime{},
	}
	if arg.DurationHours.Valid {
		row.BannedUntil = sql.NullTime{
			Time:  now.Add(time.Duration(arg.DurationHours.Int32) * time.Hour),
			Valid: true,
		}
	}
	return row, nil
}

func (f *adminTxFake) UnbanUser(ctx context.Context, id uuid.UUID) (db.User, error) {
	f.unbanArgs = &id
	if f.unbanFn != nil {
		return f.unbanFn(ctx, id)
	}
	return db.User{ID: id, Username: "target", Role: "user", IsActive: true}, nil
}

func (f *adminTxFake) SupersedeOpenBanAppealsForUser(ctx context.Context, userID uuid.UUID) error {
	f.supersededFor = append(f.supersededFor, userID)
	if f.supersedeFn != nil {
		return f.supersedeFn(ctx, userID)
	}
	return nil
}

func (f *adminTxFake) CloseOpenBanAppealsForBan(ctx context.Context, banID uuid.UUID) error {
	f.closedBans = append(f.closedBans, banID)
	if f.closeAppealsFn != nil {
		return f.closeAppealsFn(ctx, banID)
	}
	return nil
}

func (f *adminTxFake) ReviewBanAppeal(ctx context.Context, arg db.ReviewBanAppealParams) (db.BanAppeal, error) {
	f.reviewAppealArgs = &arg
	if f.reviewAppealFn != nil {
		return f.reviewAppealFn(ctx, arg)
	}
	now := time.Now().UTC()
	return db.BanAppeal{
		ID:           arg.ID,
		Status:       arg.Status,
		ReviewReason: arg.ReviewReason,
		ReviewedBy:   uuid.NullUUID{UUID: arg.ReviewedBy, Valid: true},
		ReviewedAt:   sql.NullTime{Time: now, Valid: true},
		CreatedAt:    now,
	}, nil
}

type adminRunnerFake struct{ tx *adminTxFake }

func (r adminRunnerFake) Run(ctx context.Context, fn func(adminTxStore) error) error {
	return fn(r.tx)
}

type adminQueueFake struct {
	cleanup []shared.CleanupVideoPayload
}

type adminLiveFake struct {
	calls []uuid.UUID
	err   error
}

func (f *adminLiveFake) StopStreamsForHost(_ context.Context, hostUserID uuid.UUID) error {
	f.calls = append(f.calls, hostUserID)
	return f.err
}

type adminChatFake struct {
	calls []string
	err   error
}

func (f *adminChatFake) Disconnect(_ context.Context, userID string) error {
	f.calls = append(f.calls, userID)
	return f.err
}

func (q *adminQueueFake) EnqueueTranscode(shared.TranscodeVideoPayload) (*asynq.TaskInfo, error) {
	return nil, nil
}

func (q *adminQueueFake) EnqueueCleanupObjects(shared.CleanupObjectsPayload) (*asynq.TaskInfo, error) {
	return nil, nil
}

func (q *adminQueueFake) EnqueueCleanupVideo(payload shared.CleanupVideoPayload, _ time.Duration) (*asynq.TaskInfo, error) {
	q.cleanup = append(q.cleanup, payload)
	return nil, nil
}

func adminUser() db.User {
	return db.User{ID: uuid.New(), Username: "admin", Role: "admin", IsActive: true}
}

func newAdminTestEcho(user db.User, method, path string, handler echo.HandlerFunc, withAdmin bool) *echo.Echo {
	e := echo.New()
	e.Use(middleware.Authenticate(middleware.AuthenticateConfig{
		Verifier: testVerifier{sub: "test-sub"},
		Queries:  testUserStore{user: user},
	}))
	if withAdmin {
		e.Add(method, path, handler, middleware.RequireAdmin())
	} else {
		e.Add(method, path, handler)
	}
	return e
}

// ---------------------------------------------------------------------------
// Tests.
// ---------------------------------------------------------------------------

func TestAdminEndpointsRejectNonAdmin(t *testing.T) {
	viewer := db.User{ID: uuid.New(), Username: "viewer", Role: "user", IsActive: true}
	h := newAdminHandlerForTest(&adminReadFake{}, adminRunnerFake{tx: &adminTxFake{}}, &adminQueueFake{})
	e := newAdminTestEcho(viewer, http.MethodDelete, "/api/admin/videos/:id", h.DeleteVideo, true)

	req := httptest.NewRequest(http.MethodDelete, "/api/admin/videos/"+uuid.NewString(), nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
}

func TestAdminDeleteVideoTombstonesAuditsAndEnqueuesCleanup(t *testing.T) {
	admin := adminUser()
	ownerID := uuid.New()
	videoID := uuid.New()
	store := &adminReadFake{video: db.Video{ID: videoID, UserID: ownerID, Status: "READY"}}
	tx := &adminTxFake{}
	queue := &adminQueueFake{}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: tx}, queue)
	e := newAdminTestEcho(admin, http.MethodDelete, "/api/admin/videos/:id", h.DeleteVideo, true)

	req := httptest.NewRequest(http.MethodDelete, "/api/admin/videos/"+videoID.String(), nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}
	if tx.markDeletedArgs == nil || tx.markDeletedArgs.ID != videoID || tx.markDeletedArgs.UserID != ownerID {
		t.Fatalf("MarkVideoDeleted args = %+v, want id=%s owner=%s", tx.markDeletedArgs, videoID, ownerID)
	}
	if len(tx.audits) != 1 || tx.audits[0].Action != "video.delete" {
		t.Fatalf("audits = %+v, want one video.delete", tx.audits)
	}
	if len(queue.cleanup) != 1 || queue.cleanup[0].VideoID != videoID.String() {
		t.Fatalf("cleanup payloads = %+v, want video %s", queue.cleanup, videoID)
	}
}

func TestAdminDeleteVideoAlreadyDeletedIsIdempotent(t *testing.T) {
	admin := adminUser()
	videoID := uuid.New()
	store := &adminReadFake{video: db.Video{ID: videoID, UserID: uuid.New(), Status: "DELETED"}}
	tx := &adminTxFake{}
	queue := &adminQueueFake{}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: tx}, queue)
	e := newAdminTestEcho(admin, http.MethodDelete, "/api/admin/videos/:id", h.DeleteVideo, true)

	req := httptest.NewRequest(http.MethodDelete, "/api/admin/videos/"+videoID.String(), nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if tx.markDeletedArgs != nil {
		t.Fatalf("MarkVideoDeleted must not run for an already-deleted video")
	}
	if len(queue.cleanup) != 0 {
		t.Fatalf("cleanup must not be re-enqueued, got %+v", queue.cleanup)
	}
}

func TestAdminDeleteCommentDecrementsSubtreeAndAudits(t *testing.T) {
	admin := adminUser()
	commentID := uuid.New()
	videoID := uuid.New()
	authorID := uuid.New()
	store := &adminReadFake{comment: db.GetCommentByIDRow{
		ID: commentID, VideoID: videoID, UserID: authorID, Content: "spam",
	}}
	tx := &adminTxFake{countFn: func(context.Context, uuid.UUID) (int32, error) { return 3, nil }}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: tx}, &adminQueueFake{})
	e := newAdminTestEcho(admin, http.MethodDelete, "/api/admin/comments/:id", h.DeleteComment, true)

	req := httptest.NewRequest(http.MethodDelete, "/api/admin/comments/"+commentID.String(), nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}
	if tx.deletedComment == nil || *tx.deletedComment != commentID {
		t.Fatalf("DeleteCommentByID called with %v, want %s", tx.deletedComment, commentID)
	}
	if tx.decrementArgs == nil || tx.decrementArgs.ID != videoID || tx.decrementArgs.CommentsCount != 3 {
		t.Fatalf("DecrementCommentsCountBy args = %+v, want video=%s count=3", tx.decrementArgs, videoID)
	}
	if len(tx.audits) != 1 || tx.audits[0].Action != "comment.delete" {
		t.Fatalf("audits = %+v, want one comment.delete", tx.audits)
	}
	var meta map[string]any
	if err := json.Unmarshal(tx.audits[0].Metadata, &meta); err != nil {
		t.Fatalf("audit metadata is not JSON: %v", err)
	}
	if meta["subtree_size"].(float64) != 3 {
		t.Fatalf("audit subtree_size = %v, want 3", meta["subtree_size"])
	}
}

func TestAdminGetUserReturnsTombstonedRowAndRole(t *testing.T) {
	admin := adminUser()
	targetID := uuid.New()
	deletedAt := time.Now().Add(-time.Hour)
	store := &adminReadFake{user: db.GetUserProfileWithStatsRow{
		ID: targetID, ZitadelID: "zitadel-1", Username: "gone",
		IsActive: false, Role: "user", DeletedAt: sql.NullTime{Time: deletedAt, Valid: true},
		CreatedAt: time.Now(), FollowerCount: 2, FollowingCount: 4,
	}}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: &adminTxFake{}}, &adminQueueFake{})
	e := newAdminTestEcho(admin, http.MethodGet, "/api/admin/users/:id", h.GetUser, true)

	req := httptest.NewRequest(http.MethodGet, "/api/admin/users/"+targetID.String(), nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data AdminUserProfileResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Data.IsActive || env.Data.Role != "user" || env.Data.DeletedAt == nil {
		t.Fatalf("unexpected admin user payload: %+v", env.Data)
	}
	if env.Data.FollowerCount != 2 || env.Data.FollowingCount != 4 {
		t.Fatalf("counts = %d/%d, want 2/4", env.Data.FollowerCount, env.Data.FollowingCount)
	}
}

func TestAdminGetUserVideosIncludesDeletedRows(t *testing.T) {
	admin := adminUser()
	targetID := uuid.New()
	deletedAt := time.Now().Add(-time.Hour)
	store := &adminReadFake{
		user: db.GetUserProfileWithStatsRow{ID: targetID, Username: "target", Role: "user", IsActive: true},
		videos: []db.ListVideosByUserForAdminRow{{
			ID: uuid.New(), UserID: targetID, Status: "DELETED",
			DeletedAt: sql.NullTime{Time: deletedAt, Valid: true}, CreatedAt: time.Now(),
		}},
	}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: &adminTxFake{}}, &adminQueueFake{})
	e := newAdminTestEcho(admin, http.MethodGet, "/api/admin/users/:id/videos", h.GetUserVideos, true)

	req := httptest.NewRequest(http.MethodGet, "/api/admin/users/"+targetID.String()+"/videos", nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data []AdminUserVideoItem `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(env.Data) != 1 || env.Data[0].Status != "DELETED" || env.Data[0].DeletedAt == nil {
		t.Fatalf("deleted row missing from admin list: %+v", env.Data)
	}
	if store.lastListArg.UserID != targetID {
		t.Fatalf("query user = %s, want %s", store.lastListArg.UserID, targetID)
	}
}

func TestAdminGetVideoAndCommentAreUnfiltered(t *testing.T) {
	admin := adminUser()
	videoID := uuid.New()
	commentID := uuid.New()
	store := &adminReadFake{
		video: db.Video{ID: videoID, UserID: uuid.New(), Status: "FAILED", R2Key: "videos/a.mp4"},
		comment: db.GetCommentByIDRow{
			ID: commentID, VideoID: videoID, UserID: uuid.New(), Content: "x",
			Username: "author", DisplayName: sql.NullString{String: "Author", Valid: true},
		},
	}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: &adminTxFake{}}, &adminQueueFake{})

	e := newAdminTestEcho(admin, http.MethodGet, "/api/admin/videos/:id", h.GetVideo, true)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/videos/"+videoID.String(), nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("video status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var videoEnv struct {
		Data AdminVideoDetailResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &videoEnv); err != nil {
		t.Fatalf("decode video: %v", err)
	}
	if videoEnv.Data.Status != "FAILED" || videoEnv.Data.R2Key != "videos/a.mp4" {
		t.Fatalf("unexpected video payload: %+v", videoEnv.Data)
	}

	e = newAdminTestEcho(admin, http.MethodGet, "/api/admin/comments/:id", h.GetComment, true)
	req = httptest.NewRequest(http.MethodGet, "/api/admin/comments/"+commentID.String(), nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("comment status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var commentEnv struct {
		Data AdminCommentDetailResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &commentEnv); err != nil {
		t.Fatalf("decode comment: %v", err)
	}
	if commentEnv.Data.Username != "author" {
		t.Fatalf("unexpected comment payload: %+v", commentEnv.Data)
	}
}

// panicAccountRunner ensures the self-delete guard rejects an admin
// before any cascade dependency is touched.
type panicAccountRunner struct{}

func (panicAccountRunner) Run(context.Context, func(accountTxStore) error) error {
	panic("admin self-delete must not enter the account deletion transaction")
}

func TestAdminCannotDeleteOwnAccountViaAPI(t *testing.T) {
	admin := adminUser()
	h := &AccountHandler{Run: panicAccountRunner{}, Queue: &adminQueueFake{}}
	e := newAdminTestEcho(admin, http.MethodDelete, "/api/users/me", h.DeleteMe, false)

	req := httptest.NewRequest(http.MethodDelete, "/api/users/me", nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("admin self-delete status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
}

func TestAdminBanUserAppliesPeriodSideEffectsAndAudit(t *testing.T) {
	admin := adminUser()
	targetID := uuid.New()
	store := &adminReadFake{target: db.User{ID: targetID, Username: "target", Role: "user", IsActive: true}}
	tx := &adminTxFake{}
	live := &adminLiveFake{}
	chat := &adminChatFake{}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: tx}, &adminQueueFake{})
	h.Live = live
	h.Chat = chat
	e := newAdminTestEcho(admin, http.MethodPost, "/api/admin/users/:id/ban", h.BanUser, true)

	body := `{"reason":"spam","duration_hours":24}`
	req := httptest.NewRequest(http.MethodPost, "/api/admin/users/"+targetID.String()+"/ban", strings.NewReader(body))
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data adminBanResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Data.UserID != targetID || env.Data.Reason != "spam" {
		t.Fatalf("unexpected ban response: %+v", env.Data)
	}
	if env.Data.BannedUntil == nil {
		t.Fatal("timed ban must carry banned_until")
	}
	if len(env.Data.Warnings) != 0 {
		t.Fatalf("warnings = %v, want empty", env.Data.Warnings)
	}
	if tx.banArgs == nil || tx.banArgs.ID != targetID || tx.banArgs.Reason != "spam" ||
		!tx.banArgs.DurationHours.Valid || tx.banArgs.DurationHours.Int32 != 24 {
		t.Fatalf("BanUser args = %+v", tx.banArgs)
	}
	if tx.banArgs.BanID != env.Data.BanID {
		t.Fatalf("ban id response=%s args=%s", env.Data.BanID, tx.banArgs.BanID)
	}
	if len(tx.audits) != 1 || tx.audits[0].Action != "user.ban" {
		t.Fatalf("audits = %+v, want one user.ban", tx.audits)
	}
	if len(live.calls) != 1 || live.calls[0] != targetID {
		t.Fatalf("live stop calls = %v, want %s", live.calls, targetID)
	}
	if len(chat.calls) != 1 || chat.calls[0] != targetID.String() {
		t.Fatalf("chat disconnect calls = %v, want %s", chat.calls, targetID)
	}
	if len(tx.supersededFor) != 1 || tx.supersededFor[0] != targetID {
		t.Fatalf("superseded appeals = %v, want %s", tx.supersededFor, targetID)
	}
}

func TestAdminBanUserWarningsDoNotUndoCommittedBan(t *testing.T) {
	admin := adminUser()
	targetID := uuid.New()
	store := &adminReadFake{target: db.User{ID: targetID, Username: "target", Role: "user", IsActive: true}}
	tx := &adminTxFake{}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: tx}, &adminQueueFake{})
	h.Live = &adminLiveFake{err: errors.New("mediamtx down")}
	h.Chat = &adminChatFake{err: errors.New("centrifugo down")}
	e := newAdminTestEcho(admin, http.MethodPost, "/api/admin/users/:id/ban", h.BanUser, true)

	req := httptest.NewRequest(http.MethodPost, "/api/admin/users/"+targetID.String()+"/ban", strings.NewReader(`{"reason":"abuse"}`))
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data adminBanResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Data.BannedUntil != nil {
		t.Fatalf("permanent ban must have null banned_until, got %v", env.Data.BannedUntil)
	}
	if len(env.Data.Warnings) != 2 {
		t.Fatalf("warnings = %v, want both side-effect warnings", env.Data.Warnings)
	}
	if tx.banArgs == nil || tx.banArgs.DurationHours.Valid {
		t.Fatalf("permanent BanUser args = %+v", tx.banArgs)
	}
}

func TestAdminBanAdminAndInvalidDurationRejected(t *testing.T) {
	admin := adminUser()
	store := &adminReadFake{target: admin}
	tx := &adminTxFake{}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: tx}, &adminQueueFake{})
	e := newAdminTestEcho(admin, http.MethodPost, "/api/admin/users/:id/ban", h.BanUser, true)

	req := httptest.NewRequest(http.MethodPost, "/api/admin/users/"+admin.ID.String()+"/ban", strings.NewReader(`{"reason":"nope"}`))
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("admin self-ban status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if tx.banArgs != nil {
		t.Fatal("forbidden ban must not enter the transaction")
	}

	targetID := uuid.New()
	store.target = db.User{ID: targetID, Username: "target", Role: "user", IsActive: true}
	req = httptest.NewRequest(http.MethodPost, "/api/admin/users/"+targetID.String()+"/ban", strings.NewReader(`{"reason":"x","duration_hours":0}`))
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("zero duration status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	if tx.banArgs != nil {
		t.Fatal("invalid request must not enter the transaction")
	}
}

func TestAdminUnbanClearsPeriodAndAudits(t *testing.T) {
	admin := adminUser()
	targetID := uuid.New()
	oldBanID := uuid.New()
	until := time.Now().Add(24 * time.Hour)
	store := &adminReadFake{target: db.User{
		ID: targetID, Username: "target", Role: "user", IsActive: true,
		BannedAt:    sql.NullTime{Time: time.Now().Add(-time.Hour), Valid: true},
		BannedUntil: sql.NullTime{Time: until, Valid: true},
		BanReason:   "spam",
		BanID:       uuid.NullUUID{UUID: oldBanID, Valid: true},
	}}
	tx := &adminTxFake{}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: tx}, &adminQueueFake{})
	e := newAdminTestEcho(admin, http.MethodDelete, "/api/admin/users/:id/ban", h.UnbanUser, true)

	req := httptest.NewRequest(http.MethodDelete, "/api/admin/users/"+targetID.String()+"/ban", nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}
	if tx.unbanArgs == nil || *tx.unbanArgs != targetID {
		t.Fatalf("UnbanUser call = %v, want %s", tx.unbanArgs, targetID)
	}
	if len(tx.audits) != 1 || tx.audits[0].Action != "user.unban" {
		t.Fatalf("audits = %+v, want one user.unban", tx.audits)
	}
	if len(tx.closedBans) != 1 || tx.closedBans[0] != oldBanID {
		t.Fatalf("closed appeals for ban = %v, want %s", tx.closedBans, oldBanID)
	}
	var meta map[string]any
	if err := json.Unmarshal(tx.audits[0].Metadata, &meta); err != nil {
		t.Fatalf("audit metadata: %v", err)
	}
	if meta["old_ban_id"] != oldBanID.String() || meta["old_reason"] != "spam" {
		t.Fatalf("audit metadata = %v", meta)
	}
}

func TestAdminUnbanCleanAccountIsNoop(t *testing.T) {
	admin := adminUser()
	targetID := uuid.New()
	store := &adminReadFake{target: db.User{ID: targetID, Username: "target", Role: "user", IsActive: true}}
	tx := &adminTxFake{}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: tx}, &adminQueueFake{})
	e := newAdminTestEcho(admin, http.MethodDelete, "/api/admin/users/:id/ban", h.UnbanUser, true)

	req := httptest.NewRequest(http.MethodDelete, "/api/admin/users/"+targetID.String()+"/ban", nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}
	if tx.unbanArgs != nil || len(tx.audits) != 0 {
		t.Fatalf("clean account must not write: unban=%v audits=%+v", tx.unbanArgs, tx.audits)
	}
}

func TestAdminListBanAppealsFiltersAndPaginates(t *testing.T) {
	admin := adminUser()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	store := &adminReadFake{appeals: []db.ListBanAppealsRow{
		{
			ID: uuid.New(), BanID: uuid.New(), UserID: uuid.New(),
			Message: "please", Status: "open", CreatedAt: now, Username: "alice",
		},
		{
			ID: uuid.New(), BanID: uuid.New(), UserID: uuid.New(),
			Message: "second", Status: "open", CreatedAt: now.Add(-time.Minute), Username: "bob",
		},
	}}
	tx := &adminTxFake{}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: tx}, &adminQueueFake{})
	e := newAdminTestEcho(admin, http.MethodGet, "/api/admin/ban-appeals", h.ListBanAppeals, true)

	req := httptest.NewRequest(http.MethodGet, "/api/admin/ban-appeals?status=open&limit=1", nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if store.lastAppealsArg == nil || !store.lastAppealsArg.Status.Valid ||
		store.lastAppealsArg.Status.String != "open" || store.lastAppealsArg.PageLimit != 2 {
		t.Fatalf("ListBanAppeals args = %+v", store.lastAppealsArg)
	}
	var env struct {
		Data       []adminBanAppealResponse `json:"data"`
		Pagination struct {
			NextCursor *string `json:"next_cursor"`
		} `json:"pagination"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(env.Data) != 1 || env.Data[0].Username != "alice" {
		t.Fatalf("items = %+v", env.Data)
	}
	if env.Pagination.NextCursor == nil || *env.Pagination.NextCursor == "" {
		t.Fatal("expected next_cursor when page is full")
	}

	// An unknown status is rejected before hitting the store.
	req = httptest.NewRequest(http.MethodGet, "/api/admin/ban-appeals?status=bogus", nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
}

func TestAdminGetBanAppealDetail(t *testing.T) {
	admin := adminUser()
	appealID := uuid.New()
	banID := uuid.New()
	userID := uuid.New()
	store := &adminReadFake{appealDetail: db.GetBanAppealByIDWithUserRow{
		ID: appealID, BanID: banID, UserID: userID, Message: "please",
		Status: "open", Username: "alice", CreatedAt: time.Now(),
	}}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: &adminTxFake{}}, &adminQueueFake{})
	e := newAdminTestEcho(admin, http.MethodGet, "/api/admin/ban-appeals/:id", h.GetBanAppeal, true)

	req := httptest.NewRequest(http.MethodGet, "/api/admin/ban-appeals/"+appealID.String(), nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data adminBanAppealResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Data.ID != appealID || env.Data.Username != "alice" || env.Data.Status != "open" {
		t.Fatalf("detail = %+v", env.Data)
	}

	store.appealDetailErr = sql.ErrNoRows
	req = httptest.NewRequest(http.MethodGet, "/api/admin/ban-appeals/"+appealID.String(), nil)
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing appeal = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
}

func TestAdminReviewBanAppealAcceptAndReject(t *testing.T) {
	admin := adminUser()
	appealID := uuid.New()
	banID := uuid.New()
	userID := uuid.New()
	now := time.Now().UTC()
	store := &adminReadFake{appeal: db.BanAppeal{
		ID: appealID, BanID: banID, UserID: userID, Message: "please",
		Status: "open", CreatedAt: now,
	}}
	tx := &adminTxFake{
		reviewAppealFn: func(ctx context.Context, arg db.ReviewBanAppealParams) (db.BanAppeal, error) {
			return db.BanAppeal{
				ID: appealID, BanID: banID, UserID: userID, Message: "please",
				Status: arg.Status, ReviewReason: arg.ReviewReason,
				ReviewedBy: uuid.NullUUID{UUID: arg.ReviewedBy, Valid: true},
				ReviewedAt: sql.NullTime{Time: now, Valid: true},
				CreatedAt:  now,
			}, nil
		},
	}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: tx}, &adminQueueFake{})
	e := newAdminTestEcho(admin, http.MethodPost, "/api/admin/ban-appeals/:id/review", h.ReviewBanAppeal, true)

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/ban-appeals/"+appealID.String()+"/review", strings.NewReader(body))
		req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	rec := post(`{"action":"accept","reason":"evidence insufficient"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("accept status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data banAppealRecordResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Data.Status != "accepted" || env.Data.ReviewReason != "evidence insufficient" || env.Data.ReviewedAt == nil {
		t.Fatalf("accept result = %+v", env.Data)
	}
	if tx.unbanArgs == nil || *tx.unbanArgs != userID {
		t.Fatalf("accept must unban user: %v", tx.unbanArgs)
	}
	if len(tx.audits) != 1 || tx.audits[0].Action != "appeal.accept" ||
		tx.audits[0].TargetType.String != "ban_appeal" || tx.audits[0].TargetID.UUID != appealID {
		t.Fatalf("audits = %+v", tx.audits)
	}

	tx.unbanArgs = nil
	tx.audits = nil
	rec = post(`{"action":"reject","reason":"still spam"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("reject status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if tx.unbanArgs != nil {
		t.Fatal("reject must not unban the user")
	}
	if len(tx.audits) != 1 || tx.audits[0].Action != "appeal.reject" {
		t.Fatalf("reject audits = %+v", tx.audits)
	}

	// Invalid action never enters the transaction.
	tx.audits = nil
	rec = post(`{"action":"maybe","reason":"x"}`)
	if rec.Code != http.StatusBadRequest || len(tx.audits) != 0 {
		t.Fatalf("invalid action = %d audits=%+v body=%s", rec.Code, tx.audits, rec.Body.String())
	}
}

func TestAdminReviewBanAppealNonOpenIsConflict(t *testing.T) {
	admin := adminUser()
	appealID := uuid.New()
	store := &adminReadFake{appeal: db.BanAppeal{
		ID: appealID, BanID: uuid.New(), UserID: uuid.New(),
		Status: "closed", CreatedAt: time.Now(),
	}}
	tx := &adminTxFake{}
	h := newAdminHandlerForTest(store, adminRunnerFake{tx: tx}, &adminQueueFake{})
	e := newAdminTestEcho(admin, http.MethodPost, "/api/admin/ban-appeals/:id/review", h.ReviewBanAppeal, true)

	req := httptest.NewRequest(http.MethodPost, "/api/admin/ban-appeals/"+appealID.String()+"/review",
		strings.NewReader(`{"action":"accept","reason":"ok"}`))
	req.Header.Set(echo.HeaderAuthorization, "Bearer test-token")
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}
	if tx.reviewAppealArgs != nil {
		t.Fatal("non-open appeal must not enter the transaction")
	}
}
