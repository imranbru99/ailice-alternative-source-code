package read

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"path"
	"strconv"
	"strings"
)

// box is a packed file whose parts share one limit, so that a small file cannot unpack to gigabytes.
type box struct {
	z    *zip.Reader
	left int64
}

func packed(raw []byte) (*Doc, error) {
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(z.File) > 5000 {
		return nil, Refusal("This packed file is damaged.")
	}
	x := &box{z: z, left: maxUnpack}
	switch {
	case x.has("word/document.xml"):
		return x.word()
	case x.has("xl/workbook.xml"):
		return x.sheets()
	}
	return nil, Refusal("Packed files are not opened, except Word (.docx) and Excel (.xlsx) files.")
}

func (x *box) find(name string) *zip.File {
	for _, f := range x.z.File {
		if f.Name == name {
			return f
		}
	}
	return nil
}

func (x *box) has(name string) bool { return x.find(name) != nil }

type counted struct {
	r io.Reader
	x *box
}

const tooBig = Refusal("This file unpacks to more than 40 MB and was not read.")

func (c counted) Read(p []byte) (int, error) {
	if c.x.left <= 0 {
		return 0, tooBig
	}
	if int64(len(p)) > c.x.left {
		p = p[:c.x.left]
	}
	n, err := c.r.Read(p)
	c.x.left -= int64(n)
	return n, err
}

// each walks through the elements of one part.
func (x *box) each(name string, fn func(t xml.Token, deep int) bool) error {
	f := x.find(name)
	if f == nil {
		return Refusal("A part of this file is missing.")
	}
	r, err := f.Open()
	if err != nil {
		return Refusal("This file is damaged or protected.")
	}
	defer r.Close()
	d, deep := xml.NewDecoder(counted{r, x}), 0
	d.Strict = true
	for {
		t, err := d.RawToken()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			if err == error(tooBig) || strings.Contains(err.Error(), string(tooBig)) {
				return tooBig
			}
			return Refusal("This file is damaged.")
		}
		switch t.(type) {
		case xml.StartElement:
			if deep++; deep > 300 {
				return Refusal("This file is nested too deeply.")
			}
		case xml.EndElement:
			deep--
		}
		if !fn(t, deep) {
			return nil
		}
	}
}

func val(t xml.StartElement, k string) string {
	for _, a := range t.Attr {
		if a.Name.Local == k {
			return a.Value
		}
	}
	return ""
}

func (x *box) word() (*Doc, error) {
	b := &builder{}
	var p, cell strings.Builder
	kind, in, tables, row, rows := "para", false, 0, []string{}, [][]string{}
	err := x.each("word/document.xml", func(t xml.Token, _ int) bool {
		switch t := t.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				in = true
			case "tab", "br", "cr":
				p.WriteByte(' ')
			case "pStyle":
				if v := strings.ToLower(val(t, "val")); strings.HasPrefix(v, "heading") || v == "title" {
					kind = "head"
				} else if strings.HasPrefix(v, "list") {
					kind = "item"
				}
			case "tbl":
				tables++
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				in = false
			case "p":
				if tables > 0 {
					cell.WriteString(p.String() + " ")
				} else {
					if kind == "head" && b.doc.Title == "" {
						b.doc.Title = p.String()
					}
					b.text(kind, p.String())
				}
				p.Reset()
				kind = "para"
			case "tc":
				if tables == 1 && len(row) < 1000 {
					row = append(row, cell.String())
					cell.Reset()
				}
			case "tr":
				if tables == 1 && len(rows) < MaxBlocks {
					rows, row = append(rows, row), nil
				}
			case "tbl":
				if tables--; tables == 0 {
					b.rows("", rows, len(rows) > 1)
					rows = nil
				}
			}
		case xml.CharData:
			if in && p.Len() < MaxText {
				p.Write(t)
			}
		}
		return !b.doc.Cut
	})
	if err != nil {
		return nil, err
	}
	return b.done("word")
}

