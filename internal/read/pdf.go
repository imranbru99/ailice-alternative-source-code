package read

import (
	"bytes"
	"compress/zlib"
	"encoding/ascii85"
	"encoding/hex"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/encoding/charmap"
)

// The PDF reader takes the words out of a file and nothing else: no pictures, no scripts, no forms that are sent anywhere.
// It looks for the objects themselves and does not trust the table at the end of the file, so slightly damaged files work too.

type (
	name   string
	ref    int
	dict   map[string]any
	array  []any
	op     string // an operator in a page
	stream struct {
		dict
		raw []byte
	}
)

const (
	pdfPages = 2000
	pdfWork  = 60_000_000 // steps; a bound that does not depend on the speed of the machine
)

type stopWork struct{ why Refusal }

type pdf struct {
	raw   []byte
	at    map[int]int // object number → position
	objs  map[int]any
	left  int // bytes that may still be unpacked
	work  int
	fonts map[ref]*font
	busy  map[int]bool
	lost  int // letters without a known meaning
	seen  int // letters
}

func (p *pdf) step(n int) {
	if p.work -= n; p.work < 0 {
		panic(stopWork{"This PDF is built in a way that takes too long to read."})
	}
}

var objHead = regexp.MustCompile(`(\d{1,9})[ \t\r\n\f\x00]+\d{1,5}[ \t\r\n\f\x00]+obj`)

func pdfDoc(raw []byte) (d *Doc, err error) {
	p := &pdf{raw: raw, at: map[int]int{}, objs: map[int]any{}, left: maxUnpack, work: pdfWork, fonts: map[ref]*font{}, busy: map[int]bool{}}
	defer func() {
		if x := recover(); x != nil {
			d = nil
			if s, ok := x.(stopWork); ok {
				err = s.why
				return
			}
			err = Refusal("This PDF is damaged.") // a mistake of the reader never stops the server
		}
	}()
	return p.read()
}

func (p *pdf) read() (*Doc, error) {
	for _, m := range objHead.FindAllSubmatchIndex(p.raw, 200000) {
		n, _ := strconv.Atoi(string(p.raw[m[2]:m[3]]))
		p.at[n] = m[1]
	}
	if len(p.at) == 0 {
		return nil, Refusal("This PDF is damaged.")
	}
	trailer := dict{}
	for i := 0; ; {
		k := bytes.Index(p.raw[i:], []byte("trailer"))
		if k < 0 {
			break
		}
		i += k + 7
		x := &lexer{b: p.raw, i: i, p: p}
		if t, ok := x.value(0).(dict); ok {
			for k, v := range t {
				trailer[k] = v
			}
		}
	}
	nums := []int{}
	for n := range p.at {
		nums = append(nums, n)
	}
	slices.Sort(nums)
	inner := []stream{}
	for _, n := range nums {
		if s, ok := p.object(n).(stream); ok {
			switch s.dict["Type"] {
			case name("XRef"):
				for _, k := range []string{"Root", "Encrypt", "Info"} {
					if v, ok := s.dict[k]; ok {
						trailer[k] = v
					}
				}
			case name("ObjStm"):
				inner = append(inner, s)
			}
		}
	}
	if trailer["Encrypt"] != nil {
		return nil, Refusal("This PDF is protected by a password. Save a copy without protection.")
	}
	for _, s := range inner {
		p.unpackObjects(s)
	}
	b := &builder{}
	pages := []dict{}
	if root, ok := p.get(trailer["Root"]).(dict); ok {
		p.tree(root["Pages"], dict{}, map[ref]bool{}, 0, &pages)
	}
	if len(pages) == 0 { // the table of contents is lost: take the pages in the order of their numbers
		nums = nums[:0]
		for n := range p.objs {
			nums = append(nums, n)
		}
		slices.Sort(nums)
		for _, n := range nums {
			if d, ok := p.objs[n].(dict); ok && d["Type"] == name("Page") {
				pages = append(pages, d)
			}
		}
	}
	if info, ok := p.get(trailer["Info"]).(dict); ok {
		if s, ok := p.get(info["Title"]).(string); ok {
			b.doc.Title = docString(s)
		}
	}
	for i, pg := range pages {
		if i >= pdfPages || b.doc.Cut {
			b.doc.Cut = true
			break
		}
		b.page = i + 1
		b.para = 0
		w := &writer{b: b, p: p}
		var content bytes.Buffer
		switch c := p.get(pg["Contents"]).(type) {
		case stream:
			content.Write(p.data(c))
		case array:
			for _, x := range c {
				if s, ok := p.get(x).(stream); ok {
					content.Write(p.data(s))
					content.WriteByte('\n')
				}
			}
		}
		w.run(content.Bytes(), p.resources(pg), 0)
		w.end()
	}
	b.page = 0
	if p.seen > 0 && p.lost*5 > p.seen {
		b.doc.Note = "Many letters of this PDF have no meaning that a program can read. Text recognition is needed first."
		return nil, Refusal(b.doc.Note)
	}
	return b.done("pdf")
}

