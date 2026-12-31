// Package num reads figures out of sentences and calculates with them exactly.
package num

import (
	"math/big"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Figure is a number in a text with what it counts.
type Figure struct {
	Raw    string `json:"raw"`  // as it is written, with its unit
	Value  string `json:"v"`    // exact, as a fraction or whole number
	Unit   string `json:"unit"` // "€", "%", "kg", "passenger", or empty
	Half   string `json:"half"` // half of the last written digit: how much rounding can hide
	Rough  bool   `json:"rough,omitempty"`
	Year   bool   `json:"year,omitempty"`
	Unsure string `json:"unsure,omitempty"` // why the value may be another one
	From   int    `json:"-"`
	To     int    `json:"-"`
}

// Rat returns the exact value.
func (f Figure) Rat() *big.Rat {
	r, ok := new(big.Rat).SetString(f.Value)
	if !ok {
		return new(big.Rat)
	}
	return r
}

var money = map[string]string{"$": "$", "€": "€", "£": "£", "¥": "¥", "₹": "₹", "৳": "৳", "₺": "₺", "₽": "₽", "₩": "₩", "usd": "$", "eur": "€", "euro": "€", "euros": "€", "dollar": "$", "dollars": "$", "gbp": "£", "pound": "£", "pounds": "£", "chf": "CHF", "bdt": "৳", "taka": "৳", "inr": "₹", "jpy": "¥", "yen": "¥", "aud": "A$", "cad": "C$", "sek": "SEK", "nok": "NOK", "dkk": "DKK", "pln": "PLN"}

var isMoney = func() map[string]bool {
	m := map[string]bool{}
	for _, v := range money {
		m[v] = true
	}
	return m
}()

var scales = map[string]int64{"thousand": 1e3, "tausend": 1e3, "mille": 1e3, "million": 1e6, "millions": 1e6, "millionen": 1e6, "mio": 1e6, "mn": 1e6, "billion": 1e9, "billions": 1e9, "bn": 1e9, "milliarde": 1e9, "milliarden": 1e9, "milliard": 1e9, "milliards": 1e9, "mrd": 1e9, "trillion": 1e12, "trillions": 1e12, "lakh": 1e5, "crore": 1e7}

var units = map[string]string{"%": "%", "‰": "‰", "percent": "%", "prozent": "%", "pct": "%", "kg": "kg", "g": "g", "mg": "mg", "t": "t", "tonnes": "t", "tons": "t", "km": "km", "m": "m", "cm": "cm", "mm": "mm", "metres": "m", "meters": "m", "metre": "m", "meter": "m", "kwh": "kWh", "mwh": "MWh", "gwh": "GWh", "twh": "TWh", "w": "W", "kw": "kW", "mw": "MW", "gw": "GW", "l": "l", "litres": "l", "liters": "l", "ml": "ml", "°c": "°C", "°f": "°F", "km²": "km²", "m²": "m²", "ha": "ha", "km/h": "km/h", "gb": "GB", "mb": "MB", "tb": "TB", "ms": "ms"}

// small words are not what a number counts.
var small = map[string]bool{}

func init() {
	for w := range strings.FieldsSeq("and or in of to by for with on at is was are were the a an per from until between than more less times und oder von bis mit im et de à y after before while because which that this as but instead compared last has have had will new different now only every each a") {
		small[w] = true
	}
}

var rough = []string{"about", "around", "nearly", "almost", "roughly", "approximately", "some", "over", "under", "up to", "more than", "less than", "at least", "at most", "ca.", "circa", "etwa", "rund", "fast", "über", "~", "≈", "environ"}

const signs = "%‰€$£¥₹৳₺₽₩"

func digit(b byte) bool { return b >= '0' && b <= '9' }

// Figures finds the numbers of a text. Times, dates, version numbers and numbers inside of names are left out.
func Figures(s string) []Figure {
	out := []Figure{}
	for i := 0; i < len(s) && len(out) < 500; {
		if !digit(s[i]) {
			i++
			continue
		}
		from, seps := i, ""
		run := func() {
			for i < len(s) && digit(s[i]) {
				i++
			}
		}
		run()
		first := i - from
		for i < len(s) {
			r, n := utf8.DecodeRuneInString(s[i:])
			if (r == '.' || r == ',') && i+1 < len(s) && digit(s[i+1]) {
				seps += string(r)
				i++
				run()
				continue
			}
			if (r == ' ' || r == '\u00a0' || r == '\u202f' || r == '\'' || r == '’') && first <= 3 && !strings.ContainsAny(seps, ".,") && three(s[i+n:]) {
				seps += " "
				i += n + 3
				continue
			}
			break
		}
		if f, ok := figure(s, from, i, first, seps); ok {
			out = append(out, f)
			i = max(i, f.To)
		}
	}
	return out
}

func three(s string) bool {
	return len(s) >= 3 && digit(s[0]) && digit(s[1]) && digit(s[2]) && (len(s) == 3 || !digit(s[3]))
}

// partOfDate reports whether a run of digits belongs to a time, a date or a name.
func partOfDate(s string, from, to int) bool {
	before, bn := utf8.DecodeLastRuneInString(s[:from])
	after, _ := utf8.DecodeRuneInString(s[to:])
	left := from-bn > 0 && digit(s[from-bn-1])
	right := to+1 < len(s) && digit(s[to+1])
	switch {
	case unicode.IsLetter(before) && before != utf8.RuneError || before == '_' || before == '#' || before == '[' && after == ']':
		return true
	case before == ':' && left || after == ':' && right:
		return true
	case (before == '/' || before == '-') && after == before && left && right:
		return true
	case (before == '-' || before == '/' || before == '.') && left && partOfDateSide(s[:from-1], before, true):
		return true
	}
	return (after == '-' || after == '/') && right && partOfDateSide(s[to+1:], after, false)
}

// partOfDateSide looks for a second group of digits with the same separator.
func partOfDateSide(s string, sep rune, back bool) bool {
	if back {
		k := len(s)
		for k > 0 && digit(s[k-1]) {
			k--
		}
		return k > 1 && s[k-1] == byte(sep) && digit(s[k-2]) || sep != '.' && len(s)-k == 4
	}
	k := 0
	for k < len(s) && digit(s[k]) {
		k++
	}
	return k+1 < len(s) && s[k] == byte(sep) && digit(s[k+1])
}

func figure(s string, from, to, first int, seps string) (Figure, bool) {
	f := Figure{From: from, To: to}
	if to-from > 40 || partOfDate(s, from, to) {
		return f, false
	}
	raw := s[from:to]
	digits, decimals, point := strings.NewReplacer(" ", "", "\u00a0", "", "\u202f", "", "'", "", "’", "").Replace(raw), 0, ""
	dots, commas := strings.Count(seps, "."), strings.Count(seps, ",")
	sep := ","
	if dots > 0 {
		sep = "."
	}
	switch {
	case dots > 0 && commas > 0:
		point = "."
		if strings.LastIndex(digits, ",") > strings.LastIndex(digits, ".") {
			point = ","
		}
		if strings.Count(digits, point) > 1 {
			return f, false
		}
	case dots+commas == 1:
		tail := digits[strings.Index(digits, sep)+1:]
		switch {
		case len(tail) != 3 || first > 3 || digits[0] == '0' || strings.Contains(seps, " "):
			point = sep
		case sep == ".":
			point = sep
			f.Unsure = "“" + raw + "” can mean " + strings.ReplaceAll(raw, ".", ",") + " or " + raw
		}
	case dots+commas > 1:
		for i, g := range strings.Split(digits, sep) {
			if i == 0 && len(g) > 3 || i > 0 && len(g) != 3 {
				return f, false // a date or a version
			}
		}
	}
	if point != "" {
		decimals = len(digits) - strings.LastIndex(digits, point) - 1
	}
	whole := strings.NewReplacer(".", "", ",", "").Replace(digits)
	v, ok := new(big.Rat).SetString(whole)
	if !ok {
		return f, false
	}
	power := func(n int) *big.Rat {
		return new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil))
	}
	v.Quo(v, power(decimals))
	half := new(big.Rat).Quo(big.NewRat(1, 2), power(decimals))
	if z := len(whole) - len(strings.TrimRight(whole, "0")); decimals == 0 && z > 0 && z < len(whole) { // 412,300 may be rounded to hundreds
		half.Mul(half, power(min(z, 3)))
	}
	// what stands before
	left := strings.TrimRight(s[:from], " \u00a0")
	if r, n := utf8.DecodeLastRuneInString(left); (r == '-' || r == '−') && len(left) == from {
		l := left[:len(left)-n]
		if p, _ := utf8.DecodeLastRuneInString(l); l == "" || unicode.IsSpace(p) || p == '(' {
			v.Neg(v)
			f.From, left = len(l), strings.TrimRight(l, " \u00a0")
		}
	}
	if r, n := utf8.DecodeLastRuneInString(left); money[string(r)] != "" {
		f.Unit, f.From = money[string(r)], len(left)-n
		if r == '$' && strings.HasSuffix(left, "US$") {
			f.From -= 2
		}
	} else if w := lastWord(left); money[strings.ToLower(w)] != "" && w == strings.ToUpper(w) {
		f.Unit, f.From = money[strings.ToLower(w)], len(left)-len(w)
	}
	low := strings.TrimRight(strings.ToLower(clipLeft(s[:f.From], 24)), " \u00a0")
	for _, r := range rough {
		if t, ok := strings.CutSuffix(low, r); ok {
			p, _ := utf8.DecodeLastRuneInString(t)
			f.Rough = f.Rough || !unicode.IsLetter(p)
		}
	}
	// what stands after
	rest, at := s[to:], to
	scale := func(k int64) { v.Mul(v, big.NewRat(k, 1)); half.Mul(half, big.NewRat(k, 1)) }
	if f.Unit != "" && rest != "" && strings.IndexByte("kmM", rest[0]) >= 0 && !letterAt(rest, 1) {
		scale(map[bool]int64{true: 1e3, false: 1e6}[rest[0] == 'k'])
		rest, at = rest[1:], at+1
	}
	w, n := nextWord(rest)
	if m := scales[strings.ToLower(w)]; m > 0 {
		scale(m)
		rest, at = rest[n:], at+n
		if strings.HasPrefix(rest, ".") && len(w) <= 3 {
			rest, at = rest[1:], at+1
		}
		w, n = nextWord(rest)
	}
	l, close := strings.ToLower(w), n > 0 && n == len(w) && letterAt(w, 0)
	if close && units[l] == "" && money[l] == "" {
		return f, false // 21st, 1990s, 3D, 4x
	}
	year := seps == "" && len(raw) == 4 && raw >= "1500" && raw <= "2199" && f.Unit == ""
	switch {
	case f.Unit != "":
	case money[l] != "":
		f.Unit, at = money[l], at+n
	case units[l] != "" && (!year || close || w == "%"):
		f.Unit, at = units[l], at+n
	case l == "per" && strings.HasPrefix(strings.ToLower(strings.TrimLeft(rest[n:], " ")), "cent"):
		f.Unit = "%"
		at += strings.Index(strings.ToLower(rest), "cent") + 4
	case year:
		f.Year = true
	case w != "" && !small[l] && utf8.RuneCountInString(w) > 2:
		f.Unit, at = single(l), at+n
	}
	f.To = at
	f.Raw, f.Value, f.Half = s[f.From:f.To], v.RatString(), half.RatString()
	return f, true
}

