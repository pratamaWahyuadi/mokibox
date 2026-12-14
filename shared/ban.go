package shared

import (
	"database/sql"
	"time"
)

// BanActive reports whether the ban window stored on a users row is
// currently in effect. banned_at non-NULL marks the row as banned;
// a NULL banned_until means the ban is permanent. Timed bans
// auto-expire here, so visibility queries and handlers agree even
// before an admin (or the appeal janitor) clears the columns.
func BanActive(bannedAt, bannedUntil sql.NullTime) bool {
	if !bannedAt.Valid {
		return false
	}
	return !bannedUntil.Valid || bannedUntil.Time.After(time.Now())
}
