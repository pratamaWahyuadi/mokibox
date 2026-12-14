package handlers

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

type chatIdentityStore interface {
	GetUserByID(context.Context, uuid.UUID) (db.User, error)
	IsFollowing(context.Context, db.IsFollowingParams) (bool, error)
}

type ChatIdentityHandler struct {
	Queries chatIdentityStore
}

type chatIdentityResponse struct {
	MatrixLocalpart string `json:"matrix_localpart"`
}

func NewChatIdentityHandler(queries chatIdentityStore) *ChatIdentityHandler {
	return &ChatIdentityHandler{Queries: queries}
}

// GetIdentity returns the Matrix localpart for an authenticated user's selected recipient.
func (h *ChatIdentityHandler) GetIdentity(c echo.Context) error {
	viewer, ok := middleware.UserFromContext(c)
	if !ok || viewer == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrUnauthorized, "no authenticated user"))
	}

	targetID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid user id"))
	}
	if targetID == viewer.ID {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "cannot start a chat with yourself"))
	}

	target, err := h.Queries.GetUserByID(c.Request().Context(), targetID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "user not found"))
		}
		slog.Error("get chat identity failed", "err", err, "user_id", targetID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load chat identity"))
	}
	if !target.IsActive {
		return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "user not found"))
	}
	if shared.BanActive(target.BannedAt, target.BannedUntil) {
		return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "user not found"))
	}
	if target.IsPrivate {
		following, err := h.Queries.IsFollowing(c.Request().Context(), db.IsFollowingParams{
			FollowerID: viewer.ID,
			FolloweeID: target.ID,
		})
		if err != nil {
			slog.Error("check chat identity visibility failed", "err", err, "user_id", targetID)
			return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "check chat identity visibility"))
		}
		if !following {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "user not found"))
		}
	}

	return shared.RespondOK(c, chatIdentityResponse{
		MatrixLocalpart: strings.ToLower(target.ZitadelID),
	})
}
