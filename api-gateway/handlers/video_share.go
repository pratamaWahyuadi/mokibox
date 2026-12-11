// Package handlers - video_share.go implements the public
// share surface introduced by issue #120:
//
//	GET /v/:id            - crawler-friendly Open Graph HTML
//	GET /v/:id/thumbnail  - stable thumbnail bytes
//
// Both routes are intentionally anonymous and mounted on the
// root Echo (outside /api). The share page is a plain HTML
// document so WhatsApp/Telegram/X/Facebook crawlers (which do
// not execute JavaScript) see real og:* metadata; a human
// browser is then handed off to the SPA via PUBLIC_APP_URL.
//
// Visibility is deliberately stricter than the detail
// endpoint: only READY videos owned by an active, non-private
// account are shareable. Everything else collapses to a 404
// without metadata, so a share URL can never leak the title of
// a private or unfinished video.
package handlers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	_ "image/jpeg" // register the thumbnail format for DecodeConfig
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// shareThumbnailMaxBytes caps the bytes read from R2 for a
// thumbnail. The transcoder writes a ~200 KB JPEG; 5 MiB is
// generous headroom without letting a corrupt object exhaust
// the gateway.
const shareThumbnailMaxBytes int64 = 5 * 1024 * 1024

// shareThumbnailCacheControl is deliberately short and NOT
// immutable (#144): the thumbnail lives at a stable URL, so when
// an owner turns the account private or deletes the video, a
// 24h immutable cache would keep serving it from CDNs/browsers.
// One hour plus the strong ETag keeps revalidation cheap (304).
const shareThumbnailCacheControl = "public, max-age=3600"

// SharePage serves the Open Graph HTML for a public video.
// It never returns metadata for a video the anonymous public
// cannot watch.
func (h *VideoHandler) SharePage(c echo.Context) error {
	if h.Queries == nil || h.R2 == nil || h.Cfg == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "video handler not configured"))
	}

	// 404 must be uncacheable; a successful page opts into a
	// short public cache below.
	c.Response().Header().Set(echo.HeaderCacheControl, "no-store")

	videoID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shareNotFound(c)
	}

	row, err := h.loadShareableVideo(c.Request().Context(), videoID)
	if err != nil {
		if errors.Is(err, shared.ErrNotFound) {
			return shareNotFound(c)
		}
		slog.Error("load shareable video failed", "err", err, "video_id", videoID)
		return shareServiceUnavailable(c)
	}

	width, height := h.shareThumbnailSize(c.Request().Context(), row)
	body := h.renderShareHTML(videoID, row, width, height)
	c.Response().Header().Set(echo.HeaderCacheControl, "public, max-age=60")
	c.Response().Header().Set("X-Content-Type-Options", "nosniff")
	return c.HTMLBlob(http.StatusOK, body)
}

// ShareThumbnail streams the video thumbnail through the
// gateway so the OG image URL is stable (no expiring R2
// signature). Only a shareable public video's thumbnail is
// exposed.
func (h *VideoHandler) ShareThumbnail(c echo.Context) error {
	if h.Queries == nil || h.R2 == nil || h.Cfg == nil {
		return shared.RespondError(c, shared.Wrap(shared.ErrInternal, "video handler not configured"))
	}

	c.Response().Header().Set(echo.HeaderCacheControl, "no-store")

	videoID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return shareNotFound(c)
	}

	row, err := h.loadShareableVideo(c.Request().Context(), videoID)
	if err != nil {
		if errors.Is(err, shared.ErrNotFound) {
			return shareNotFound(c)
		}
		slog.Error("load shareable video failed", "err", err, "video_id", videoID)
		return shareServiceUnavailable(c)
	}
	if !row.ThumbnailKey.Valid || strings.TrimSpace(row.ThumbnailKey.String) == "" {
		return shareNotFound(c)
	}

	body, err := h.R2.GetObject(c.Request().Context(), row.ThumbnailKey.String, shareThumbnailMaxBytes)
	if err != nil {
		if errors.Is(err, shared.ErrNotFound) {
			return shareNotFound(c)
		}
		slog.Error("GetObject share thumbnail failed", "err", err, "video_id", videoID)
		return shareServiceUnavailable(c)
	}
	if len(body) == 0 {
		return shareNotFound(c)
	}

	contentType := http.DetectContentType(body)
	if !strings.HasPrefix(contentType, "image/") {
		contentType = "image/jpeg"
	}
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	if ifNoneMatch(c.Request().Header.Get("If-None-Match"), etag) {
		c.Response().Header().Set("ETag", etag)
		c.Response().Header().Set(echo.HeaderCacheControl, shareThumbnailCacheControl)
		c.Response().Header().Set("X-Content-Type-Options", "nosniff")
		return c.NoContent(http.StatusNotModified)
	}
	c.Response().Header().Set("ETag", etag)
	c.Response().Header().Set(echo.HeaderCacheControl, shareThumbnailCacheControl)
	c.Response().Header().Set("X-Content-Type-Options", "nosniff")
	return c.Blob(http.StatusOK, contentType, body)
}

