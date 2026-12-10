package shared

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ForYouCursor is the opaque pagination state of the
// For-You feed. Unlike the chronological cursor it carries no
// row key: ranking is score-based, so pagination is offset
// based while the random seed and as_of clock stay frozen for
// the whole session. Freezing both makes page 2 rank against
// exactly the same values as page 1; otherwise a new seed per
// request would reshuffle every page and duplicate rows.
type ForYouCursor struct {
	Offset int
	Seed   uint64
	AsOf   time.Time
}

// EncodeForYouCursor serialises the cursor as the url-safe
// base64 of "<offset>|<16-hex seed>|<RFC3339Nano as_of>".
// The zero cursor (offset 0, seed 0, zero time) encodes to "".
func EncodeForYouCursor(c ForYouCursor) string {
	if c.Offset <= 0 && c.Seed == 0 && c.AsOf.IsZero() {
		return ""
	}
	raw := fmt.Sprintf("%d|%016x|%s", c.Offset, c.Seed, c.AsOf.UTC().Format(time.RFC3339Nano))
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// DecodeForYouCursor parses a cursor produced by
// EncodeForYouCursor. An empty input means "first page" and
// returns the zero cursor with a nil error. Malformed input
// wraps ErrInvalidCursor so handlers can map it to 400.
func DecodeForYouCursor(raw string) (ForYouCursor, error) {
	if raw == "" {
		return ForYouCursor{}, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return ForYouCursor{}, fmt.Errorf("%w: %v", ErrInvalidCursor, err)
	}
	parts := strings.Split(string(decoded), "|")
	if len(parts) != 3 {
		return ForYouCursor{}, fmt.Errorf("%w: expected 3 fields", ErrInvalidCursor)
	}
	offset, err := strconv.Atoi(parts[0])
	if err != nil || offset < 0 {
		return ForYouCursor{}, fmt.Errorf("%w: bad offset", ErrInvalidCursor)
	}
	seed, err := strconv.ParseUint(parts[1], 16, 64)
	if err != nil {
		return ForYouCursor{}, fmt.Errorf("%w: bad seed", ErrInvalidCursor)
	}
	asOf, err := time.Parse(time.RFC3339Nano, parts[2])
	if err != nil || asOf.IsZero() {
		return ForYouCursor{}, fmt.Errorf("%w: bad as_of", ErrInvalidCursor)
	}
	return ForYouCursor{Offset: offset, Seed: seed, AsOf: asOf}, nil
}