func (p *pdf) resources(pg dict) dict { d, _ := p.get(pg["Resources"]).(dict); return d }

func (p *pdf) tree(v any, up dict, seen map[ref]bool, deep int, out *[]dict) {
	if deep > 60 || len(*out) > pdfPages {
		return
	}
	if r, ok := v.(ref); ok {
		if seen[r] {
			return
		}
		seen[r] = true
	}
	d, ok := p.get(v).(dict)
	if !ok {
		return
	}
	n := dict{}
	for k, v := range d {
		n[k] = v
	}
	if n["Resources"] == nil && up["Resources"] != nil {
		n["Resources"] = up["Resources"]
	}
	if kids, ok := p.get(n["Kids"]).(array); ok {
		for _, k := range kids {
			p.step(1)
			p.tree(k, n, seen, deep+1, out)
		}
		return
	}
	*out = append(*out, n)
}

func (p *pdf) object(n int) any {
	if o, ok := p.objs[n]; ok {
		return o
	}
	at, ok := p.at[n]
	if !ok || p.busy[n] {
		return nil
	}
	p.busy[n] = true
	defer delete(p.busy, n)
	x := &lexer{b: p.raw, i: at, p: p}
	v := x.value(0)
	if d, ok := v.(dict); ok {
		x.space()
		if bytes.HasPrefix(x.b[x.i:], []byte("stream")) {
			i := x.i + 6
			if i < len(x.b) && x.b[i] == '\r' {
				i++
			}
			if i < len(x.b) && x.b[i] == '\n' {
				i++
			}
			end := -1
			if l, ok := p.get(d["Length"]).(float64); ok && l >= 0 && i+int(l) <= len(x.b) {
				if rest := x.b[i+int(l):]; bytes.HasPrefix(bytes.TrimLeft(rest[:min(len(rest), 20)], "\r\n \t"), []byte("endstream")) {
					end = i + int(l)
				}
			}
			if end < 0 {
				if k := bytes.Index(x.b[i:], []byte("endstream")); k >= 0 {
					end = i + k
				} else {
					end = len(x.b)
				}
			}
			v = stream{d, x.b[i:end]}
		}
	}
	p.objs[n] = v
	return v
}

func (p *pdf) get(v any) any {
	for range 20 {
		r, ok := v.(ref)
		if !ok {
			return v
		}
		v = p.object(int(r))
	}
	return nil
}

func (p *pdf) unpackObjects(s stream) {
	b := p.data(s)
	n, _ := p.get(s.dict["N"]).(float64)
	first, _ := p.get(s.dict["First"]).(float64)
	x := &lexer{b: b, p: p}
	for range min(int(n), 100000) {
		num, ok1 := x.value(0).(float64)
		off, ok2 := x.value(0).(float64)
		if !ok1 || !ok2 {
			return
		}
		at := int(first) + int(off)
		if at < 0 || at >= len(b) {
			continue
		}
		if _, there := p.at[int(num)]; !there {
			p.objs[int(num)] = (&lexer{b: b, i: at, p: p}).value(0)
		}
	}
}

