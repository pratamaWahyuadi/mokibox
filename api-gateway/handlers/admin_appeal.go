package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

const (
	adminAppealReviewReasonMaxRunes = 500
	adminAppealListDefaultLimit     = 50
	adminAppealListMaxLimit         = 100
)

type banAppealRecordResponse struct {
	ID           uuid.UUID  `json:"id"`
	BanID        uuid.UUID  `json:"ban_id"`
	UserID       uuid.UUID  `json:"user_id"`
	Status       string     `json:"status"`
	Message      string     `json:"message"`
	ReviewReason string     `json:"review_reason"`
	ReviewedBy   *uuid.UUID `json:"reviewed_by"`
	ReviewedAt   *string    `json:"reviewed_at"`
	CreatedAt    string     `json:"created_at"`
}

func banAppealRecordFromDB(row db.BanAppeal) banAppealRecordResponse {
	resp := banAppealRecordResponse{
		ID:           row.ID,
		BanID:        row.BanID,
		UserID:       row.UserID,
		Status:       row.Status,
		Message:      row.Message,
		ReviewReason: row.ReviewReason,
		CreatedAt:    rfc3339(row.CreatedAt),
	}
	if row.ReviewedBy.Valid {
		v := row.ReviewedBy.UUID
		resp.ReviewedBy = &v
	}
	if row.ReviewedAt.Valid {
		v := rfc3339(row.ReviewedAt.Time)
		resp.ReviewedAt = &v
	}
	return resp
}

type adminBanAppealResponse struct {
	banAppealRecordResponse
	Username    string  `json:"username"`
	DisplayName *string `json:"display_name"`
}

func adminBanAppealFromDetail(row db.GetBanAppealByIDWithUserRow) adminBanAppealResponse {
	return adminBanAppealResponse{
		banAppealRecordResponse: banAppealRecordResponse{
			ID:           row.ID,
			BanID:        row.BanID,
			UserID:       row.UserID,
			Status:       row.Status,
			Message:      row.Message,
			ReviewReason: row.ReviewReason,
			ReviewedBy:   nullUUIDPtr(row.ReviewedBy),
			ReviewedAt:   nullTimeValue(row.ReviewedAt),
			CreatedAt:    rfc3339(row.CreatedAt),
		},
		Username:    row.Username,
		DisplayName: nullStringValue(row.DisplayName),
	}
}

func adminBanAppealFromList(row db.ListBanAppealsRow) adminBanAppealResponse {
	return adminBanAppealResponse{
		banAppealRecordResponse: banAppealRecordResponse{
			ID:           row.ID,
			BanID:        row.BanID,
			UserID:       row.UserID,
			Status:       row.Status,
			Message:      row.Message,
			ReviewReason: row.ReviewReason,
			ReviewedBy:   nullUUIDPtr(row.ReviewedBy),
			ReviewedAt:   nullTimeValue(row.ReviewedAt),
			CreatedAt:    rfc3339(row.CreatedAt),
		},
		Username:    row.Username,
		DisplayName: nullStringValue(row.DisplayName),
	}
}

func nullUUIDPtr(v uuid.NullUUID) *uuid.UUID {
	if !v.Valid {
		return nil
	}
	id := v.UUID
	return &id
}

func validBanAppealStatus(status string) bool {
	switch status {
	case "open", "accepted", "rejected", "closed", "superseded":
		return true
	}
	return false
}

// ListBanAppeals handles GET /api/admin/ban-appeals. It is unfiltered:
// every appeal status is visible, optionally narrowed with ?status=.
// Ordering is (created_at, id) descending with the shared opaque
// cursor, matching the rest of the list endpoints.
func (h *AdminHandler) ListBanAppeals(c echo.Context) error {
	if h.Queries == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "admin handler not configured"))
	}
	if _, err := adminFromContext(c); err != nil {
		return err
	}
	status := strings.TrimSpace(c.QueryParam("status"))
	if status != "" && !validBanAppealStatus(status) {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid status"))
	}
	limit := adminAppealListDefaultLimit
	if raw := c.QueryParam("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > adminAppealListMaxLimit {
			return shared.RespondError(c, shared.Wrap(shared.ErrValidation,
				fmt.Sprintf("limit must be between 1 and %d", adminAppealListMaxLimit)))
		}
		limit = n
	}
	cursorTime, cursorID, err := shared.DecodeCursor(c.QueryParam("cursor"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid cursor"))
	}
	params := db.ListBanAppealsParams{PageLimit: int32(limit + 1)}
	if status != "" {
		params.Status = sql.NullString{String: status, Valid: true}
	}
	if !cursorTime.IsZero() {
		params.CursorCreated = sql.NullTime{Time: cursorTime, Valid: true}
		params.CursorID = uuid.NullUUID{UUID: cursorID, Valid: true}
	}
	rows, err := h.Queries.ListBanAppeals(c.Request().Context(), params)
	if err != nil {
		slog.Error("admin list ban appeals failed", "err", err)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "list ban appeals"))
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]adminBanAppealResponse, 0, len(rows))
	for _, row := range rows {
		items = append(items, adminBanAppealFromList(row))
	}
	var next *string
	if hasMore && len(rows) > 0 {
		cursor := shared.EncodeCursor(rows[len(rows)-1].CreatedAt, rows[len(rows)-1].ID)
		next = &cursor
	}
	return shared.RespondList(c, items, next)
}