// loadShareableVideo applies the anonymous share visibility
// rule: the row must exist, be READY, and belong to an active
// non-private account. Any failure is ErrNotFound so callers
// cannot distinguish "private" from "missing".
func (h *VideoHandler) loadShareableVideo(ctx context.Context, videoID uuid.UUID) (db.GetVideoDetailRow, error) {
	row, err := h.Queries.GetVideoDetail(ctx, db.GetVideoDetailParams{
		ID:       videoID,
		ViewerID: uuid.NullUUID{Valid: false},
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return db.GetVideoDetailRow{}, shared.Wrap(shared.ErrNotFound, "video not found")
		}
		return db.GetVideoDetailRow{}, fmt.Errorf("load share video: %w", err)
	}
	if row.Status != "READY" {
		return db.GetVideoDetailRow{}, shared.Wrap(shared.ErrNotFound, "video not found")
	}
	owner, err := h.Queries.GetUserByID(ctx, row.UserID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return db.GetVideoDetailRow{}, shared.Wrap(shared.ErrNotFound, "video not found")
		}
		return db.GetVideoDetailRow{}, fmt.Errorf("load share owner: %w", err)
	}
	if !owner.IsActive || owner.IsPrivate {
		return db.GetVideoDetailRow{}, shared.Wrap(shared.ErrNotFound, "video not found")
	}
	return row, nil
}