// data unpacks a stream. Damaged parts end the text at that point; they are no reason to give up the file.
func (p *pdf) data(s stream) []byte {
	b := s.raw
	fs, ps := []any{}, []any{}
	switch f := p.get(s.dict["Filter"]).(type) {
	case name:
		fs = append(fs, f)
	case array:
		fs = f
	}
	switch f := p.get(s.dict["DecodeParms"]).(type) {
	case dict:
		ps = append(ps, f)
	case array:
		ps = f
	}
	if len(fs) > 4 {
		return nil
	}
	for i, f := range fs {
		switch p.get(f) {
		case name("FlateDecode"), name("Fl"):
			z, err := zlib.NewReader(bytes.NewReader(b))
			if err != nil {
				return nil
			}
			out, _ := io.ReadAll(io.LimitReader(z, int64(p.left)+1))
			if p.left -= len(out); p.left < 0 {
				panic(stopWork{tooBig})
			}
			b = out
			if i < len(ps) {
				if d, ok := p.get(ps[i]).(dict); ok {
					b = p.predict(b, d)
				}
			}
		case name("ASCIIHexDecode"), name("AHx"):
			h, _, _ := bytes.Cut(b, []byte(">"))
			h = bytes.Join(bytes.Fields(h), nil)
			out := make([]byte, hex.DecodedLen(len(h)))
			n, _ := hex.Decode(out, h)
			b = out[:n]
		case name("ASCII85Decode"), name("A85"):
			h, _, _ := bytes.Cut(bytes.TrimPrefix(bytes.TrimSpace(b), []byte("<~")), []byte("~>"))
			b, _ = io.ReadAll(ascii85.NewDecoder(bytes.NewReader(h)))
		default:
			return nil
		}
	}
	return b
}

func (p *pdf) num(v any, or float64) float64 {
	if f, ok := p.get(v).(float64); ok {
		return f
	}
	return or
}

func (p *pdf) predict(b []byte, d dict) []byte {
	kind := int(p.num(d["Predictor"], 1))
	if kind < 10 {
		return b
	}
	bits, colors, cols := int(p.num(d["BitsPerComponent"], 8)), int(p.num(d["Colors"], 1)), int(p.num(d["Columns"], 1))
	if bits < 1 || bits > 16 || colors < 1 || colors > 32 || cols < 1 || cols > 1<<20 {
		return nil
	}
	bpp, w := max(1, bits*colors/8), (bits*colors*cols+7)/8
	out, prev := make([]byte, 0, len(b)), make([]byte, w)
	for len(b) > 1 {
		t, row := b[0], b[1:min(len(b), w+1)]
		b = b[1+len(row):]
		for i := range row {
			var l, u, c byte
			u = prev[i]
			if i >= bpp {
				l, c = row[i-bpp], prev[i-bpp]
			}
			switch t {
			case 1:
				row[i] += l
			case 2:
				row[i] += u
			case 3:
				row[i] += byte((int(l) + int(u)) / 2)
			case 4:
				q := int(l) + int(u) - int(c)
				a, e, g := abs(q-int(l)), abs(q-int(u)), abs(q-int(c))
				switch {
				case a <= e && a <= g:
					row[i] += l
				case e <= g:
					row[i] += u
				default:
					row[i] += c
				}
			}
		}
		out = append(out, row...)
		copy(prev, row)
	}
	return out
}

func abs(n int) int { return max(n, -n) }

// lexer reads values.
type lexer struct {
	b []byte
	i int
	p *pdf
}

func white(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' || c == 0
}
func delim(c byte) bool { return strings.IndexByte("()<>[]{}/%", c) >= 0 }

func (x *lexer) space() {
	for x.i < len(x.b) {
		if c := x.b[x.i]; c == '%' {
			for x.i < len(x.b) && x.b[x.i] != '\n' && x.b[x.i] != '\r' {
				x.i++
			}
		} else if !white(c) {
			return
		}
		x.i++
	}
}

type end byte

