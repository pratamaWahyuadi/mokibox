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
// whitespace, followed by a letter, digit, or underscore and
// then any run of letters, combining marks, digits, or
// underscores. Marks (\p{M}) are needed because Thai,
// Devanagari, and harakat-marked Arabic encode vowels and tone
// as combining marks; without them a tag is cut at the first
// mark. A tag cannot START with a mark (a mark right after '#'
// has nothing to combine with), and Extract further trims the
// run at the first rune isTagRune rejects (variation selectors
// and enclosing marks, so "#1\uFE0F\u20E3" stays "1"). Requiring the whitespace boundary is what makes
// "abc#def" and a URL fragment like "https://x/#tag" not a
// hashtag. RE2's \s is ASCII-only, so \p{Z} is included to
// cover Unicode spaces such as NBSP and the em space. The
// captured group is validated for length after the match
// because Go's RE2 has no bounded-repetition lookbehind and an
// over-long tag must be dropped, not truncated.
var tagPattern = regexp.MustCompile(`(?:^|[\s\p{Z}])#([\p{L}\p{N}_][\p{L}\p{M}\p{N}_]*)`)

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
		tag := trimToTagRunes(m[1])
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
// 1..MaxLength runes, every rune a letter, digit, underscore,
// or (after the first rune) a combining mark, and no leading
// '#'. The database constraints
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
		if count == 1 && unicode.IsMark(r) {
			return false
		}
	}
	return count > 0
}

// isTagRune reports whether r may appear inside a tag: a
// letter, digit, underscore, or combining mark. Variation
// selectors (emoji presentation) and enclosing marks (keycap
// U+20E3) are marks too but are emoji decoration, not part of
// a word, so they terminate the tag like the emoji itself.
func isTagRune(r rune) bool {
	switch {
	case r == '_', unicode.IsLetter(r), unicode.IsDigit(r):
		return true
	case unicode.Is(unicode.Me, r), unicode.Is(unicode.Variation_Selector, r):
		return false
	default:
		return unicode.IsMark(r)
	}
}

// trimToTagRunes cuts s before the first rune isTagRune rejects.
func trimToTagRunes(s string) string {
	for i, r := range s {
		if !isTagRune(r) {
			return s[:i]
		}
	}
	return s
}
