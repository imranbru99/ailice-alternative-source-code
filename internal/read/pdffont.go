package read

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/unicode/norm"
)

type font struct {
	wide   bool // codes of two bytes
	to     map[int]string
	bytes1 map[int]bool // one-byte codes of a mixed font
	w      map[int]float64
	dw     float64
	table  *charmap.Charmap
	diff   map[int]string
}

func (p *pdf) font(v any) *font {
	r, isRef := v.(ref)
	if f := p.fonts[r]; isRef && f != nil {
		return f
	}
	f := &font{to: map[int]string{}, bytes1: map[int]bool{}, w: map[int]float64{}, dw: 500, table: charmap.Windows1252, diff: map[int]string{}}
	if isRef {
		p.fonts[r] = f
	}
	d, ok := p.get(v).(dict)
	if !ok {
		return f
	}
	if d["Subtype"] == name("Type0") {
		f.wide, f.dw = true, 1000
		if a, ok := p.get(d["DescendantFonts"]).(array); ok && len(a) > 0 {
			if g, ok := p.get(a[0]).(dict); ok {
				f.dw = p.num(g["DW"], 1000)
				if ws, ok := p.get(g["W"]).(array); ok {
					p.widths(f, ws)
				}
			}
		}
	} else {
		first := int(p.num(d["FirstChar"], 0))
		if ws, ok := p.get(d["Widths"]).(array); ok {
			for i, w := range ws {
				p.step(1)
				f.w[first+i] = p.num(w, 500)
			}
		}
		switch e := p.get(d["Encoding"]).(type) {
		case name:
			if e == "MacRomanEncoding" {
				f.table = charmap.Macintosh
			}
		case dict:
			if e["BaseEncoding"] == name("MacRomanEncoding") {
				f.table = charmap.Macintosh
			}
			if a, ok := p.get(e["Differences"]).(array); ok {
				n := 0
				for _, x := range a {
					p.step(1)
					switch x := p.get(x).(type) {
					case float64:
						n = int(x)
					case name:
						f.diff[n] = glyph(string(x))
						n++
					}
				}
			}
		}
	}
	if s, ok := p.get(d["ToUnicode"]).(stream); ok {
		p.cmap(f, p.data(s))
	}
	return f
}

func (p *pdf) widths(f *font, a array) {
	for i := 0; i+1 < len(a); {
		p.step(1)
		first := int(p.num(a[i], 0))
		if l, ok := p.get(a[i+1]).(array); ok {
			for k, w := range l {
				p.step(1)
				f.w[first+k] = p.num(w, 1000)
			}
			i += 2
			continue
		}
		if i+2 >= len(a) {
			return
		}
		last, w := int(p.num(a[i+1], 0)), p.num(a[i+2], 1000)
		for k := first; k <= last && k < 65536 && k >= 0; k++ {
			p.step(1)
			f.w[k] = w
		}
		i += 3
	}
}

func code(s string) int {
	n := 0
	for i := 0; i < len(s) && i < 4; i++ {
		n = n<<8 | int(s[i])
	}
	return n
}

// cmap reads which letters belong to the codes of a font.
func (p *pdf) cmap(f *font, b []byte) {
	x := &lexer{b: b, p: p}
	args := []any{}
	ones, twos := false, false
	for {
		v := x.value(0)
		if v == nil {
			break
		}
		o, ok := v.(op)
		if !ok {
			if len(args) < 100000 {
				args = append(args, v)
			}
			continue
		}
		str := func(i int) string { s, _ := args[i].(string); return s }
		switch o {
		case "endcodespacerange":
			for i := 0; i+1 < len(args); i += 2 {
				ones, twos = ones || len(str(i)) == 1, twos || len(str(i)) == 2
			}
		case "endbfchar":
			for i := 0; i+1 < len(args); i += 2 {
				f.to[code(str(i))] = utf16be(str(i + 1))
			}
		case "endbfrange":
			for i := 0; i+2 < len(args); i += 3 {
				lo, hi := code(str(i)), code(str(i+1))
				if l, ok := args[i+2].(array); ok {
					for k, v := range l {
						p.step(1)
						s, _ := v.(string)
						f.to[lo+k] = utf16be(s)
					}
					continue
				}
				r := []rune(utf16be(str(i + 2)))
				if len(r) == 0 {
					continue
				}
				for k := lo; k <= hi && k-lo < 65536; k++ {
					p.step(1)
					c := append([]rune{}, r...)
					c[len(c)-1] += rune(k - lo)
					f.to[k] = string(c)
				}
			}
		}
		if strings.HasPrefix(string(o), "begin") || strings.HasPrefix(string(o), "end") {
			args = args[:0]
		}
	}
	if f.wide && ones && !twos {
		f.wide = false
	}
}

