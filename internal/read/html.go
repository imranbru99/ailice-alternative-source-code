package read

import (
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// skipped elements hold nothing that a reader of the page sees as its text.
var skipped = map[atom.Atom]bool{atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true, atom.Svg: true, atom.Math: true, atom.Iframe: true, atom.Object: true, atom.Embed: true, atom.Nav: true, atom.Button: true, atom.Select: true, atom.Textarea: true, atom.Input: true, atom.Canvas: true, atom.Audio: true, atom.Video: true, atom.Dialog: true}

var blocky = map[atom.Atom]string{atom.P: "para", atom.Div: "para", atom.Section: "para", atom.Article: "para", atom.Main: "para", atom.Header: "para", atom.Footer: "para", atom.Aside: "para", atom.Blockquote: "para", atom.Pre: "para", atom.Figure: "para", atom.Figcaption: "para", atom.Address: "para", atom.Details: "para", atom.Summary: "para", atom.Form: "para", atom.Fieldset: "para", atom.Hr: "para",
	atom.Ul: "para", atom.Ol: "para", atom.Dl: "para", atom.Li: "item", atom.Dt: "item", atom.Dd: "item", atom.Td: "para", atom.Th: "para", atom.Tr: "para", atom.Caption: "para",
	atom.H1: "head", atom.H2: "head", atom.H3: "head", atom.H4: "head", atom.H5: "head", atom.H6: "head"}

var (
	unseen = regexp.MustCompile(`(?i)display\s*:\s*none|visibility\s*:\s*(hidden|collapse)|font-size\s*:\s*0(px|em|rem|%|pt)?\s*(;|!|$)|opacity\s*:\s*0(\.0+)?\s*(;|!|$)`)
	day    = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])`)
)

func attr(n *html.Node, k string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == k && a.Namespace == "" {
			return a.Val, true
		}
	}
	return "", false
}

func hidden(n *html.Node) bool {
	if skipped[n.DataAtom] {
		return true
	}
	if _, ok := attr(n, "hidden"); ok {
		return true
	}
	if v, _ := attr(n, "aria-hidden"); strings.EqualFold(v, "true") {
		return true
	}
	v, _ := attr(n, "style")
	return v != "" && unseen.MatchString(v)
}

type page struct {
	*builder
	cur  strings.Builder
	kind string
}

func (p *page) flush() {
	p.text(p.kind, p.cur.String())
	p.cur.Reset()
	p.kind = "para"
}

func htmlDoc(raw []byte, ctype string) (*Doc, error) {
	s, cs, err := decode(raw, ctype, true)
	if err != nil {
		return nil, err
	}
	p := &page{builder: &builder{}, kind: "para"}
	p.doc.Charset = cs
	root, err := html.Parse(strings.NewReader(s))
	if err != nil { // for example nested deeper than any page for people
		return nil, Refusal("This page is built in a way that cannot be read.")
	}
	p.head(root)
	p.walk(root, 0)
	p.flush()
	return p.done("page")
}

// head finds the title and the date of a page.
func (p *page) head(root *html.Node) {
	for n := range root.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		switch n.DataAtom {
		case atom.Title:
			if p.doc.Title == "" && n.FirstChild != nil && n.Namespace == "" {
				p.doc.Title = n.FirstChild.Data
			}
		case atom.Meta:
			k, _ := attr(n, "property")
			if k == "" {
				k, _ = attr(n, "name")
			}
			if v, _ := attr(n, "content"); (strings.EqualFold(k, "article:modified_time") || strings.EqualFold(k, "article:published_time") && p.doc.Dated == "" || strings.EqualFold(k, "date") && p.doc.Dated == "") && day.MatchString(v) {
				p.doc.Dated = v[:10]
			}
		}
	}
}

func (p *page) walk(n *html.Node, deep int) {
	if p.doc.Cut || deep > 1000 {
		return
	}
	switch n.Type {
	case html.TextNode:
		p.cur.WriteString(n.Data)
		return
	case html.ElementNode:
		if n.DataAtom == atom.Head || hidden(n) {
			return
		}
		if n.DataAtom == atom.Br {
			p.cur.WriteByte(' ')
			return
		}
		if n.DataAtom == atom.A && len(p.doc.Links) < 500 {
			if h, ok := attr(n, "href"); ok && len(h) < 2000 {
				var t strings.Builder
				inner(n, &t, 0)
				p.doc.Links = append(p.doc.Links, Link{clipRunes(squeeze(t.String()), 200), strings.TrimSpace(h)})
			}
		}
		if n.DataAtom == atom.Table {
			if rows, head, ok := grid(n); ok {
				p.flush()
				p.rows("", rows, head)
				return
			}
		}
	}
	kind, isBlock := blocky[n.DataAtom]
	isBlock = isBlock && n.Type == html.ElementNode
	if isBlock {
		p.flush()
		p.kind = kind
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		p.walk(c, deep+1)
	}
	if isBlock {
		p.flush()
	}
}

// inner collects the visible text below a node.
func inner(n *html.Node, b *strings.Builder, deep int) {
	if deep > 1000 || b.Len() > 20000 {
		return
	}
	if n.Type == html.TextNode {
		b.WriteString(n.Data)
		return
	}
	if deep > 0 && n.Type == html.ElementNode && hidden(n) {
		return
	}
	if n.DataAtom == atom.Br || blocky[n.DataAtom] != "" {
		b.WriteByte(' ')
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		inner(c, b, deep+1)
	}
}

// grid reads a table with data. Tables that only arrange a page, with other tables or headings inside, are read as text.
func grid(t *html.Node) (rows [][]string, head, ok bool) {
	cells := 0
	for n := range t.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		switch n.DataAtom {
		case atom.Table, atom.H1, atom.H2, atom.H3:
			return nil, false, false
		case atom.Tr:
			if len(rows) >= MaxBlocks || hidden(n) || n.Parent != nil && hidden(n.Parent) {
				continue
			}
			row, ths := []string{}, 0
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.DataAtom != atom.Td && c.DataAtom != atom.Th {
					continue
				}
				var b strings.Builder
				if !hidden(c) {
					inner(c, &b, 0)
				}
				if c.DataAtom == atom.Th {
					ths++
				}
				row = append(row, b.String())
			}
			if len(rows) == 0 {
				head = ths > 1 || ths == len(row) && ths > 0
			}
			cells = max(cells, len(row))
			rows = append(rows, row)
		}
	}
	return rows, head, cells > 1
}
