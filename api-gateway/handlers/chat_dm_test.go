package handlers

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

const chatServer = "chat.example"

type fakeMatrix struct {
	ensured   []string
	rooms     int
	direct    [][3]string
	failStep  string
	roomIDOut string
}

func (f *fakeMatrix) ServerName() string { return chatServer }
func (f *fakeMatrix) UserID(lp string) string {
	return "@" + strings.ToLower(lp) + ":" + chatServer
}
func (f *fakeMatrix) EnsureUser(_ context.Context, lp string) error {
	if f.failStep == "ensure" {
		return errors.New("down")
	}
	f.ensured = append(f.ensured, lp)
	return nil
}
func (f *fakeMatrix) CreateDirectRoom(_ context.Context, _, _ string) (string, error) {
	if f.failStep == "create" {
		return "", errors.New("down")
	}
	f.rooms++
	return f.roomIDOut, nil
}
func (f *fakeMatrix) MarkDirect(_ context.Context, lp, peer, room string) error {
	if f.failStep == "direct" {
		return errors.New("down")
	}
	f.direct = append(f.direct, [3]string{lp, peer, room})
	return nil
}

type fakeChatStore struct {
	peer     db.User
	peerErr  error
	blocked  bool
	granted  bool
	users    []db.User
	listArgs []string
}

func (s *fakeChatStore) GetUserByID(context.Context, uuid.UUID) (db.User, error) {
	return s.peer, s.peerErr
}
func (s *fakeChatStore) IsChatBlockedEitherWay(context.Context, db.IsChatBlockedEitherWayParams) (bool, error) {
	return s.blocked, nil
}
func (s *fakeChatStore) HasActiveMarketplaceContactPair(context.Context, db.HasActiveMarketplaceContactPairParams) (bool, error) {
	return s.granted, nil
}
func (s *fakeChatStore) ListActiveUsersByZitadelIDs(_ context.Context, ids []string) ([]db.User, error) {
	s.listArgs = ids
	return s.users, nil
}

// fakeChatTx persists rows across runs so idempotency is observable.
type fakeChatTx struct {
	room     map[string]string
	inserts  int
	insertEr error
}

func pairKey(l, h uuid.UUID) string { return l.String() + ":" + h.String() }

func (t *fakeChatTx) LockChatDMPair(context.Context, string) error { return nil }
func (t *fakeChatTx) GetChatDMRoom(_ context.Context, a db.GetChatDMRoomParams) (string, error) {
	if r, ok := t.room[pairKey(a.UserLow, a.UserHigh)]; ok {
		return r, nil
	}
	return "", sql.ErrNoRows
}
func (t *fakeChatTx) InsertChatDMRoom(_ context.Context, a db.InsertChatDMRoomParams) error {
	if t.insertEr != nil {
		return t.insertEr
	}
	t.inserts++
	t.room[pairKey(a.UserLow, a.UserHigh)] = a.RoomID
	return nil
}

type fakeChatRunner struct{ tx *fakeChatTx }

func (r fakeChatRunner) Run(_ context.Context, fn func(chatDMTxStore) error) error { return fn(r.tx) }

var (
	chatCaller = db.User{ID: uuid.MustParse("22222222-2222-2222-2222-222222222222"), IsActive: true, Username: "caller", ZitadelID: "111"}
	chatPeer   = db.User{
		ID: uuid.MustParse("33333333-3333-3333-3333-333333333333"), IsActive: true, Username: "peer", ZitadelID: "222",
		DisplayName: sql.NullString{String: "Peer", Valid: true},
	}
)

type chatEnv struct {
	e      *echo.Echo
	store  *fakeChatStore
	tx     *fakeChatTx
	matrix *fakeMatrix
}

func newChatEnv() *chatEnv {
	env := &chatEnv{
		store:  &fakeChatStore{peer: chatPeer, users: []db.User{chatPeer}},
		tx:     &fakeChatTx{room: map[string]string{}},
		matrix: &fakeMatrix{roomIDOut: "!room:" + chatServer},
	}
	h := &ChatDMHandler{store: env.store, run: fakeChatRunner{tx: env.tx}, matrix: env.matrix, r2: &stubR2{}, cfg: &shared.APIConfig{}}
	e := echo.New()
	e.Use(middleware.Authenticate(middleware.AuthenticateConfig{
		Verifier: testVerifier{sub: "test-sub"},
		Queries:  testUserStore{user: chatCaller},
	}))
	e.POST("/api/chat/dm", h.StartDM)
	e.POST("/api/chat/resolve", h.ResolveUsers)
	env.e = e
	return env
}

func dmBody(extra string) string {
	return `{"user_id":"` + chatPeer.ID.String() + `"` + extra + `}`
}