// shareThumbnailSize reads the thumbnail's pixel size for
// og:image:width/height (#146). Dimensions are not stored in the
// database, so they come from the image header. They are a crawler
// hint only: any failure returns zeros and the page omits the tags.
func (h *VideoHandler) shareThumbnailSize(ctx context.Context, row db.GetVideoDetailRow) (int, int) {
	if !row.ThumbnailKey.Valid || strings.TrimSpace(row.ThumbnailKey.String) == "" {
		return 0, 0
	}
	body, err := h.R2.GetObject(ctx, row.ThumbnailKey.String, shareThumbnailMaxBytes)
	if err != nil {
		slog.Warn("read share thumbnail size failed", "err", err, "video_id", row.ID)
		return 0, 0
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// renderShareHTML builds the escaped Open Graph document.
// Every user-controlled field goes through html.EscapeString;
// the canonical/thumbnail origins come from config, never
// from the request Host header.
func (h *VideoHandler) renderShareHTML(videoID uuid.UUID, row db.GetVideoDetailRow, thumbWidth, thumbHeight int) []byte {
	base := publicWebBaseURL(h.Cfg)
	canonical := fmt.Sprintf("%s/v/%s", base, videoID.String())

	title := "Video di MokiBox"
	if row.Title.Valid && strings.TrimSpace(row.Title.String) != "" {
		title = row.Title.String
	}

	description := ""
	if row.Description.Valid {
		description = strings.TrimSpace(row.Description.String)
	}
	if description == "" {
		description = fmt.Sprintf("Tonton video @%s di MokiBox.", row.UserUsername)
	}

	appLink := ""
	if h.Cfg != nil {
		appLink = strings.TrimRight(strings.TrimSpace(h.Cfg.PublicAppURL), "/")
	}
	if appLink != "" {
		appLink += "/v/" + videoID.String()
	}

	thumbTag := ""
	if row.ThumbnailKey.Valid && strings.TrimSpace(row.ThumbnailKey.String) != "" {
		if thumbURL := buildPublicThumbnailURL(h.Cfg, videoID); thumbURL != nil {
			escapedThumb := html.EscapeString(*thumbURL)
			thumbTag = fmt.Sprintf(`<meta property="og:image" content="%s">
<meta property="og:image:alt" content="%s">
<meta name="twitter:image" content="%s">
`, escapedThumb, html.EscapeString(title), escapedThumb)
			if thumbWidth > 0 && thumbHeight > 0 {
				thumbTag += fmt.Sprintf(`<meta property="og:image:width" content="%d">
<meta property="og:image:height" content="%d">
`, thumbWidth, thumbHeight)
			}
		}
	}

	redirect := ""
	if appLink != "" {
		// json.Marshal produces a valid JS string literal and escapes
		// <, >, & as unicode escapes, so the value cannot break out of
		// the script element or inject markup.
		jsURL, err := json.Marshal(appLink)
		if err == nil {
			redirect = fmt.Sprintf(`<script>location.replace(%s);</script>
`, jsURL)
		}
	}

	humanHref := canonical
	humanLabel := "Buka video di MokiBox"
	if appLink != "" {
		humanHref = appLink
		humanLabel = "Buka di aplikasi MokiBox"
	}

	escTitle := html.EscapeString(title)
	escDesc := html.EscapeString(description)
	escCanonical := html.EscapeString(canonical)
	escHref := html.EscapeString(humanHref)

	var b strings.Builder
	b.Grow(1800)
	fmt.Fprintf(&b, `<!doctype html>
<html lang="id">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s · MokiBox</title>
<meta name="description" content="%s">
<link rel="canonical" href="%s">
<meta property="og:site_name" content="MokiBox">
<meta property="og:type" content="video.other">
<meta property="og:title" content="%s">
<meta property="og:description" content="%s">
<meta property="og:url" content="%s">
%s<meta name="twitter:card" content="summary_large_image">
<meta name="twitter:title" content="%s">
<meta name="twitter:description" content="%s">
%s</head>
<body>
<p><a href="%s">%s</a></p>
</body>
</html>
`, escTitle, escDesc, escCanonical, escTitle, escDesc, escCanonical,
		thumbTag, escTitle, escDesc, redirect, escHref, humanLabel)
	return []byte(b.String())
}

// ifNoneMatch reports whether the If-None-Match request header
// matches etag. RFC 9110 section 13.1.2 requires two lenient
// behaviours that a plain string comparison misses:
//   - the value may be a comma-separated list of entity-tags,
//     and entity-tags may themselves contain commas when quoted;
//   - comparison is weak, so a client or intermediary may send
//     W/"<tag>" for the strong tag we emitted.
//
// "*" matches any current representation. Only the candidate is
// unwrapped for weak comparison; our own tag is always strong.
func ifNoneMatch(headerValue, etag string) bool {
	value := strings.TrimSpace(headerValue)
	if value == "" {
		return false
	}
	start := 0
	inQuotes := false
	for i := 0; i <= len(value); i++ {
		if i == len(value) || (value[i] == ',' && !inQuotes) {
			candidate := strings.TrimSpace(value[start:i])
			if candidate == "*" {
				return true
			}
			if strings.HasPrefix(candidate, "W/") {
				candidate = strings.TrimSpace(candidate[len("W/"):])
			}
			if candidate == etag {
				return true
			}
			start = i + 1
			continue
		}
		if value[i] == '"' {
			inQuotes = !inQuotes
		}
	}
	return false
}

// shareNotFound returns a bodyless 404 with no metadata. It
// intentionally does not use the JSON error envelope: /v/*
// is an HTML surface and a crawler must never see a title.
func shareNotFound(c echo.Context) error {
	c.Response().Header().Set(echo.HeaderCacheControl, "no-store")
	c.Response().Header().Set("X-Content-Type-Options", "nosniff")
	return c.String(http.StatusNotFound, "Not Found")
}

// shareServiceUnavailable reports an upstream dependency failure
// on the public share surface. This is distinct from 404 so
// crawlers/operators can tell "not shareable" from "temporarily
// broken" without leaking private-video metadata.
func shareServiceUnavailable(c echo.Context) error {
	c.Response().Header().Set(echo.HeaderCacheControl, "no-store")
	c.Response().Header().Set("Retry-After", "30")
	c.Response().Header().Set("X-Content-Type-Options", "nosniff")
	return c.String(http.StatusServiceUnavailable, "Service Unavailable")
}
