// Package handlers - video_object.go builds the on-the-wire
// VideoObject shape required by planning/04_api_contracts.md
// section 2 ("VideoObject"). The mapper is shared by the
// feed, video-detail, and (future) social handlers so the
// wire format stays identical regardless of which endpoint
// produced the row.
//
// Every URL on the wire is a presigned/short-lived one:
//   - thumbnail_url: R2 PresignGet(thumbnail_key) with
//     MediaTokenTTL so a feed view can show the thumbnail
//     for the same window as the playlist.
//   - hls_playlist_url: API_BASE_URL/api/videos/<id>/playlist.m3u8?token=<mediaToken>
//   - the token is verified by the same handler that
//     serves the playlist, so a single click in the feed
//     yields a playable stream without a second round
//     trip through the auth middleware.
//
// All fields follow the contract's "READY-only" rule:
// non-READY videos (owner view, processing, failed) return
// null for both URLs and DurationSeconds.
package handlers

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/pratamaWahyuadi/mokibox/shared"
)

// UserSummary is the nested "user" object that lives
// inside VideoObject, CommentObject, and the
// /users/:id/followers + /following responses
// (planning/04_api_contracts.md section 2). The shape is
// intentionally a strict subset of UserProfile - it does
// not expose bio, is_active, or created_at because those
// are not part of the inline user reference. PII and
// presence are kept narrow on purpose.
type UserSummary struct {
	ID          uuid.UUID `json:"id"`
	Username    string    `json:"username"`
	DisplayName *string   `json:"display_name"`
	AvatarURL   *string   `json:"avatar_url"`
	IsPrivate   bool      `json:"is_private"`
}

// VideoObject is the on-the-wire shape of one feed /
// detail entry. It mirrors planning/04_api_contracts.md
// section 2 ("VideoObject") exactly. LikedByMe and
// IsOwner are NOT *bool because the contract pins them
// to a concrete type (false, not null, for non-owner /
// not-liked).
type VideoObject struct {
	ID              uuid.UUID    `json:"id"`
	UserID          uuid.UUID    `json:"user_id"`
	Title           *string      `json:"title"`
	Description     *string      `json:"description"`
	Hashtags        []string     `json:"hashtags"`
	DurationSeconds *int         `json:"duration_seconds"`
	Status          string       `json:"status"`
	RetryCount      *int         `json:"retry_count,omitempty"`
	LikesCount      int          `json:"likes_count"`
	ViewsCount      int          `json:"views_count"`
	CommentsCount   int          `json:"comments_count"`
	CreatedAt       string       `json:"created_at"`
	ThumbnailURL    *string      `json:"thumbnail_url"`
	HLSPlaylistURL  *string      `json:"hls_playlist_url"`
	ShareURL        *string      `json:"share_url"`
	CanDownload     bool         `json:"can_download"`
	AllowDownload   *bool        `json:"allow_download,omitempty"`
	LikedByMe       bool         `json:"liked_by_me"`
	SavedByMe       bool         `json:"saved_by_me"`
	IsOwner         bool         `json:"is_owner"`
	User            *UserSummary `json:"user"`
}

// canDownload mirrors the server-side rule used by
// GET /api/videos/:id/download:
//
//	hasViewer && READY && download_key != NULL &&
//	(isOwner || allow_download)
//
// Anonymous viewers always get false (downloads require
// login), and a READY row without an artifact is false so
// the client does not show a button that would 409.
func canDownload(hasViewer, isOwner bool, status string, downloadKey sql.NullString, allowDownload bool) bool {
	if !hasViewer || status != "READY" {
		return false
	}
	if !downloadKey.Valid || downloadKey.String == "" {
		return false
	}
	return isOwner || allowDownload
}

// ownerAllowDownload exposes the per-video switch only to
// the owner. Other viewers see null (omitted) because the
// value is owner configuration, not part of the public
// VideoObject.
func ownerAllowDownload(isOwner, allowDownload bool) *bool {
	if !isOwner {
		return nil
	}
	v := allowDownload
	return &v
}

// presignTTL is the expiry applied to both R2 thumbnail
// URLs and the media token embedded in hls_playlist_url.
// Centralised so the two URLs stay aligned - a feed view
// cannot outlive the playlist it links to.
func presignTTL(cfg *shared.APIConfig) time.Duration {
	if cfg != nil && cfg.MediaTokenTTL > 0 {
		return cfg.MediaTokenTTL
	}
	return 15 * time.Minute
}

// formatVideoTime is the canonical RFC3339 UTC wire
// format used by every video timestamp the API returns.
func formatVideoTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.999999Z07:00")
}

// wireHashtags guarantees the hashtags field is an array on
// the wire even when the SQL array is empty/nil. Clients can
// then iterate without a null check.
func wireHashtags(tags []string) []string {
	if tags == nil {
		return []string{}
	}
	return tags
}

// ownerRetryCount exposes retry_count only to the owner.
// Non-owners (including anonymous viewers) must not see
// internal processing state (#120 acceptance criteria), so
// the JSON tag is omitempty and this helper returns nil.
func ownerRetryCount(isOwner bool, n int32) *int {
	if !isOwner {
		return nil
	}
	v := int(n)
	return &v
}

