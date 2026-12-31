// Package quote finds words in the source they are said to come from. What is not there is refused,
// and what is there is always taken from the source, never from whoever quoted it.
package quote

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Span is a stretch of a text in bytes.
type Span struct{ From, To int }

type folded struct {
	b        []byte
	from, to []int32 // for each byte: where its letter starts and ends in the original
}

// fold writes a text so that different ways of typing the same words become equal: composed and decomposed letters,
// straight and curly quotation marks, kinds of dashes and spaces, large and small letters.
func fold(s string) folded {
	var f folded
	var it norm.Iter
	it.InitString(norm.NFD, s)
	gap := false
	put := func(r rune, a, z int) {
		var u [4]byte
		for _, c := range u[:utf8.EncodeRune(u[:], r)] {
			f.b, f.from, f.to = append(f.b, c), append(f.from, int32(a)), append(f.to, int32(z))
		}
	}
	for !it.Done() {
		a := it.Pos()
		seg := string(it.Next())
		z := it.Pos()
		for _, r := range seg {
			if unicode.IsSpace(r) {
				gap = true
				continue
			}
			if gap && len(f.b) > 0 {
				put(' ', a, a)
			}
			gap = false
			switch r {
			case '‘', '’', '‚', '‛', '′', '`', '´':
				r = '\''
			case '“', '”', '„', '‟', '″', '«', '»':
				r = '"'
			case '‐', '‑', '‒', '–', '—', '―', '−':
				r = '-'
			case '\u200b', '\u00ad', '\u2060', '\ufeff':
				continue
			}
			put(unicode.ToLower(r), a, z)
		}
	}
	return f
}

const around = " \t\n\"'“”„‘’«»…."

// Find returns every place where the words stand in the text, in order, at most 50.
// A place never cuts a letter, a word or a number in two: it is widened to whole ones.
func Find(text, words string) []Span {
	t := fold(text)
	for _, w := range []string{words, strings.Trim(words, around)} {
		q := fold(w).b
		if len(q) == 0 || strings.Trim(w, around) == "" {
			continue
		}
		out := []Span{}
		for i := 0; len(out) < 50; {
			k := bytes.Index(t.b[i:], q)
			if k < 0 {
				break
			}
			s := Whole(text, int(t.from[i+k]), int(t.to[i+k+len(q)-1]))
			if s.From < s.To && (len(out) == 0 || s.From >= out[len(out)-1].To) {
				out = append(out, s)
			}
			i += k + len(q)
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// Letters counts what is left of a quotation without spaces and marks.
func Letters(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			n++
		}
	}
	return n
}

func sticks(r rune) bool { return unicode.IsMark(r) || r == '\u200d' || r >= 0x1f3fb && r <= 0x1f3ff }

func flag(r rune) bool { return r >= 0x1f1e6 && r <= 0x1f1ff }

// Snap moves two positions outwards until no visible letter is cut: marks stay with their letter, and joined emoji and flags stay whole.
func Snap(s string, from, to int) (int, int) {
	from, to = max(0, min(from, len(s))), max(0, min(to, len(s)))
	for from > 0 && from < len(s) && !utf8.RuneStart(s[from]) {
		from--
	}
	for to < len(s) && !utf8.RuneStart(s[to]) {
		to++
	}
	return edge(s, from, false), edge(s, to, true)
}

// edge finds the nearest border between letters, towards the end or the start.
func edge(s string, i int, right bool) int {
	for i > 0 && i < len(s) {
		next, n := utf8.DecodeRuneInString(s[i:])
		prev, p := utf8.DecodeLastRuneInString(s[:i])
		cut := sticks(next) || prev == '\u200d'
		if !cut && flag(prev) && flag(next) {
			k := 0
			for j := i; j > 0; k++ {
				r, m := utf8.DecodeLastRuneInString(s[:j])
				if !flag(r) {
					break
				}
				j -= m
			}
			cut = k%2 == 1
		}
		if !cut {
			return i
		}
		if right {
			i += n
		} else {
			i -= p
		}
	}
	return i
}

// spaced reports whether words of this script are separated by spaces.
func spaced(r rune) bool {
	return !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar, unicode.Tibetan)
}

func inWord(s string, i int) bool {
	if i <= 0 || i >= len(s) {
		return false
	}
	a, n := utf8.DecodeLastRuneInString(s[:i])
	b, m := utf8.DecodeRuneInString(s[i:])
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) }
	if word(a) && word(b) {
		return spaced(a) && spaced(b)
	}
	point := func(r rune) bool { return r == '.' || r == ',' || r == '\'' || r == '’' }
	if point(a) && unicode.IsDigit(b) {
		c, _ := utf8.DecodeLastRuneInString(s[:i-n])
		return unicode.IsDigit(c)
	}
	if unicode.IsDigit(a) && point(b) {
		c, _ := utf8.DecodeRuneInString(s[i+m:])
		return unicode.IsDigit(c)
	}
	return false
}

// Whole widens a stretch to whole letters, words and numbers.
func Whole(s string, from, to int) Span {
	from, to = Snap(s, from, to)
	for n := 0; n < 60 && inWord(s, from); n++ {
		_, k := utf8.DecodeLastRuneInString(s[:from])
		from -= k
	}
	for n := 0; n < 60 && inWord(s, to); n++ {
		_, k := utf8.DecodeRuneInString(s[to:])
		to += k
	}
	from, to = Snap(s, from, to)
	return Span{from, to}
}