type letter struct {
	s     string
	w     float64 // in thousandths of the size
	space bool    // the code 32, to which the word spacing applies
}

func (p *pdf) letters(f *font, s string) []letter {
	out := []letter{}
	n := 1
	if f.wide {
		n = 2
	}
	for i := 0; i+n <= len(s); i += n {
		p.step(1)
		c := code(s[i : i+n])
		w, ok := f.w[c]
		if !ok {
			w = f.dw
		}
		t, ok := f.to[c]
		if !ok || t == "\x00" || t == "\ufffd" {
			t = f.diff[c]
			if t == "" && !f.wide {
				if r := f.table.DecodeByte(byte(c)); r != '\ufffd' && r >= ' ' {
					t = string(r)
				}
			}
		}
		if r, n := utf8.DecodeRuneInString(t); r >= 0xfb00 && r <= 0xfb06 && n == len(t) {
			t = norm.NFKC.String(t)
		}
		p.seen++
		if t == "" {
			p.lost++
		}
		out = append(out, letter{t, w, n == 1 && c == 32})
	}
	return out
}

var glyphs = map[string]string{"space": " ", "exclam": "!", "quotedbl": `"`, "numbersign": "#", "dollar": "$", "percent": "%", "ampersand": "&", "quotesingle": "'", "parenleft": "(", "parenright": ")", "asterisk": "*", "plus": "+", "comma": ",", "hyphen": "-", "minus": "−", "period": ".", "slash": "/", "zero": "0", "one": "1", "two": "2", "three": "3", "four": "4", "five": "5", "six": "6", "seven": "7", "eight": "8", "nine": "9", "colon": ":", "semicolon": ";", "less": "<", "equal": "=", "greater": ">", "question": "?", "at": "@", "bracketleft": "[", "backslash": `\`, "bracketright": "]", "underscore": "_", "braceleft": "{", "bar": "|", "braceright": "}", "quoteleft": "‘", "quoteright": "’", "quotedblleft": "“", "quotedblright": "”", "quotedblbase": "„", "endash": "–", "emdash": "—", "bullet": "•", "ellipsis": "…", "fi": "fi", "fl": "fl", "ff": "ff", "ffi": "ffi", "ffl": "ffl", "germandbls": "ß", "ae": "æ", "AE": "Æ", "oe": "œ", "OE": "Œ", "oslash": "ø", "Oslash": "Ø", "dotlessi": "ı", "Euro": "€", "sterling": "£", "yen": "¥", "cent": "¢", "section": "§", "paragraph": "¶", "copyright": "©", "registered": "®", "trademark": "™", "degree": "°", "plusminus": "±", "multiply": "×", "divide": "÷", "mu": "µ", "guillemotleft": "«", "guillemotright": "»", "periodcentered": "·", "eth": "ð", "thorn": "þ", "lslash": "ł", "Lslash": "Ł", "nbspace": " "}

var marks = map[string]string{"acute": "\u0301", "grave": "\u0300", "circumflex": "\u0302", "dieresis": "\u0308", "tilde": "\u0303", "ring": "\u030a", "cedilla": "\u0327", "caron": "\u030c", "macron": "\u0304", "ogonek": "\u0328", "breve": "\u0306", "dotaccent": "\u0307", "hungarumlaut": "\u030b"}

func glyph(s string) string {
	s, _, _ = strings.Cut(s, ".")
	if g, ok := glyphs[s]; ok {
		return g
	}
	if len(s) == 1 {
		return s
	}
	for _, pre := range []string{"uni", "u"} {
		if h, ok := strings.CutPrefix(s, pre); ok && len(h) >= 4 && len(h) <= 6 {
			if n, err := strconv.ParseUint(h, 16, 32); err == nil && n < 0x110000 {
				return string(rune(n))
			}
		}
	}
	if len(s) > 1 {
		if m, ok := marks[s[1:]]; ok {
			return norm.NFC.String(s[:1] + m)
		}
	}
	return ""
}

type matrix [6]float64

func (m matrix) mul(n matrix) matrix {
	return matrix{m[0]*n[0] + m[1]*n[2], m[0]*n[1] + m[1]*n[3], m[2]*n[0] + m[3]*n[2], m[2]*n[1] + m[3]*n[3], m[4]*n[0] + m[5]*n[2] + n[4], m[4]*n[1] + m[5]*n[3] + n[5]}
}

// writer puts the letters of a page into lines and paragraphs.
type writer struct {
	b              *builder
	p              *pdf
	cur            strings.Builder
	any            bool
	x, y, size     float64 // where the last letter ended
	startX         float64
	ctm            matrix
	stack          []matrix
	tm, line       matrix
	f              *font
	fs, tc, tw, tl float64
	th, rise       float64
	from           int  // where the current line starts
	cols           bool // the line has wide gaps
}

func (w *writer) end() {
	w.newLine()
	s := w.cur.String()
	w.cur.Reset()
	w.any, w.from, w.cols = false, 0, false
	w.b.text("para", s)
}

// newLine finishes a line. A line with wide gaps is a row of a table and stands for itself.
func (w *writer) newLine() {
	s := w.cur.String()
	before, line := s[:w.from], visual(s[w.from:])
	w.cur.Reset()
	if w.cols {
		w.b.text("para", before)
		w.b.text("para", line)
	} else {
		w.cur.WriteString(before + line)
	}
	w.from, w.cols = w.cur.Len(), false
}

// visual brings words that are written from right to left back into reading order. A page stores them as they are drawn, from the left.
func visual(s string) string {
	if !strings.ContainsFunc(s, rtl) {
		return s
	}
	s = norm.NFKC.String(s)
	r := []rune(s)
	for i := 0; i < len(r); {
		if !rtl(r[i]) {
			i++
			continue
		}
		last := i
		for k := i; k < len(r) && (rtl(r[k]) || r[k] == ' ' || unicode.IsMark(r[k])); k++ {
			if r[k] != ' ' {
				last = k
			}
		}
		slices.Reverse(r[i : last+1])
		i = last + 1
	}
	return string(r)
}

func rtl(r rune) bool {
	return r >= 0x0590 && r <= 0x08ff && !(r >= 0x0660 && r <= 0x0669) || r >= 0xfb1d && r <= 0xfdff || r >= 0xfe70 && r <= 0xfeff
}

func (w *writer) put(s string) {
	if w.f == nil {
		return
	}
	for _, l := range w.p.letters(w.f, s) {
		at := matrix{w.fs * w.th, 0, 0, w.fs, 0, w.rise}.mul(w.tm).mul(w.ctm)
		size := math.Hypot(at[2], at[3])
		adv := (l.w/1000*w.fs + w.tc) * w.th
		if l.space {
			adv += w.tw * w.th
		}
		if l.s != "" {
			w.place(at[4], at[5], size, l.s)
		}
		w.tm = matrix{1, 0, 0, 1, adv, 0}.mul(w.tm)
		e := w.tm.mul(w.ctm)
		w.x = e[4]
	}
}

func (w *writer) place(x, y, size float64, s string) {
	if w.any {
		big := math.Max(math.Max(size, w.size), .1)
		dy := math.Abs(y - w.y)
		switch {
		case dy > 1.9*big || math.Max(size, w.size) > 1.25*math.Min(size, w.size) && dy > .5*big:
			w.end()
		case dy > .5*big || x < w.x-big:
			w.newLine()
			t := w.cur.String()
			if t != "" && !strings.HasSuffix(t, " ") && !strings.HasSuffix(t, "-") {
				w.cur.WriteByte(' ')
			}
			w.from = w.cur.Len()
		case x > w.x+.18*big:
			w.cur.WriteByte(' ')
			w.cols = w.cols || x > w.x+1.4*big
		}
	}
	if w.cur.Len() < MaxText {
		w.cur.WriteString(s)
	}
	w.any, w.y, w.size = true, y, size
}

func (w *writer) run(b []byte, res dict, deep int) {
	if deep > 8 {
		return
	}
	one := matrix{1, 0, 0, 1, 0, 0}
	if deep == 0 {
		w.ctm, w.th = one, 1
	}
	w.tm, w.line = one, one
	fonts, _ := w.p.get(res["Font"]).(dict)
	forms, _ := w.p.get(res["XObject"]).(dict)
	x := &lexer{b: b, p: w.p}
	args := []any{}
	num := func(i int) float64 {
		if i < len(args) {
			f, _ := args[i].(float64)
			return f
		}
		return 0
	}
	str := func(i int) string {
		if i < len(args) {
			s, _ := args[i].(string)
			return s
		}
		return ""
	}
	next := func(tx, ty float64) { w.line = matrix{1, 0, 0, 1, tx, ty}.mul(w.line); w.tm = w.line }
	base := len(w.stack)
	for {
		v := x.value(0)
		if v == nil {
			break
		}
		o, ok := v.(op)
		if !ok {
			if _, stray := v.(end); !stray && len(args) < 5000 {
				args = append(args, v)
			}
			continue
		}
		switch o {
		case "q":
			if len(w.stack) < 500 {
				w.stack = append(w.stack, w.ctm)
			}
		case "Q":
			if len(w.stack) > base {
				w.ctm = w.stack[len(w.stack)-1]
				w.stack = w.stack[:len(w.stack)-1]
			}
		case "cm":
			w.ctm = matrix{num(0), num(1), num(2), num(3), num(4), num(5)}.mul(w.ctm)
		case "BT":
			w.tm, w.line = one, one
		case "Tf":
			if len(args) > 1 {
				n, _ := args[0].(name)
				w.f, w.fs = w.p.font(fonts[string(n)]), num(1)
			}
		case "Tc":
			w.tc = num(0)
		case "Tw":
			w.tw = num(0)
		case "Tz":
			w.th = num(0) / 100
		case "TL":
			w.tl = num(0)
		case "Ts":
			w.rise = num(0)
		case "Td":
			next(num(0), num(1))
		case "TD":
			w.tl = -num(1)
			next(num(0), num(1))
		case "Tm":
			w.line = matrix{num(0), num(1), num(2), num(3), num(4), num(5)}
			w.tm = w.line
		case "T*":
			next(0, -w.tl)
		case "Tj":
			w.put(str(0))
		case "'":
			next(0, -w.tl)
			w.put(str(0))
		case "\"":
			w.tw, w.tc = num(0), num(1)
			next(0, -w.tl)
			w.put(str(2))
		case "TJ":
			if len(args) > 0 {
				a, _ := args[0].(array)
				for _, v := range a {
					switch v := v.(type) {
					case string:
						w.put(v)
					case float64:
						w.tm = matrix{1, 0, 0, 1, -v / 1000 * w.fs * w.th, 0}.mul(w.tm)
					}
				}
			}
		case "ID": // a picture inside the page
			if k := bytesIndex(x.b[x.i:], "EI"); k >= 0 {
				x.i += k + 2
			} else {
				x.i = len(x.b)
			}
		case "Do":
			if len(args) > 0 {
				n, _ := args[0].(name)
				if s, ok := w.p.get(forms[string(n)]).(stream); ok && s.dict["Subtype"] == name("Form") {
					w.p.step(1000)
					save, r := w.ctm, res
					if a, ok := w.p.get(s.dict["Matrix"]).(array); ok && len(a) == 6 {
						var m matrix
						for i := range m {
							m[i] = w.p.num(a[i], 0)
						}
						w.ctm = m.mul(w.ctm)
					}
					if d, ok := w.p.get(s.dict["Resources"]).(dict); ok {
						r = d
					}
					w.run(w.p.data(s), r, deep+1)
					w.ctm = save
				}
			}
		}
		args = args[:0]
	}
	w.stack = w.stack[:min(base, len(w.stack))]
}

func bytesIndex(b []byte, s string) int {
	for i := 1; i+len(s) < len(b); i++ {
		if string(b[i:i+len(s)]) == s && white(b[i-1]) && white(b[i+len(s)]) {
			return i
		}
	}
	return -1
}
