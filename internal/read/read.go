// Package read turns pages and files into plain text with exact places. Everything it returns is data:
// it runs nothing, follows nothing, and stops at fixed limits.
package read

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"mime"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/transform"
)

// Limits of one source.
const (
	MaxRaw    = 5 << 20 // bytes of a page or file as it arrives
	MaxText   = 1 << 20 // bytes of text that are kept
	MaxBlocks = 20000
	maxUnpack = 40 << 20 // bytes that may come out of a packed file, all parts together
)

// Refusal explains to people why something could not be read.
type Refusal string

func (r Refusal) Error() string { return string(r) }

// Block is one paragraph, heading, line or table row. From and To are byte positions in the text.
type Block struct {
	Kind  string `json:"k"` // head, para, item, line, row
	From  int    `json:"f"`
	To    int    `json:"t"`
	N     int    `json:"n"`           // number of the paragraph, line or row, counted from 1
	Page  int    `json:"p,omitempty"` // in files with pages
	Table int    `json:"b,omitempty"` // number of the table
	Head  int    `json:"h,omitempty"` // for rows: 1 + index of the block with the column names
	Name  string `json:"m,omitempty"` // name of the sheet
}

// Link is an address found on a page.
type Link struct{ Text, Href string }

// Doc is a source that has been read.
type Doc struct {
	Kind    string // page, text, table, pdf, word, sheet
	Title   string
	Charset string
	Dated   string // the date the page gives for itself, YYYY-MM-DD
	Text    string
	Blocks  []Block
	Links   []Link
	Cut     bool   // there was more than the limit allows
	Note    string // a warning for people
}

type builder struct {
	doc  Doc
	b    strings.Builder
	para int
	page int
	tab  int
}

// Clean removes characters that are not text: control characters, signs that turn the reading direction around, and invisible fillers.
// Joiners stay, because emoji and several scripts need them.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == utf8.RuneError, unicode.IsControl(r), r >= '\u202a' && r <= '\u202e', r >= '\u2066' && r <= '\u2069', r == '\ufeff', r == '\u00ad', r == '\u200b', r == '\u2060',
			r >= 0xE0000 && r <= 0xE007F, r >= 0xE000 && r <= 0xF8FF:
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
}

// squeeze makes one line of a text.
func squeeze(s string) string {
	return strings.Join(strings.Fields(Clean(strings.ReplaceAll(s, "\u00a0", " "))), " ")
}

func (b *builder) full() bool {
	if b.b.Len() >= MaxText || len(b.doc.Blocks) >= MaxBlocks {
		b.doc.Cut = true
		return true
	}
	return false
}

// add appends a block whose text is already clean. It returns 1 + its index, or 0.
func (b *builder) add(x Block, s string) int {
	if s == "" || b.full() {
		return 0
	}
	if room := MaxText - b.b.Len(); len(s) > room {
		s, b.doc.Cut = clip(s, room), true
		if s == "" {
			return 0
		}
	}
	x.From = b.b.Len()
	b.b.WriteString(s)
	x.To, x.Page = b.b.Len(), b.page
	b.b.WriteByte('\n')
	b.doc.Blocks = append(b.doc.Blocks, x)
	return len(b.doc.Blocks)
}

func (b *builder) text(kind, s string) {
	if s = squeeze(s); s != "" {
		b.para++
		b.add(Block{Kind: kind, N: b.para}, s)
	}
}

// rows appends a table. The first row names the columns when head is true.
func (b *builder) rows(name string, rows [][]string, head bool) {
	b.tab++
	h := 0
	for i, r := range rows {
		cells, any := make([]string, len(r)), false
		for j, c := range r {
			cells[j] = squeeze(c)
			any = any || cells[j] != ""
		}
		if !any {
			continue
		}
		at := b.add(Block{Kind: "row", N: i + 1, Table: b.tab, Head: h, Name: name}, strings.Join(cells, "\t"))
		if head && h == 0 {
			h = at
		}
	}
}

func (b *builder) done(kind string) (*Doc, error) {
	b.doc.Kind, b.doc.Text = kind, b.b.String()
	b.doc.Title = clipRunes(squeeze(b.doc.Title), 200)
	if strings.TrimSpace(b.doc.Text) == "" {
		if b.doc.Note != "" {
			return nil, Refusal(b.doc.Note)
		}
		return nil, Refusal("No text was found in it. Scanned pictures of pages need text recognition first.")
	}
	return &b.doc, nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n])) + "…"
	}
	return s
}