func TestStartDM_CreatesThenIsIdempotent(t *testing.T) {
	env := newChatEnv()
	rec := doJSON(env.e, http.MethodPost, "/api/chat/dm", dmBody(""))
	if rec.Code != http.StatusCreated {
		t.Fatalf("first status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var first chatDMResponse
	decodeData(t, rec, &first)
	if !first.Created || first.RoomID != "!room:"+chatServer {
		t.Errorf("first = %+v", first)
	}
	if first.Peer.MatrixUserID != "@222:"+chatServer || first.Peer.Username != "peer" ||
		first.Peer.DisplayName == nil || *first.Peer.DisplayName != "Peer" {
		t.Errorf("peer = %+v", first.Peer)
	}
	if len(env.matrix.ensured) != 2 || len(env.matrix.direct) != 2 {
		t.Errorf("ensured=%v direct=%v", env.matrix.ensured, env.matrix.direct)
	}

	rec = doJSON(env.e, http.MethodPost, "/api/chat/dm", dmBody(""))
	if rec.Code != http.StatusOK {
		t.Fatalf("second status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var second chatDMResponse
	decodeData(t, rec, &second)
	if second.Created || second.RoomID != first.RoomID {
		t.Errorf("second = %+v, want same room, created=false", second)
	}
	if env.matrix.rooms != 1 || env.tx.inserts != 1 {
		t.Errorf("rooms=%d inserts=%d, want 1/1 (no duplicate room)", env.matrix.rooms, env.tx.inserts)
	}
}

func TestStartDM_OrderIndependent(t *testing.T) {
	low, high := orderedPair(chatCaller.ID, chatPeer.ID)
	low2, high2 := orderedPair(chatPeer.ID, chatCaller.ID)
	if low != low2 || high != high2 || low.String() >= high.String() {
		t.Errorf("pair order not canonical: %s %s", low, high)
	}
}

func TestStartDM_Errors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*chatEnv)
		body   string
		status int
		code   shared.ErrorCode
	}{
		{"bad json", nil, `{"user_id":`, 400, shared.CodeValidationError},
		{"unknown field", nil, dmBody(`,"x":1`), 400, shared.CodeValidationError},
		{"not a uuid", nil, `{"user_id":"abc"}`, 400, shared.CodeValidationError},
		{"bad listing uuid", nil, dmBody(`,"listing_id":"zzz"`), 400, shared.CodeValidationError},
		{"self", nil, `{"user_id":"` + chatCaller.ID.String() + `"}`, 400, shared.CodeChatSelf},
		{"unknown user", func(e *chatEnv) { e.store.peerErr = sql.ErrNoRows }, dmBody(""), 404, shared.CodeNotFound},
		{"inactive user", func(e *chatEnv) { e.store.peer.IsActive = false }, dmBody(""), 404, shared.CodeNotFound},
		{"blocked", func(e *chatEnv) { e.store.blocked = true }, dmBody(""), 404, shared.CodeNotFound},
		{"listing without grant", nil, dmBody(`,"listing_id":"` + uuid.NewString() + `"`), 404, shared.CodeNotFound},
		{"matrix ensure down", func(e *chatEnv) { e.matrix.failStep = "ensure" }, dmBody(""), 503, shared.CodeChatUnavailable},
		{"matrix create down", func(e *chatEnv) { e.matrix.failStep = "create" }, dmBody(""), 503, shared.CodeChatUnavailable},
		{"matrix m.direct down", func(e *chatEnv) { e.matrix.failStep = "direct" }, dmBody(""), 503, shared.CodeChatUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newChatEnv()
			if tc.mutate != nil {
				tc.mutate(env)
			}
			rec := doJSON(env.e, http.MethodPost, "/api/chat/dm", tc.body)
			assertErrCode(t, rec, tc.status, tc.code)
			if env.tx.inserts != 0 {
				t.Errorf("a failed request recorded a room")
			}
		})
	}
}

func TestStartDM_ListingGrantAllows(t *testing.T) {
	env := newChatEnv()
	env.store.granted = true
	rec := doJSON(env.e, http.MethodPost, "/api/chat/dm", dmBody(`,"listing_id":"`+uuid.NewString()+`"`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
}

func TestResolveUsers(t *testing.T) {
	env := newChatEnv()
	body := `{"matrix_user_ids":["@222:chat.example","@222:CHAT.example","@999:other.org","not-an-id","@:chat.example","@A B:chat.example"]}`
	rec := doJSON(env.e, http.MethodPost, "/api/chat/resolve", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var got chatResolveResponse
	decodeData(t, rec, &got)
	if len(got.Users) != 1 || got.Users[0].MatrixUserID != "@222:"+chatServer || got.Users[0].UserID != chatPeer.ID {
		t.Errorf("users = %+v", got.Users)
	}
	if len(env.store.listArgs) != 1 || env.store.listArgs[0] != "222" {
		t.Errorf("localparts queried = %v, want [222] (deduped, foreign/invalid dropped)", env.store.listArgs)
	}
}

func TestResolveUsers_OnlyForeignIDsNeverHitsDB(t *testing.T) {
	env := newChatEnv()
	rec := doJSON(env.e, http.MethodPost, "/api/chat/resolve", `{"matrix_user_ids":["@x:other.org"]}`)
	if rec.Code != http.StatusOK || env.store.listArgs != nil {
		t.Fatalf("status=%d args=%v", rec.Code, env.store.listArgs)
	}
	if !strings.Contains(rec.Body.String(), `"users":[]`) {
		t.Errorf("body = %s, want an empty users array", rec.Body.String())
	}
}

func TestResolveUsers_Validation(t *testing.T) {
	env := newChatEnv()
	assertErrCode(t, doJSON(env.e, http.MethodPost, "/api/chat/resolve", `{"matrix_user_ids":[]}`), 400, shared.CodeValidationError)
	ids := make([]string, 51)
	for i := range ids {
		ids[i] = `"@1:chat.example"`
	}
	assertErrCode(t, doJSON(env.e, http.MethodPost, "/api/chat/resolve", `{"matrix_user_ids":[`+strings.Join(ids, ",")+`]}`), 400, shared.CodeValidationError)
}