// nextWord returns the word or sign after a number, and how many bytes it takes with the space before it.
func nextWord(s string) (string, int) {
	t := strings.TrimLeft(s, " \u00a0\u202f")
	if len(s)-len(t) > 3 {
		return "", 0
	}
	n := 0
	for n < len(t) {
		r, k := utf8.DecodeRuneInString(t[n:])
		sign := strings.ContainsRune(signs, r)
		if !(unicode.IsLetter(r) || unicode.IsMark(r) || n == 0 && (sign || r == '°') || n > 0 && (r == '²' || (r == '/' || r == '-') && letterAt(t, n+1))) {
			break
		}
		if n += k; sign {
			break
		}
	}
	if n == 0 {
		return "", 0
	}
	return t[:n], len(s) - len(t) + n
}

func letterAt(s string, i int) bool {
	if i >= len(s) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	return unicode.IsLetter(r)
}

func clipLeft(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for s != "" && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

func lastWord(s string) string {
	i := strings.LastIndexFunc(s, func(r rune) bool { return !unicode.IsLetter(r) })
	if i < 0 {
		return s
	}
	_, n := utf8.DecodeRuneInString(s[i:])
	return s[i+n:]
}

func single(w string) string {
	switch {
	case strings.HasSuffix(w, "ies") && len(w) > 4:
		return w[:len(w)-3] + "y"
	case strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && len(w) > 3:
		return w[:len(w)-1]
	}
	return w
}

// Best chooses the figure that a sentence is about: money and shares first, then one with a unit, and never a year.
func Best(fs []Figure) *Figure {
	mark := func(f *Figure) int {
		switch {
		case isMoney[f.Unit] || f.Unit == "%":
			return 2
		case f.Unit != "":
			return 1
		}
		return 0
	}
	var best *Figure
	for i := range fs {
		if f := &fs[i]; !f.Year && (best == nil || mark(f) > mark(best)) {
			best = f
		}
	}
	return best
}

// Differ compares two figures. It says no when they count different things, or when rounding or a word like “about” can explain the distance.
func Differ(a, b Figure) bool {
	if a.Unit != b.Unit || a.Unsure != "" || b.Unsure != "" || a.Year || b.Year {
		return false
	}
	d := new(big.Rat).Sub(a.Rat(), b.Rat())
	d.Abs(d)
	room := new(big.Rat) // the coarser of the two decides
	for _, f := range []Figure{a, b} {
		if h, ok := new(big.Rat).SetString(f.Half); ok && h.Cmp(room) > 0 {
			room.Set(h)
		}
		if v := f.Rat(); f.Rough {
			if v = v.Mul(v.Abs(v), big.NewRat(1, 20)); v.Cmp(room) > 0 {
				room.Set(v)
			}
		}
	}
	return d.Cmp(room) > 0
}