// Any reads a page or a file. The first bytes count more than the name and more than what a server claims.
func Any(name, ctype string, raw []byte) (*Doc, error) {
	if len(raw) == 0 {
		return nil, Refusal("It is empty.")
	}
	if len(raw) > MaxRaw {
		return nil, Refusal("It is larger than 5 MB.")
	}
	mt, _, _ := mime.ParseMediaType(ctype)
	ext := strings.ToLower(path.Ext(name))
	head := raw[:min(len(raw), 1024)]
	var d *Doc
	var err error
	switch {
	case bytes.Contains(head, []byte("%PDF-")):
		d, err = pdfDoc(raw)
	case bytes.HasPrefix(raw, []byte("PK\x03\x04")):
		d, err = packed(raw)
	case ext == ".html" || ext == ".htm" || mt == "text/html" || mt == "application/xhtml+xml" || ext == "" && mt == "" && looksHTML(head):
		d, err = htmlDoc(raw, ctype)
	case ext == ".csv" || ext == ".tsv" || mt == "text/csv" || mt == "text/tab-separated-values":
		d, err = csvDoc(raw, ctype)
	case ext == ".txt" || ext == ".md" || ext == ".markdown" || ext == ".log" || ext == ".json" || strings.HasPrefix(mt, "text/") || mt == "application/json" || ext == "" && mt == "":
		d, err = textDoc(raw, ctype)
	default:
		return nil, Refusal("This kind of file is not read. Use a web page, PDF, Word (.docx), Excel (.xlsx), CSV, Markdown or plain text.")
	}
	if err != nil {
		return nil, err
	}
	if d.Title == "" {
		d.Title = clipRunes(squeeze(path.Base(strings.ReplaceAll(name, `\`, "/"))), 200)
		if d.Title == "." || d.Title == "/" {
			d.Title = ""
		}
	}
	return d, nil
}

func looksHTML(b []byte) bool {
	s := strings.ToLower(string(b))
	return strings.Contains(s, "<html") || strings.Contains(s, "<!doctype html")
}

// decode turns bytes into text. Bytes that are valid UTF-8 with letters outside ASCII are UTF-8, whatever is declared.
func decode(raw []byte, ctype string, page bool) (string, string, error) {
	switch {
	case bytes.HasPrefix(raw, []byte("\xef\xbb\xbf")):
		return string(raw[3:]), "utf-8", nil
	case bytes.HasPrefix(raw, []byte("\xff\xfe")), bytes.HasPrefix(raw, []byte("\xfe\xff")):
		return with(raw[2:], map[bool]string{true: "utf-16le", false: "utf-16be"}[raw[0] == 0xff])
	}
	ascii := !bytes.ContainsFunc(raw, func(r rune) bool { return r >= 0x80 })
	if utf8.Valid(raw) && !ascii {
		return string(raw), "utf-8", nil
	}
	name := ""
	if page {
		_, name, _ = charset.DetermineEncoding(raw[:min(len(raw), 1024)], ctype)
	} else if _, p, err := mime.ParseMediaType(ctype); err == nil {
		name = p["charset"]
	}
	if e, err := htmlindex.Get(name); err != nil || name == "" {
		name = "windows-1252"
	} else if n, err := htmlindex.Name(e); err == nil {
		name = n
	}
	if name == "utf-8" && !utf8.Valid(raw) {
		name = "windows-1252"
	}
	if name == "utf-8" || ascii && name == "windows-1252" {
		return string(raw), "utf-8", nil
	}
	return with(raw, name)
}

func with(raw []byte, name string) (string, string, error) {
	e, err := htmlindex.Get(name)
	if err != nil {
		return "", "", Refusal("Its character encoding is not known.")
	}
	b, err := io.ReadAll(io.LimitReader(transform.NewReader(bytes.NewReader(raw), e.NewDecoder()), 4*MaxRaw))
	if err != nil {
		return "", "", Refusal("Its characters are damaged.")
	}
	return string(b), name, nil
}

func plain(raw []byte, ctype string) (string, string, error) {
	s, cs, err := decode(raw, ctype, false)
	if err != nil {
		return "", "", err
	}
	if n := strings.Count(s, "\x00"); n > 0 && n > len(s)/1000 {
		return "", "", Refusal("This is not a text file.")
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"), cs, nil
}

func textDoc(raw []byte, ctype string) (*Doc, error) {
	s, cs, err := plain(raw, ctype)
	if err != nil {
		return nil, err
	}
	b := &builder{}
	b.doc.Charset = cs
	n := 0
	for l := range strings.SplitSeq(s, "\n") {
		n++
		if l = strings.TrimSpace(Clean(l)); l != "" {
			kind := "line"
			if strings.HasPrefix(l, "# ") || strings.HasPrefix(l, "## ") || strings.HasPrefix(l, "### ") {
				kind = "head"
			}
			if kind == "head" && b.doc.Title == "" {
				b.doc.Title = strings.TrimLeft(l, "# ")
			}
			b.add(Block{Kind: kind, N: n}, l)
		}
		if b.doc.Cut {
			break
		}
	}
	return b.done("text")
}

func csvDoc(raw []byte, ctype string) (*Doc, error) {
	s, cs, err := plain(raw, ctype)
	if err != nil {
		return nil, err
	}
	b := &builder{}
	b.doc.Charset = cs
	first, _, _ := strings.Cut(s, "\n")
	sep, most := ',', 0
	for _, c := range []rune{',', ';', '\t', '|'} {
		if n := strings.Count(first, string(c)); n > most {
			sep, most = c, n
		}
	}
	r := csv.NewReader(strings.NewReader(s))
	r.Comma, r.LazyQuotes, r.FieldsPerRecord = sep, true, -1
	rows, size := [][]string{}, 0
	for size < MaxText && len(rows) < MaxBlocks {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, Refusal("This table is damaged near line " + fmt.Sprint(len(rows)+1) + ".")
		}
		for _, c := range rec {
			size += len(c) + 1
		}
		rows = append(rows, rec)
	}
	b.rows("", rows, true)
	return b.done("table")
}

// Place names a stretch of the text for people, for example "page 3, paragraph 2".
func (d *Doc) Place(from, to int) string { return Place(d.Text, d.Blocks, from, to) }

// At finds the block that contains a position.
func At(bs []Block, pos int) int {
	lo, hi := 0, len(bs)
	for lo < hi {
		if m := (lo + hi) / 2; bs[m].To < pos {
			lo = m + 1
		} else {
			hi = m
		}
	}
	return min(lo, len(bs)-1)
}

// Place names a stretch of a text by its blocks.
func Place(text string, bs []Block, from, to int) string {
	if len(bs) == 0 {
		return ""
	}
	i := At(bs, from)
	b := bs[i]
	last := bs[At(bs, max(from, to-1))]
	out := ""
	if b.Page > 0 {
		out = fmt.Sprintf("page %d, ", b.Page)
	}
	switch b.Kind {
	case "row":
		if b.Name != "" {
			out += "sheet “" + b.Name + "”, "
		} else if b.Table > 1 || len(bs) > 0 && bs[0].Kind != "row" {
			out += fmt.Sprintf("table %d, ", b.Table)
		}
		out += fmt.Sprintf("row %d", b.N)
		if to <= b.To && b.Head > 0 && b.Head <= len(bs) && !strings.Contains(text[from:to], "\t") {
			h := bs[b.Head-1]
			col := strings.Count(text[b.From:from], "\t")
			if hs := strings.Split(text[h.From:h.To], "\t"); col < len(hs) && hs[col] != "" {
				out += ", column “" + clipRunes(hs[col], 60) + "”"
			}
		}
	case "line":
		out += fmt.Sprintf("line %d", b.N)
	case "head":
		out += "heading"
		if b.Page == 0 {
			out += fmt.Sprintf(" at paragraph %d", b.N)
		}
	default:
		out += fmt.Sprintf("paragraph %d", b.N)
	}
	if last.From != b.From {
		if last.Page != b.Page {
			out += fmt.Sprintf(" to page %d", last.Page)
		} else {
			out += fmt.Sprintf(" to %d", last.N)
		}
	}
	return out
}

// Under returns the heading above a position.
func Under(text string, bs []Block, pos int) string {
	for i := At(bs, pos); i >= 0; i-- {
		if bs[i].Kind == "head" {
			return clipRunes(strings.TrimLeft(text[bs[i].From:bs[i].To], "# "), 120)
		}
	}
	return ""
}
