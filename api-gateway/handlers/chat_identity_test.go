package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

type chatIdentityStoreStub struct {
	user      db.User
	err       error
	following bool
}

func (s chatIdentityStoreStub) GetUserByID(context.Context, uuid.UUID) (db.User, error) {
	return s.user, s.err
}

func (s chatIdentityStoreStub) IsFollowing(context.Context, db.IsFollowingParams) (bool, error) {
	return s.following, nil
}

func TestChatIdentityHandlerReturnsLowercaseMatrixLocalpart(t *testing.T) {
	viewerID := uuid.New()
	targetID := uuid.New()
	handler := NewChatIdentityHandler(chatIdentityStoreStub{
		user: db.User{
			ID:        targetID,
			ZitadelID: "AbC-123",
			IsActive:  true,
		},
	})

	recorder := httptest.NewRecorder()
	context := echo.New().NewContext(
		httptest.NewRequest(http.MethodGet, "/api/users/"+targetID.String()+"/chat-identity", nil),
		recorder,
	)
	context.SetParamNames("id")
	context.SetParamValues(targetID.String())
	context.Set("auth.currentUser", &db.User{ID: viewerID, IsActive: true})

	if err := handler.GetIdentity(context); err != nil {
		t.Fatalf("GetIdentity() error = %v", err)
	}
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", recorder.Code, http.StatusOK, recorder.Body.String())
	}

	var response struct {
		Data struct {
			MatrixLocalpart string `json:"matrix_localpart"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.Data.MatrixLocalpart != "abc-123" {
		t.Fatalf("matrix_localpart = %q, want %q", response.Data.MatrixLocalpart, "abc-123")
	}
}

func TestChatIdentityHandlerHidesInactiveUsers(t *testing.T) {
	viewerID := uuid.New()
	targetID := uuid.New()
	handler := NewChatIdentityHandler(chatIdentityStoreStub{
		user: db.User{
			ID:        targetID,
			ZitadelID: "abc-123",
			IsActive:  false,
		},
	})

	recorder := httptest.NewRecorder()
	context := echo.New().NewContext(
		httptest.NewRequest(http.MethodGet, "/api/users/"+targetID.String()+"/chat-identity", nil),
		recorder,
	)
	context.SetParamNames("id")
	context.SetParamValues(targetID.String())
	context.Set("auth.currentUser", &db.User{ID: viewerID, IsActive: true})

	if err := handler.GetIdentity(context); err != nil {
		t.Fatalf("GetIdentity() error = %v", err)
	}
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusNotFound)
	}
}

func TestChatIdentityHandlerHidesPrivateUsersFromNonFollowers(t *testing.T) {
	viewerID := uuid.New()
	targetID := uuid.New()
	handler := NewChatIdentityHandler(chatIdentityStoreStub{
		user: db.User{
			ID:        targetID,
			ZitadelID: "abc-123",
			IsActive:  true,
			IsPrivate: true,
		},
	})

	recorder := httptest.NewRecorder()
	context := echo.New().NewContext(
		httptest.NewRequest(http.MethodGet, "/api/users/"+targetID.String()+"/chat-identity", nil),
		recorder,
	)
	context.SetParamNames("id")
	context.SetParamValues(targetID.String())
	context.Set("auth.currentUser", &db.User{ID: viewerID, IsActive: true})

	if err := handler.GetIdentity(context); err != nil {
		t.Fatalf("GetIdentity() error = %v", err)
	}
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusNotFound)
	}
}
