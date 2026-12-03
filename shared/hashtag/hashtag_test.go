package hashtag

import (
	"reflect"
	"strings"
	"testing"
)

func TestExtractTable(t *testing.T) {
	long100 := strings.Repeat("a", MaxLength)
	long101 := strings.Repeat("a", MaxLength+1)

	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"empty", "", []string{}},
		{"no tags", "no tags here", []string{}},
		{"single", "#go", []string{"go"}},
		{"case dedupe", "#Go #GO #go", []string{"go"}},
		{"multiple", "checkout #go #indonesia", []string{"go", "indonesia"}},
		{"unicode indonesia", "#Kopi #Café", []string{"kopi", "café"}},
		{"unicode decomposed", "#cafe\u0301", []string{"café"}},
		{"unicode cjk", "#你好", []string{"你好"}},
		{"unicode rtl", "مرحبا #مرحبا", []string{"مرحبا"}},
		{"emoji terminator", "#tag😀", []string{"tag"}},
		{"emoji zwj terminator", "#tag👩‍💻 #dua", []string{"tag", "dua"}},
		{"bare hash", "#", []string{}},
		{"hash space", "# foo", []string{}},
		{"double hash", "##tag", []string{}},
		{"adjacent hashes", "#a#b", []string{"a"}},
		{"no boundary", "abc#def", []string{}},
		{"url fragment", "https://example.com/#tag", []string{}},
		{"url query fragment", "https://example.com?q=#tag", []string{}},
		{"email-like", "a#b@c", []string{}},
		{"dash splits", "#tag-with-dash", []string{"tag"}},
		{"punctuation trailing", "#tag, #dua.", []string{"tag", "dua"}},
		{"slash trailing", "#tag/other", []string{"tag"}},
		{"underscore", "#_foo #a_b", []string{"_foo", "a_b"}},
		{"digits only", "#123", []string{"123"}},
		{"whitespace variants", " #foo\n#bar\t#baz", []string{"foo", "bar", "baz"}},
		{"unicode nbsp boundary", "\u00a0#foo \u2003#bar", []string{"foo", "bar"}},
		{"exactly 100", "#" + long100, []string{long100}},
		{"101 rejected", "#" + long101, []string{}},
		{"thai marks kept", "#สวัสดี #ภาษาไทย", []string{"สวัสดี", "ภาษาไทย"}},
		{"devanagari marks kept", "#हिन्दी #नमस्ते", []string{"हिन्दी", "नमस्ते"}},
		{"arabic harakat kept", "#مَرْحَبًا", []string{"مَرْحَبًا"}},
		{"decomposed e acute normalizes to NFC", "#Cafe\u0301 #caf\u00e9", []string{"caf\u00e9"}},
		{"mark right after hash is not a tag", "#\u0301abc", []string{}},
		{"mark only after hash", "#\u0e31", []string{}},
		{"keycap sequence stops before variation selector", "#1\ufe0f\u20e3 #ok", []string{"1", "ok"}},
		{"trailing variation selector dropped", "#tag\ufe0f", []string{"tag"}},
		{"combining mark then punctuation", "#cafe\u0301!", []string{"caf\u00e9"}},
		{"consecutive spaces", "#a  #b", []string{"a", "b"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Extract(tc.in)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Extract(%q) = %#v, want %#v", tc.in, got, tc.want)
			}
		})
	}
}

func TestExtractCapsAtThirtyUniqueTags(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 40; i++ {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString("#tag")
		b.WriteString(strings.Repeat("x", i/10))
		b.WriteString(string(rune('a' + i%10)))
		b.WriteString(string(rune('0' + i/10)))
	}
	got := Extract(b.String())
	if len(got) != MaxPerVideo {
		t.Fatalf("expected %d tags, got %d: %v", MaxPerVideo, len(got), got)
	}
	seen := make(map[string]struct{}, len(got))
	for _, tag := range got {
		if _, ok := seen[tag]; ok {
			t.Fatalf("duplicate tag in result: %q", tag)
		}
		seen[tag] = struct{}{}
	}
}

func TestNormalizeName(t *testing.T) {
	tests := map[string]string{
		"Go":         "go",
		"  KOPI  ":   "kopi",
		"Cafe\u0301": "café",
	}
	for in, want := range tests {
		if got := NormalizeName(in); got != want {
			t.Errorf("NormalizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidName(t *testing.T) {
	valid := []string{"go", "a_b", "123", "café", "你好", "สวัสดี", "हिन्दी", "مَرْحَبًا", strings.Repeat("a", MaxLength)}
	for _, name := range valid {
		if !ValidName(name) {
			t.Errorf("ValidName(%q) = false, want true", name)
		}
	}
	invalid := []string{"", "#go", "a-b", "a b", "a.b", "\u0301abc", "\u0e31", "a\ufe0f", "1\u20e3", strings.Repeat("a", MaxLength+1)}
	for _, name := range invalid {
		if ValidName(name) {
			t.Errorf("ValidName(%q) = true, want false", name)
		}
	}
}

func TestExtractReturnsNonNilSlice(t *testing.T) {
	if got := Extract("no tags"); got == nil {
		t.Fatal("Extract must return an empty slice, not nil")
	}
}