// publicWebBaseURL returns the canonical share origin with no
// trailing slash. PUBLIC_WEB_URL wins; API_BASE_URL is the
// documented fallback so old deployments keep working.
func publicWebBaseURL(cfg *shared.APIConfig) string {
	if cfg == nil {
		return ""
	}
	base := cfg.PublicWebURL
	if base == "" {
		base = cfg.APIBaseURL
	}
	return strings.TrimRight(strings.TrimSpace(base), "/")
}

// buildShareURL returns the canonical share URL for a video.
// It is null unless the video is READY and its owner is not a
// private account: a private-owner video cannot be viewed
// anonymously at /v/:id, so advertising a share link would be
// misleading. The URL comes from config, never from the
// request Host header (#120).
func buildShareURL(cfg *shared.APIConfig, videoID uuid.UUID, status string, ownerPrivate bool) *string {
	if status != "READY" || ownerPrivate {
		return nil
	}
	base := publicWebBaseURL(cfg)
	if base == "" {
		return nil
	}
	url := fmt.Sprintf("%s/v/%s", base, videoID.String())
	return &url
}

// buildPublicThumbnailURL is the stable (unsigned) thumbnail
// URL used by Open Graph tags. It is served by the gateway so
// crawler caches never see an expired R2 signature (#120).
func buildPublicThumbnailURL(cfg *shared.APIConfig, videoID uuid.UUID) *string {
	base := publicWebBaseURL(cfg)
	if base == "" {
		return nil
	}
	url := fmt.Sprintf("%s/v/%s/thumbnail", base, videoID.String())
	return &url
}

// userSummaryFromRow builds a UserSummary from a joined user row.
func userSummaryFromRow(ctx context.Context, r2 r2ObjectStore, cfg *shared.APIConfig,
	displayName, avatarURL, avatarKey sql.NullString, id uuid.UUID, username string, isPrivate bool,
) (UserSummary, error) {
	out := UserSummary{
		ID:        id,
		Username:  username,
		IsPrivate: isPrivate,
	}
	if displayName.Valid {
		v := displayName.String
		out.DisplayName = &v
	}
	url, err := resolveAvatarURL(ctx, r2, cfg, avatarURL, avatarKey)
	if err != nil {
		slog.Warn("presign user avatar failed; omitting avatar URL", "err", err, "user_id", id)
		return out, nil
	}
	out.AvatarURL = url
	return out, nil
}

func resolveAvatarURL(ctx context.Context, r2 r2ObjectStore, cfg *shared.APIConfig, avatarURL, avatarKey sql.NullString) (*string, error) {
	if avatarKey.Valid && avatarKey.String != "" {
		if r2 == nil {
			return nil, fmt.Errorf("avatar R2 store is not configured")
		}
		url, err := r2.PresignGet(ctx, avatarKey.String, presignTTL(cfg))
		if err != nil {
			return nil, fmt.Errorf("presign avatar %s: %w", avatarKey.String, err)
		}
		if url == "" {
			return nil, fmt.Errorf("presign avatar %s returned an empty URL", avatarKey.String)
		}
		return &url, nil
	}
	if avatarURL.Valid && avatarURL.String != "" {
		url := avatarURL.String
		return &url, nil
	}
	return nil, nil
}

// buildThumbnailURL returns nil if the video is not
// READY or has no thumbnail_key. R2 presign errors are
// swallowed: a feed that is missing a thumbnail is still
// usable, and a permanent R2 outage should not poison
// the whole page. The contract's thumbnail_url is
// nullable, so "null on error" is the right
// contract-level response.
//
// Takes the consumer-side r2ObjectStore (not the R2Client
// concrete) so the whole mapping path is unit-testable.
func buildThumbnailURL(ctx context.Context, r2 r2ObjectStore, cfg *shared.APIConfig, thumbKey sql.NullString, status string) *string {
	if status != "READY" {
		return nil
	}
	if r2 == nil || !thumbKey.Valid || thumbKey.String == "" {
		return nil
	}
	url, err := r2.PresignGet(ctx, thumbKey.String, presignTTL(cfg))
	if err != nil || url == "" {
		return nil
	}
	return &url
}

// buildPlaylistURL signs a fresh media token bound to
// the video so the feed / detail client can request the
// HLS playlist without re-running the JWT middleware.
// Returns nil if the video is not READY (per contract)
// or token signing fails (misconfigured secret, etc.).
func buildPlaylistURL(cfg *shared.APIConfig, videoID uuid.UUID, status string) *string {
	if status != "READY" {
		return nil
	}
	if cfg == nil || cfg.APIBaseURL == "" || cfg.MediaTokenSecret == "" {
		return nil
	}
	token, _, err := shared.NewMediaToken(videoID.String(), cfg.MediaTokenSecret, presignTTL(cfg))
	if err != nil || token == "" {
		return nil
	}
	url := fmt.Sprintf("%s/api/videos/%s/playlist.m3u8?token=%s",
		cfg.APIBaseURL, videoID.String(), token)
	return &url
}