func (x *box) sheets() (*Doc, error) {
	b := &builder{}
	type sheet struct{ name, id string }
	list, target := []sheet{}, map[string]string{}
	if err := x.each("xl/workbook.xml", func(t xml.Token, _ int) bool {
		if s, ok := t.(xml.StartElement); ok && s.Name.Local == "sheet" && len(list) < 200 {
			list = append(list, sheet{squeeze(val(s, "name")), val(s, "id")})
		}
		return true
	}); err != nil {
		return nil, err
	}
	if x.has("xl/_rels/workbook.xml.rels") {
		if err := x.each("xl/_rels/workbook.xml.rels", func(t xml.Token, _ int) bool {
			if s, ok := t.(xml.StartElement); ok && s.Name.Local == "Relationship" {
				to := val(s, "Target")
				if !strings.HasPrefix(to, "/") {
					to = "/xl/" + to
				}
				target[val(s, "Id")] = strings.TrimPrefix(path.Clean(to), "/")
			}
			return true
		}); err != nil {
			return nil, err
		}
	}
	shared, size := []string{}, 0
	if x.has("xl/sharedStrings.xml") {
		var cur strings.Builder
		in := false
		if err := x.each("xl/sharedStrings.xml", func(t xml.Token, _ int) bool {
			switch t := t.(type) {
			case xml.StartElement:
				in = t.Name.Local == "t"
			case xml.EndElement:
				in = false
				if t.Name.Local == "si" {
					shared, size = append(shared, cur.String()), size+cur.Len()
					cur.Reset()
				}
			case xml.CharData:
				if in {
					cur.Write(t)
				}
			}
			return size < 4*MaxText && len(shared) < 200000
		}); err != nil {
			return nil, err
		}
	}
	for i, sh := range list {
		name := target[sh.id]
		if name == "" {
			name = "xl/worksheets/sheet" + strconv.Itoa(i+1) + ".xml"
		}
		if !x.has(name) || b.full() {
			continue
		}
		rows, row, at, typ, in := [][]string{}, []string{}, 0, "", false
		var cur strings.Builder
		cells := 0
		if err := x.each(name, func(t xml.Token, _ int) bool {
			switch t := t.(type) {
			case xml.StartElement:
				switch t.Name.Local {
				case "row":
					row = nil
					if n, err := strconv.Atoi(val(t, "r")); err == nil && n > 0 && n <= MaxBlocks {
						for len(rows) < n-1 {
							rows = append(rows, nil) // keeps the row numbers of the file
						}
					}
				case "c":
					at, typ = column(val(t, "r"), len(row)), val(t, "t")
					cur.Reset()
				case "v", "t":
					in = true
				}
			case xml.EndElement:
				switch t.Name.Local {
				case "v", "t":
					in = false
				case "c":
					v := cur.String()
					if typ == "s" {
						n, err := strconv.Atoi(v)
						if v = ""; err == nil && n >= 0 && n < len(shared) {
							v = shared[n]
						}
					}
					if at < 500 && v != "" {
						for len(row) <= at {
							row = append(row, "")
						}
						row[at] = v
						cells += len(v) + 1
					}
				case "row":
					rows = append(rows, row)
				}
			case xml.CharData:
				if in && cur.Len() < MaxText {
					cur.Write(t)
				}
			}
			return cells < MaxText && len(rows) < MaxBlocks
		}); err != nil {
			return nil, err
		}
		b.rows(sh.name, rows, true)
	}
	return b.done("sheet")
}

// column reads the letters of a cell name such as "AB12".
func column(ref string, or int) int {
	n := 0
	for _, r := range ref {
		if r < 'A' || r > 'Z' || n > 20000 {
			break
		}
		n = n*26 + int(r-'A') + 1
	}
	if n == 0 {
		return or
	}
	return n - 1
}
