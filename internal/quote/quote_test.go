package quote

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func first(text, q string) string {
	s := Find(text, q)
	if len(s) == 0 {
		return ""
	}
	return text[s[0].From:s[0].To]
}

func TestFind(t *testing.T) {
	text := "The ferry carried 412,300 passengers\tin 2025 — “a record”, says cafe\u0301 owner Zoë 👩\u200d👩\u200d👧 today. قالت الشركة إن العدد ٣٠٠. 世界一の船です。"
	for q, want := range map[string]string{
		"the ferry CARRIED 412,300":     "The ferry carried 412,300",
		"12,300 passengers":             "412,300 passengers", // never half a number
		"412":                           "412,300",
		"passengers in 2025":            "passengers\tin 2025",
		"2025 - \"a record\"":           "2025 — “a record”",
		"café owner Zoe\u0308":          "cafe\u0301 owner Zoë",
		"\"says café owner…\"":          "says cafe\u0301 owner",
		"Zoë 👩":                         "Zoë 👩\u200d👩\u200d👧", // never half an emoji
		"ferr":                          "ferry",
		"قالت الشركة":                   "قالت الشركة",
		"一の船":                           "一の船",
		"The ferry carried 412,301":     "",
		"the ferry transported 412,300": "",
		"":                              "",
		"  … ":                          "",
	} {
		if got := first(text, q); got != want {
			t.Errorf("%q: got %q, want %q", q, got, want)
		}
	}
	if n := len(Find("one two one two one", "one")); n != 3 {
		t.Error(n)
	}
	if n := len(Find(strings.Repeat("a b ", 5000), "a")); n != 50 {
		t.Error(n)
	}
}

func TestSnap(t *testing.T) {
	for _, x := range []struct {
		s          string
		a, z, b, y int
	}{
		{"🇩🇪🇫🇷", 4, 5, 0, 8}, {"🇩🇪🇫🇷", 8, 12, 8, 16}, {"e\u0301\u0327x", 1, 2, 0, 5}, {"👍🏽!", 0, 4, 0, 8}, {"abc", -4, 99, 0, 3},
	} {
		if a, z := Snap(x.s, x.a, x.z); a != x.b || z != x.y {
			t.Errorf("%q: %d %d", x.s, a, z)
		}
	}
}

func FuzzFind(f *testing.F) {
	f.Add("The café 👩\u200d👧 12,300.5 x", "caf")
	f.Add("e\u0301", "e")
	f.Add("\u0301\u200d🇩🇪🇩", "🇩")
	f.Fuzz(func(t *testing.T, text, q string) {
		if !utf8.ValidString(text) || len(text) > 5000 {
			return
		}
		for _, s := range Find(text, q) {
			if s.From < 0 || s.To > len(text) || s.From >= s.To || !utf8.ValidString(text[s.From:s.To]) {
				t.Fatalf("%q %q %v", text, q, s)
			}
		}
	})
}