// GetBanAppeal handles GET /api/admin/ban-appeals/:id.
func (h *AdminHandler) GetBanAppeal(c echo.Context) error {
	if h.Queries == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "admin handler not configured"))
	}
	if _, err := adminFromContext(c); err != nil {
		return err
	}
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid appeal id"))
	}
	row, err := h.Queries.GetBanAppealByIDWithUser(c.Request().Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "appeal not found"))
		}
		slog.Error("admin get ban appeal failed", "err", err, "appeal_id", id)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load ban appeal"))
	}
	return shared.RespondOK(c, adminBanAppealFromDetail(row))
}

type adminReviewAppealRequest struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
}

// ReviewBanAppeal handles POST /api/admin/ban-appeals/:id/review.
// Accepting clears the user's ban period in the same transaction as
// the appeal update and audit row; rejecting keeps the ban in place.
// Only an open appeal can be reviewed; any other state is a 409.
func (h *AdminHandler) ReviewBanAppeal(c echo.Context) error {
	if h.Queries == nil || h.Run == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "admin handler not configured"))
	}
	admin, err := adminFromContext(c)
	if err != nil {
		return err
	}
	appealID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid appeal id"))
	}
	var req adminReviewAppealRequest
	if err := c.Bind(&req); err != nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "invalid JSON body"))
	}
	req.Action = strings.TrimSpace(req.Action)
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Action != "accept" && req.Action != "reject" {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "action must be accept or reject"))
	}
	if req.Reason == "" {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation, "reason is required"))
	}
	if len([]rune(req.Reason)) > adminAppealReviewReasonMaxRunes {
		return shared.RespondError(c, shared.Wrap(shared.ErrValidation,
			fmt.Sprintf("reason must be at most %d characters", adminAppealReviewReasonMaxRunes)))
	}

	ctx := c.Request().Context()
	appeal, err := h.Queries.GetBanAppealByID(ctx, appealID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return shared.RespondError(c, shared.Wrap(shared.ErrNotFound, "appeal not found"))
		}
		slog.Error("admin review appeal: load appeal", "err", err, "appeal_id", appealID, "admin_id", admin.ID)
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "load ban appeal"))
	}
	if appeal.Status != "open" {
		return shared.RespondError(c, shared.Wrap(shared.ErrAppealConflict, "appeal is not open"))
	}

	status := "rejected"
	auditAction := "appeal.reject"
	if req.Action == "accept" {
		status = "accepted"
		auditAction = "appeal.accept"
	}
	var updated db.BanAppeal
	err = h.Run.Run(ctx, func(q adminTxStore) error {
		row, err := q.ReviewBanAppeal(ctx, db.ReviewBanAppealParams{
			Status:       status,
			ReviewReason: req.Reason,
			ReviewedBy:   admin.ID,
			ID:           appealID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return shared.Wrap(shared.ErrAppealConflict, "appeal is not open")
			}
			slog.Error("admin review appeal: update", "err", err, "appeal_id", appealID, "admin_id", admin.ID)
			return shared.Wrap(shared.ErrInternal, "review ban appeal")
		}
		unbanned := false
		if req.Action == "accept" {
			if _, err := q.UnbanUser(ctx, row.UserID); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return shared.Wrap(shared.ErrNotFound, "user not found")
				}
				slog.Error("admin review appeal: unban user", "err", err, "appeal_id", appealID, "user_id", row.UserID)
				return shared.Wrap(shared.ErrInternal, "unban user")
			}
			unbanned = true
		}
		if err := insertAudit(ctx, q, admin.ID, auditAction, "ban_appeal", row.ID, map[string]any{
			"user_id":       row.UserID.String(),
			"ban_id":        row.BanID.String(),
			"review_reason": req.Reason,
			"unbanned":      unbanned,
		}); err != nil {
			return err
		}
		updated = row
		return nil
	})
	if err != nil {
		return shared.RespondError(c, err)
	}
	return shared.RespondOK(c, banAppealRecordFromDB(updated))
}
