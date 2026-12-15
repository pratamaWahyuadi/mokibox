package shared

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testASToken = "as-token-0123456789abcdef0123456789"

func newTestMatrix(t *testing.T, h http.HandlerFunc) *MatrixClient {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	m, err := NewMatrixClient(srv.URL, testASToken, "chat.example")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestNewMatrixClientValidation(t *testing.T) {
	for _, tc := range []struct{ url, token, server string }{
		{"", testASToken, "x"},
		{"ftp://h", testASToken, "x"},
		{"http://h", "short", "x"},
		{"http://h", testASToken, " "},
	} {
		if _, err := NewMatrixClient(tc.url, tc.token, tc.server); err == nil {
			t.Errorf("NewMatrixClient(%+v) = nil error", tc)
		}
	}
}

func TestMatrixUserIDLowercases(t *testing.T) {
	m, _ := NewMatrixClient("http://h", testASToken, "chat.example")
	if got := m.UserID("AbC123"); got != "@abc123:chat.example" {
		t.Errorf("UserID = %q", got)
	}
}

func TestMatrixEnsureUser(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		wantErr bool
	}{
		{"created", 200, `{"user_id":"@u:chat.example"}`, false},
		{"already exists", 400, `{"errcode":"M_USER_IN_USE"}`, false},
		{"other failure", 500, `{"errcode":"M_UNKNOWN"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMatrix(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+testASToken {
					t.Errorf("missing AS token")
				}
				var in map[string]string
				_ = json.NewDecoder(r.Body).Decode(&in)
				if in["type"] != "m.login.application_service" || in["username"] != "u1" {
					t.Errorf("body = %v", in)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			if err := m.EnsureUser(context.Background(), "U1"); (err != nil) != tc.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestMatrixCreateDirectRoom(t *testing.T) {
	m := newTestMatrix(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("user_id"); got != "@alice:chat.example" {
			t.Errorf("impersonated user = %q", got)
		}
		var in struct {
			IsDirect bool     `json:"is_direct"`
			Preset   string   `json:"preset"`
			Invite   []string `json:"invite"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if !in.IsDirect || in.Preset != "trusted_private_chat" || len(in.Invite) != 1 || in.Invite[0] != "@bob:chat.example" {
			t.Errorf("createRoom body = %+v", in)
		}
		_, _ = w.Write([]byte(`{"room_id":"!r:chat.example"}`))
	})
	got, err := m.CreateDirectRoom(context.Background(), "Alice", "bob")
	if err != nil || got != "!r:chat.example" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestMatrixMarkDirectMergesAndIsIdempotent(t *testing.T) {
	var stored map[string][]string
	puts := 0
	m := newTestMatrix(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.EscapedPath(), "%40alice%3Achat.example") && !strings.Contains(r.URL.Path, "@alice:chat.example") {
			t.Errorf("path = %s", r.URL.Path)
		}
		switch r.Method {
		case http.MethodGet:
			if stored == nil {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"errcode":"M_NOT_FOUND"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(stored)
		case http.MethodPut:
			puts++
			stored = map[string][]string{}
			_ = json.NewDecoder(r.Body).Decode(&stored)
			_, _ = w.Write([]byte(`{}`))
		}
	})
	ctx := context.Background()
	if err := m.MarkDirect(ctx, "alice", "@bob:chat.example", "!one"); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkDirect(ctx, "alice", "@bob:chat.example", "!one"); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkDirect(ctx, "alice", "@carol:chat.example", "!two"); err != nil {
		t.Fatal(err)
	}
	if puts != 2 {
		t.Errorf("PUT count = %d, want 2 (repeat must not write)", puts)
	}
	if len(stored["@bob:chat.example"]) != 1 || len(stored["@carol:chat.example"]) != 1 {
		t.Errorf("stored = %v", stored)
	}
}
