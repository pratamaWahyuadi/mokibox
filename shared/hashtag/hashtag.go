// Package hashtag contains the canonical hashtag parser used
// by the upload-confirm path and the backfill tool.
//
// The parser is intentionally independent from HTTP, the
// database, and the feature flag: the same rules must apply
// when a caption is parsed at confirm time and when an
// operator backfills old rows. Keeping it a pure function is
// what lets the parser test table cover the Unicode edge
// cases without a Postgres fixture.
package hashtag

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	// MaxPerVideo caps the number of unique tags linked to a
	// single video. Extra tags are ignored (the caption is
	// never modified).
	MaxPerVideo = 30

	// MaxLength is the maximum number of runes in one tag,
	// excluding the leading '#'.
	MaxLength = 100
)

// tagPattern matches a '#' at the start of the text or after
// whitespace, followed by one or more letters, digits, or
// underscores. Requiring the whitespace boundary is what makes
// "abc#def" and a URL fragment like "https://x/#tag" not a
// hashtag. RE2's \s is ASCII-only, so \p{Z} is included to
// cover Unicode spaces such as NBSP and the em space. The
// captured group is validated for length after the match
// because Go's RE2 has no bounded-repetition lookbehind and an
// over-long tag must be dropped, not truncated.
var tagPattern = regexp.MustCompile(`(?:^|[\s\p{Z}])#([\p{L}\p{N}_]+)`)

// Extract returns the canonical hashtags found in text, in
// first-seen order. Each tag is NFC-normalised, lowercased,
// and de-duplicated. At most MaxPerVideo tags are returned.
//
// A tag longer than MaxLength runes is dropped entirely (the
// caption is not rewritten). A bare '#' or a '#' followed by
// punctuation yields nothing.
func Extract(text string) []string {
	if text == "" {
		return []string{}
	}
	normalized := canonicalize(text)
	matches := tagPattern.FindAllStringSubmatch(normalized, -1)
	if len(matches) == 0 {
		return []string{}
	}

	seen := make(map[string]struct{}, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		tag := m[1]
		if !ValidName(tag) || utf8.RuneCountInString(tag) > MaxLength {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
		if len(out) == MaxPerVideo {
			break
		}
	}
	return out
}

// NormalizeName canonicalises a user-supplied tag name from a
// URL path or query string. It lowercases and NFC-normalises
// but does NOT strip a leading '#': the API contract requires
// clients to send the name without it, so "#go" must be
// rejected by ValidName rather than silently accepted.
func NormalizeName(raw string) string {
	return canonicalize(strings.TrimSpace(raw))
}

// canonicalize applies the tag canonical form: NFC, lower, NFC
// again. The second NFC pass matters because lowercasing can
// introduce a decomposed sequence (e.g. 'İ'); normalising the
// result keeps the stored spelling identical for every caller.
func canonicalize(s string) string {
	return norm.NFC.String(strings.ToLower(norm.NFC.String(s)))
}

// ValidName reports whether name is a canonical tag name:
// 1..MaxLength runes, every rune a letter, digit, or
// underscore, and no leading '#'. The database constraints
// mirror the length/lowercase rules; this function is the
// request-boundary guard that produces a 400 instead of a
// database error.
func ValidName(name string) bool {
	if name == "" || strings.HasPrefix(name, "#") {
		return false
	}
	count := 0
	for _, r := range name {
		count++
		if count > MaxLength || !isTagRune(r) {
			return false
		}
	}
	return count > 0
}

func isTagRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