// value reads the next value, or an operator, or end when a list is closed. At the end of the text it returns nil.
func (x *lexer) value(deep int) any {
	at := x.i
	defer func() { x.p.step(1 + (x.i-at)/8) }()
	if deep > 60 {
		panic(stopWork{"This PDF is nested too deeply."})
	}
	x.space()
	if x.i >= len(x.b) {
		return nil
	}
	c := x.b[x.i]
	switch {
	case c == '/':
		x.i++
		s := x.word()
		if strings.Contains(s, "#") {
			var b strings.Builder
			for i := 0; i < len(s); i++ {
				if s[i] == '#' && i+2 < len(s) {
					if n, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
						b.WriteByte(byte(n))
						i += 2
						continue
					}
				}
				b.WriteByte(s[i])
			}
			s = b.String()
		}
		return name(s)
	case c == '(':
		return x.str()
	case c == '<':
		if x.i+1 < len(x.b) && x.b[x.i+1] == '<' {
			x.i += 2
			d := dict{}
			for {
				k := x.value(deep + 1)
				n, ok := k.(name)
				if !ok {
					return d
				}
				v := x.value(deep + 1)
				if _, ok := v.(end); ok || v == nil {
					return d
				}
				d[string(n)] = v
			}
		}
		x.i++
		h := []byte{}
		for x.i < len(x.b) && x.b[x.i] != '>' {
			if !white(x.b[x.i]) {
				h = append(h, x.b[x.i])
			}
			x.i++
		}
		x.i++
		if len(h)%2 == 1 {
			h = append(h, '0')
		}
		out := make([]byte, len(h)/2)
		n, _ := hex.Decode(out, h)
		return string(out[:n])
	case c == '>':
		x.i++
		if x.i < len(x.b) && x.b[x.i] == '>' {
			x.i++
		}
		return end('>')
	case c == '[':
		x.i++
		a := array{}
		for {
			v := x.value(deep + 1)
			if _, ok := v.(end); ok || v == nil {
				return a
			}
			a = append(a, v)
		}
	case c == ']', c == ')', c == '{', c == '}':
		x.i++
		return end(c)
	}
	w := x.word()
	if w == "" {
		x.i++
		return op("?")
	}
	if f, ok := number(w); ok {
		if f >= 0 && f == math.Trunc(f) && f < 1e9 { // perhaps "12 0 R"
			save := x.i
			x.space()
			if g := x.word(); g != "" && len(g) < 6 && strings.Trim(g, "0123456789") == "" {
				x.space()
				if x.i < len(x.b) && x.b[x.i] == 'R' && (x.i+1 == len(x.b) || white(x.b[x.i+1]) || delim(x.b[x.i+1])) {
					x.i++
					return ref(int(f))
				}
			}
			x.i = save
		}
		return f
	}
	switch w {
	case "true":
		return true
	case "false":
		return false
	}
	return op(w)
}

func number(w string) (float64, bool) {
	if c := w[0]; c != '-' && c != '+' && c != '.' && (c < '0' || c > '9') {
		return 0, false
	}
	f, err := strconv.ParseFloat(w, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, err == nil
	}
	return f, true
}

func (x *lexer) word() string {
	from := x.i
	for x.i < len(x.b) && !white(x.b[x.i]) && !delim(x.b[x.i]) {
		x.i++
	}
	return string(x.b[from:x.i])
}

func (x *lexer) str() string {
	x.i++
	out, deep := []byte{}, 1
	for x.i < len(x.b) {
		c := x.b[x.i]
		x.i++
		switch c {
		case '(':
			deep++
		case ')':
			if deep--; deep == 0 {
				return string(out)
			}
		case '\\':
			if x.i >= len(x.b) {
				return string(out)
			}
			c = x.b[x.i]
			x.i++
			switch c {
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			case 'b':
				c = '\b'
			case 'f':
				c = '\f'
			case '\r':
				if x.i < len(x.b) && x.b[x.i] == '\n' {
					x.i++
				}
				continue
			case '\n':
				continue
			case '0', '1', '2', '3', '4', '5', '6', '7':
				n := int(c - '0')
				for k := 0; k < 2 && x.i < len(x.b) && x.b[x.i] >= '0' && x.b[x.i] <= '7'; k++ {
					n = n*8 + int(x.b[x.i]-'0')
					x.i++
				}
				c = byte(n)
			}
		}
		out = append(out, c)
	}
	return string(out)
}

func utf16be(s string) string {
	u := make([]uint16, 0, len(s)/2)
	for i := 0; i+1 < len(s); i += 2 {
		u = append(u, uint16(s[i])<<8|uint16(s[i+1]))
	}
	return string(utf16.Decode(u))
}

func docString(s string) string {
	switch {
	case strings.HasPrefix(s, "\xfe\xff"):
		return utf16be(s[2:])
	case strings.HasPrefix(s, "\xef\xbb\xbf"):
		return s[3:]
	}
	out, _ := charmap.Windows1252.NewDecoder().String(s)
	return out
}
