package app

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/ailice-alternative-source-code/internal/num"
	"github.com/imranbru99/ailice-alternative-source-code/internal/platform"
)

type answerLine struct {
	Text string
	Refs []int64
	By   string
}

type reportFinding struct {
	Row
	Figure *num.Figure
	Steps  []num.Step
	Refs   []int64
	Src    int // number in the list of sources, 0 without one
	Cut    bool
}

type reportBranch struct {
	Row
	Answer   []answerLine
	Findings []reportFinding
	Open     []string
	Kids     int
	Below    int // findings that count, here and below
	Taker    string
}

type reportClash struct {
	Row
	A, B reportFinding
}

// report is everything an inquiry says, in the order in which people read it.
type report struct {
	Q        Row
	Root     *reportBranch
	Branches []*reportBranch
	Sources  []Row
	Clashes  []reportClash
	Missing  []openQuestion
	Asks     Row
	Count    int64 // findings that count
	Undecide int   // contradictions that nobody decided
	Stale    bool
}

type openQuestion struct{ Path, Ask, Why string }

func (s *store) report(q Row) *report {
	id := q.I("id")
	r := &report{Q: q}
	bs := s.branches(id)
	fs, _ := s.DB.All("SELECT * FROM findings WHERE inquiry_id=? ORDER BY n", id)
	as, _ := s.DB.All("SELECT a.* FROM answers a JOIN branches b ON b.id=a.branch_id WHERE b.inquiry_id=? ORDER BY a.branch_id,a.seq", id)
	r.Sources, _ = s.DB.All("SELECT id,title,url,kind,form,sha,size,dated,created_at,shelf_id,inquiry_id FROM sources WHERE id IN (SELECT source_id FROM findings f JOIN branches b ON b.id=f.branch_id WHERE f.inquiry_id=? AND f.state='open' AND b.state<>'cut') ORDER BY id", id)
	src := map[int64]int{}
	for i, x := range r.Sources {
		x["no"] = int64(i + 1)
		src[x.I("id")] = i + 1
	}
	by := map[int64]*reportBranch{}
	for _, b := range bs {
		x := &reportBranch{Row: b, Open: from[[]string](b.S("open")), Kids: len(children(bs, b.I("id")))}
		if t := b.I("taker"); t > 0 {
			u, _ := s.DB.One("SELECT name FROM users WHERE id=?", t)
			x.Taker = u.S("name")
		}
		by[b.I("id")] = x
		r.Branches = append(r.Branches, x)
		if b.I("depth") == 0 {
			r.Root = x
		}
		r.Stale = r.Stale || b.S("state") == "split" || b.S("state") == "waiting"
	}
	all := map[int64]reportFinding{}
	for _, f := range fs {
		x := reportFinding{Row: f, Steps: from[[]num.Step](f.S("steps")), Refs: from[[]int64](f.S("refs")), Src: src[f.I("source_id")]}
		if f.S("figure") != "" {
			g := from[num.Figure](f.S("figure"))
			x.Figure = &g
		}
		b := by[f.I("branch_id")]
		x.Cut = b.S("state") == "cut"
		b.Findings = append(b.Findings, x)
		all[f.I("id")] = x
		if f.S("state") == "open" && !x.Cut {
			r.Count++
			for p := b; p != nil; p = by[p.I("parent_id")] {
				p.Below++
			}
		}
	}
	for _, a := range as {
		b := by[a.I("branch_id")]
		b.Answer = append(b.Answer, answerLine{a.S("text"), from[[]int64](a.S("refs")), a.S("by")})
	}
	cs, _ := s.DB.All("SELECT * FROM clashes WHERE inquiry_id=? ORDER BY state,id", id)
	for _, c := range cs {
		a, b := all[c.I("a_id")], all[c.I("b_id")]
		if a.Row == nil || b.Row == nil || a.Cut || b.Cut || c.S("state") == "open" && (a.S("state") != "open" || b.S("state") != "open") {
			continue
		}
		if c.S("state") == "open" {
			r.Undecide++
		}
		r.Clashes = append(r.Clashes, reportClash{c, a, b})
	}
	for _, b := range r.Branches {
		switch st := b.S("state"); {
		case st == "cut":
		case st == "empty" || st == "failed" || st == "done" && b.S("missing") != "":
			why := b.S("missing")
			if st == "failed" {
				why = b.S("note")
			}
			if b.Kids == 0 {
				r.Missing = append(r.Missing, openQuestion{b.S("path"), b.S("ask"), why})
			}
		}
		if b.S("state") != "cut" {
			for _, o := range b.Open {
				r.Missing = append(r.Missing, openQuestion{b.S("path"), o, ""})
			}
		}
	}
	r.Asks, _ = s.DB.One("SELECT COUNT(*) AS n,COALESCE(SUM("+burnt+"),0) AS tokens,COALESCE(SUM("+paid+"),0) AS cost,COALESCE(SUM(state='unknown'),0) AS lost,COALESCE(SUM(state='out'),0) AS out FROM asks WHERE inquiry_id=?", id)
	r.Asks["usd"] = usd(r.Asks.I("cost"))
	return r
}

// Find returns a finding by its number.
func (r *report) Find(n int64) *reportFinding {
	for _, b := range r.Branches {
		for i := range b.Findings {
			if b.Findings[i].I("n") == n {
				return &b.Findings[i]
			}
		}
	}
	return nil
}

// All lists the findings in the order of their numbers.
func (r *report) All() []reportFinding {
	out := []reportFinding{}
	for _, b := range r.Branches {
		if b.S("state") != "cut" {
			out = append(out, b.Findings...)
		}
	}
	slices.SortFunc(out, func(a, b reportFinding) int { return int(a.I("n") - b.I("n")) })
	return out
}

// Number is the number of a branch as people read it.
func (b *reportBranch) Number() string {
	if b.I("depth") == 0 {
		return ""
	}
	return b.S("path")
}

// Anchor names a branch in links on the page.
func (b *reportBranch) Anchor() string { return strings.ReplaceAll(b.S("path"), ".", "-") }

// PathOf returns the path of a branch.
func (r *report) PathOf(id int64) string {
	for _, b := range r.Branches {
		if b.I("id") == id {
			return b.S("path")
		}
	}
	return "0"
}

func day(n int64) string { return time.Unix(n, 0).UTC().Format("2 January 2006") }

func byName(by string) string {
	switch by {
	case byRules:
		return "rules, without a model"
	case "person":
		return "a person"
	}
	return by
}

// mdText keeps text of sources from becoming Markdown, HTML or a link.
func mdText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "[", `\[`, "]", `\]`, "<", "&lt;", ">", "&gt;", "#", `\#`, "|", `\|`, "~", `\~`, "&", "&amp;", "!", `\!`, "://", ":&#47;&#47;").Replace(s)
}

func refText(refs []int64) string {
	out := []string{}
	for _, n := range refs {
		out = append(out, fmt.Sprintf("F%d", n))
	}
	return "(" + strings.Join(out, ", ") + ")"
}

func (r *report) markdown() string {
	var b strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&b, f, a...) }
	p("# %s\n\nEdition %d, begun on %s.", mdText(r.Q.S("title")), r.Q.I("edition"), day(r.Q.I("created_at")))
	if r.Q.S("status") != "done" {
		p(" This inquiry is not finished (%s).", r.Q.S("status"))
	}
	p("\n\n## Answer\n\n")
	r.lines(p, r.Root)
	if len(r.Clashes) > 0 {
		p("\n## Contradictions\n\n")
		for _, c := range r.Clashes {
			p("- F%d: %s\n  F%d: %s\n  %s %s\n", c.A.I("n"), mdText(c.A.S("says")), c.B.I("n"), mdText(c.B.S("says")), mdText(c.S("why")), map[bool]string{true: "Decided: " + mdText(c.S("verdict")), false: "Nobody has decided this yet."}[c.S("state") == "settled"])
		}
	}
	p("\n## The questions\n")
	for _, x := range r.Branches {
		if x.I("depth") == 0 || x.S("state") == "cut" {
			continue
		}
		p("\n%s %s %s\n\n", strings.Repeat("#", min(6, 2+int(x.I("depth")))), x.S("path"), mdText(x.S("ask")))
		r.lines(p, x)
	}
	p("\n## Findings\n\n")
	for _, f := range r.All() {
		if f.S("state") != "open" {
			continue
		}
		p("- **F%d** %s\n", f.I("n"), mdText(f.S("says")))
		switch f.S("kind") {
		case "quote":
			p("  Quotation: “%s”\n  Place: source %d, %s\n", mdText(f.S("quote")), f.Src, mdText(f.S("place")))
		case "calc":
			for _, s := range f.Steps {
				p("  %s\n", mdText(s.Text))
			}
		}
		if f.S("doubt") != "" {
			p("  Doubt: %s\n", mdText(f.S("doubt")))
		}
		p("  Read by: %s\n", mdText(byName(f.S("by"))))
	}
	if len(r.Missing) > 0 {
		p("\n## Open questions\n\n")
		for _, m := range r.Missing {
			p("- %s %s\n", mdText(m.Ask), mdText(m.Why))
		}
	}
	p("\n## Sources\n\n")
	for _, s := range r.Sources {
		p("%d. %s. ", s.I("no"), mdText(s.S("title")))
		if s.S("url") != "" {
			p("`%s`. ", strings.ReplaceAll(s.S("url"), "`", "%60"))
		}
		p("Read on %s. SHA-256 `%s`\n", day(s.I("created_at")), s.S("sha"))
	}
	return b.String()
}

func (r *report) lines(p func(string, ...any), b *reportBranch) {
	if len(b.Answer) == 0 {
		p("No answer. %s\n", mdText(b.S("missing")))
	}
	for _, l := range b.Answer {
		p("- %s %s\n", mdText(l.Text), refText(l.Refs))
	}
}

// cell keeps a spreadsheet from taking text of a source for a formula.
func cell(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s != "" && strings.ContainsRune("=+-@\t\r＝＋－＠", []rune(s)[0]) {
		return "'" + s
	}
	return s
}

func (r *report) csv() string {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	_ = w.Write([]string{"finding", "branch", "question", "statement", "quotation", "place", "figure", "unit", "doubt", "state", "read by", "source", "address", "read on", "sha256"})
	for _, f := range r.All() {
		if f.S("state") == "gone" {
			continue
		}
		var br *reportBranch
		for _, x := range r.Branches {
			if x.I("id") == f.I("branch_id") {
				br = x
			}
		}
		rec := []string{"F" + f.S("n"), br.S("path"), cell(br.S("ask")), cell(f.S("says")), cell(f.S("quote")), cell(f.S("place")), "", "", cell(f.S("doubt")), map[bool]string{true: "used", false: "not used"}[f.S("state") == "open"], cell(byName(f.S("by"))), "", "", "", ""}
		if f.Figure != nil {
			rec[6], rec[7] = decimal(f.Figure.Rat()), cell(f.Figure.Unit)
		}
		if f.Src > 0 {
			s := r.Sources[f.Src-1]
			rec[11], rec[12], rec[13], rec[14] = cell(s.S("title")), cell(s.S("url")), time.Unix(s.I("created_at"), 0).UTC().Format("2006-01-02"), s.S("sha")
		}
		_ = w.Write(rec)
	}
	w.Flush()
	return b.String()
}

func decimal(v *big.Rat) string {
	s := v.FloatString(9)
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
}

// data is the report for programs.
func (r *report) data() Row {
	lines := func(b *reportBranch) []Row {
		out := []Row{}
		for _, l := range b.Answer {
			out = append(out, Row{"text": l.Text, "findings": l.Refs, "by": l.By})
		}
		return out
	}
	bs, fs, ss, cs, ms := []Row{}, []Row{}, []Row{}, []Row{}, []Row{}
	for _, b := range r.Branches {
		bs = append(bs, Row{"path": b.S("path"), "question": b.S("ask"), "kind": b.S("kind"), "formula": b.S("formula"), "state": b.S("state"), "by": b.S("by"), "answer": lines(b), "missing": b.S("missing"), "note": b.S("note"), "not_asked": b.Open})
	}
	for _, f := range r.All() {
		x := Row{"n": f.I("n"), "kind": f.S("kind"), "state": f.S("state"), "says": f.S("says"), "quote": f.S("quote"), "place": f.S("place"), "doubt": f.S("doubt"), "by": f.S("by"), "source": f.I("source_id"), "from": f.I("a"), "to": f.I("z"), "rests_on": f.Refs, "steps": f.Steps}
		if f.Figure != nil {
			x["figure"] = Row{"value": decimal(f.Figure.Rat()), "unit": f.Figure.Unit, "written": f.Figure.Raw}
		}
		for _, b := range r.Branches {
			if b.I("id") == f.I("branch_id") {
				x["branch"] = b.S("path")
			}
		}
		fs = append(fs, x)
	}
	for _, s := range r.Sources {
		ss = append(ss, Row{"id": s.I("id"), "title": s.S("title"), "url": s.S("url"), "kind": s.S("kind"), "read_at": s.I("created_at"), "sha256": s.S("sha"), "size": s.I("size"), "dated": s.S("dated")})
	}
	for _, c := range r.Clashes {
		cs = append(cs, Row{"id": c.I("id"), "first": c.A.I("n"), "second": c.B.I("n"), "kind": c.S("kind"), "why": c.S("why"), "state": c.S("state"), "verdict": c.S("verdict")})
	}
	for _, m := range r.Missing {
		ms = append(ms, Row{"branch": m.Path, "question": m.Ask, "why": m.Why})
	}
	q := r.Q
	return Row{"id": q.I("id"), "question": q.S("title"), "status": q.S("status"), "why": q.S("why"), "edition": q.I("edition"), "first_edition": q.I("root_id"), "created_at": q.I("created_at"), "ended_at": q.I("ended_at"),
		"answer": lines(r.Root), "branches": bs, "findings": fs, "sources": ss, "contradictions": cs, "open_questions": ms,
		"used": Row{"requests": r.Asks.I("n"), "tokens": r.Asks.I("tokens"), "cost_usd": float64(r.Asks.I("cost")) / 1e6, "pages": q.I("pages"), "requests_saved": q.I("saved")}}
}

// change is what happened to one question between two editions.
type change struct {
	Path, Ask              string
	Same, New, Gone, Moved []pair
	OldAnswer, NewAnswer   []answerLine
}

type pair struct{ Old, New *reportFinding }

type diff struct {
	Changed bool
	Prev    Row
	Rows    []change
	Pages   []pageChange
}

type pageChange struct{ Title, State string }

// compare puts an edition next to the one before it.
func (s *store) compare(q Row) diff {
	d := diff{}
	d.Prev, _ = s.DB.One("SELECT * FROM inquiries WHERE root_id=? AND edition<? AND seen=? AND user_id=CASE WHEN seen='me' THEN ? ELSE user_id END ORDER BY edition DESC LIMIT 1", q.I("root_id"), q.I("edition"), q.S("seen"), q.I("user_id"))
	if d.Prev == nil {
		return d
	}
	was, is := s.report(d.Prev), s.report(q)
	old := map[int64]*reportBranch{}
	for _, b := range was.Branches {
		old[b.I("id")] = b
	}
	open := func(b *reportBranch) []*reportFinding {
		out := []*reportFinding{}
		if b != nil && b.S("state") != "cut" {
			for i := range b.Findings {
				if b.Findings[i].S("state") == "open" {
					out = append(out, &b.Findings[i])
				}
			}
		}
		return out
	}
	for _, b := range is.Branches {
		o := old[b.I("origin_id")]
		c := change{Path: b.Number(), Ask: b.S("ask"), NewAnswer: b.Answer}
		if o != nil {
			c.OldAnswer = o.Answer
		}
		left := open(o)
		news := []*reportFinding{}
		take := func(f *reportFinding, same func(a, b *reportFinding) bool) *reportFinding {
			for i, x := range left {
				if same(x, f) {
					left = slices.Delete(left, i, i+1)
					return x
				}
			}
			return nil
		}
		for _, f := range open(b) {
			if x := take(f, func(a, b *reportFinding) bool {
				return a.S("kind") == b.S("kind") && a.S("quote") == b.S("quote") && (a.S("kind") == "quote" || a.S("says") == b.S("says"))
			}); x != nil {
				c.Same = append(c.Same, pair{x, f})
			} else {
				news = append(news, f)
			}
		}
		for _, f := range news {
			if x := take(f, func(a, b *reportFinding) bool { return a.S("kind") == b.S("kind") && figureMoved(a, b) }); x != nil {
				c.Moved = append(c.Moved, pair{x, f})
			} else {
				c.New = append(c.New, pair{nil, f})
			}
		}
		for _, x := range left {
			c.Gone = append(c.Gone, pair{x, nil})
		}
		if len(c.New)+len(c.Gone)+len(c.Moved) > 0 {
			d.Changed = true
		}
		if len(c.New)+len(c.Gone)+len(c.Moved)+len(c.Same) > 0 {
			d.Rows = append(d.Rows, c)
		}
	}
	d.Pages = s.pageChanges(d.Prev, q)
	return d
}

// figureMoved reports whether two findings say the same about something with another figure.
func figureMoved(a, b *reportFinding) bool {
	if a.Figure == nil || b.Figure == nil || a.Figure.Unit != b.Figure.Unit || a.Figure.Value == b.Figure.Value {
		return false
	}
	if a.S("kind") == "calc" {
		return true
	}
	x, y := Row{"figure": a.S("figure"), "says": a.S("says")}, Row{"figure": b.S("figure"), "says": b.S("says")}
	return contradiction(x, y) != ""
}

func (s *store) pageChanges(was, is Row) []pageChange {
	out := []pageChange{}
	a, _ := s.DB.All("SELECT url,title,text_sha FROM sources WHERE inquiry_id=? AND kind='web' ORDER BY id", was.I("id"))
	b, _ := s.DB.All("SELECT url,title,text_sha FROM sources WHERE inquiry_id=? AND kind='web' ORDER BY id", is.I("id"))
	at := map[string]Row{}
	for _, x := range a {
		at[x.S("url")] = x
	}
	for _, x := range b {
		o := at[x.S("url")]
		delete(at, x.S("url"))
		switch {
		case o == nil:
			out = append(out, pageChange{x.S("title"), "new"})
		case o.S("text_sha") != x.S("text_sha"):
			out = append(out, pageChange{x.S("title"), "changed"})
		default:
			out = append(out, pageChange{x.S("title"), "same"})
		}
	}
	for _, x := range a {
		if at[x.S("url")] != nil {
			out = append(out, pageChange{x.S("title"), "not read this time"})
		}
	}
	return out
}

// stream is what the map draws of a branch.
type stream struct {
	Path, Ask, State string
	Depth, Below     int
	kids             []*stream
	x, y             float64
}

func (r *report) streams() *stream {
	by := map[int64]*stream{}
	var root *stream
	for _, b := range r.Branches {
		s := &stream{Path: b.S("path"), Ask: b.S("ask"), State: b.S("state"), Depth: int(b.I("depth")), Below: b.Below}
		by[b.I("id")] = s
		if p := by[b.I("parent_id")]; p != nil {
			p.kids = append(p.kids, s)
		} else {
			root = s
		}
	}
	return root
}

// draw paints a tree of questions as a river: every question is a stream, springs lie on the left, and everything flows into the answer on the right.
// A stream is wider the more findings it carries. The narrow form is for phones.
func draw(root *stream, narrow bool) template.HTML {
	if root == nil {
		return ""
	}
	width, spring, rowH, label := 1000.0, 372.0, 34.0, 46
	if narrow {
		width, spring, rowH, label = 360, 62, 30, 0
	}
	deep, row := 0, 0
	var measure func(s *stream)
	measure = func(s *stream) {
		deep = max(deep, s.Depth)
		for _, k := range s.kids {
			measure(k)
		}
		if len(s.kids) == 0 {
			s.y = 30 + float64(row)*rowH
			row++
			return
		}
		s.y = (s.kids[0].y + s.kids[len(s.kids)-1].y) / 2
	}
	measure(root)
	height := 30 + float64(max(row, 2))*rowH
	mouth := width - 40
	step := (mouth - spring - 60) / float64(max(deep, 1))
	var place func(s *stream)
	place = func(s *stream) {
		s.x = mouth - float64(s.Depth)*step
		for _, k := range s.kids {
			place(k)
		}
	}
	place(root)
	thick := func(s *stream) float64 {
		if s.Below == 0 {
			return 2
		}
		return math.Min(15, 2.5+2.2*math.Sqrt(float64(s.Below)))
	}
	kind := func(s *stream) string {
		switch s.State {
		case "done", "split":
			if s.Below == 0 {
				return "wait"
			}
			return "flow"
		case "working":
			return "work"
		case "hand":
			return "hand"
		case "cut":
			return "cut"
		case "empty", "failed":
			return "dry"
		}
		return "wait"
	}
	var lines, marks strings.Builder
	name := template.HTMLEscapeString
	var paint func(s *stream)
	paint = func(s *stream) {
		for _, k := range s.kids {
			paint(k)
			mid := (k.x + s.x) / 2
			fmt.Fprintf(&lines, `<path class="s-%s" stroke-width="%.1f" d="M%.1f %.1fC%.1f %.1f %.1f %.1f %.1f %.1f"/>`, kind(k), thick(k), k.x, k.y, mid, k.y, mid, s.y, s.x, s.y)
		}
		link := "b-" + strings.ReplaceAll(s.Path, ".", "-")
		if len(s.kids) == 0 {
			fmt.Fprintf(&lines, `<path class="s-%s" stroke-width="%.1f" d="M%.1f %.1fL%.1f %.1f"/>`, kind(s), thick(s), spring, s.y, s.x, s.y)
			fmt.Fprintf(&marks, `<a href="#%s"><title>%s</title><circle class="c-%s" cx="%.1f" cy="%.1f" r="5"/>`, link, name(s.Ask), kind(s), spring, s.y)
			no := s.Path
			if s.Depth == 0 {
				no = ""
			}
			if narrow {
				fmt.Fprintf(&marks, `<text class="no" x="4" y="%.1f">%s</text>`, s.y+5, name(no))
			} else {
				fmt.Fprintf(&marks, `<text x="4" y="%.1f"><tspan class="no">%s</tspan> <tspan class="name">%s</tspan></text>`, s.y+5, name(no), name(platform.Trunc(label, s.Ask)))
			}
			marks.WriteString("</a>")
			if s.State == "cut" {
				fmt.Fprintf(&marks, `<path class="dam" d="M%.1f %.1fv16M%.1f %.1fv16"/>`, spring+18, s.y-8, spring+24, s.y-8)
			}
		} else if s.Depth > 0 {
			fmt.Fprintf(&marks, `<a href="#%s"><title>%s</title><circle class="join" cx="%.1f" cy="%.1f" r="4"/><text class="no" x="%.1f" y="%.1f">%s</text></a>`, link, name(s.Ask), s.x, s.y, s.x-4, s.y-thick(s)/2-6, name(s.Path))
		}
	}
	paint(root)
	fmt.Fprintf(&lines, `<path class="s-%s" stroke-width="%.1f" d="M%.1f %.1fL%.1f %.1f"/>`, kind(root), thick(root), mouth, root.y, width-14, root.y)
	fmt.Fprintf(&marks, `<path class="sea" d="M%.1f %.1fq-16 %.1f 0 %.1fq16 %.1f 0 %.1f"/>`, width-12, root.y-34, 17.0, 34.0, 17.0, 34.0)
	class := "river"
	if narrow {
		class = "river narrow"
	}
	return template.HTML(fmt.Sprintf(`<svg class="%s" viewBox="0 0 %.0f %.0f" role="img" aria-label="Map of the questions: %d springs flow into one answer">%s%s</svg>`, class, width, height+6, row, lines.String(), marks.String()))
}

func (s *store) reportRoutes() {
	s.Member("GET /app/inquiries/{id}/report", "viewer", func(c *ctx) error {
		q, err := s.inquiry(c, c.ID("id"))
		if err != nil {
			return err
		}
		r := s.report(q)
		return c.Render("report", Row{"Title": "Report", "Q": q, "R": r, "Map": draw(r.streams(), false), "Small": draw(r.streams(), true), "Public": false, "Write": c.Can("editor")})
	})
	s.Member("GET /app/inquiries/{id}/{file}", "viewer", func(c *ctx) error {
		q, err := s.inquiry(c, c.ID("id"))
		if err != nil {
			return err
		}
		return s.export(c, q, c.R.PathValue("file"))
	})
	s.Public("GET /r/{token}", func(c *ctx) error {
		t := c.R.PathValue("token")
		if len(t) < 20 {
			return platform.ErrNotFound
		}
		q, err := s.DB.One("SELECT q.* FROM inquiries q JOIN workspaces w ON w.id=q.workspace_id WHERE q.share=? AND w.status='active'", t)
		if err != nil {
			return err
		}
		if q == nil {
			return platform.ErrNotFound
		}
		c.W.Header().Set("X-Robots-Tag", "noindex")
		r := s.report(q)
		return c.Render("shared_report", Row{"Title": q.S("title"), "Q": q, "R": r, "Map": draw(r.streams(), false), "Small": draw(r.streams(), true), "Public": true})
	})
}

func (s *store) export(c *ctx, q Row, file string) error {
	name := fmt.Sprintf("inquiry-%d", q.I("id"))
	switch file {
	case "report.md":
		return download(c, "text/markdown; charset=utf-8", name+".md", s.report(q).markdown())
	case "findings.csv":
		return download(c, "text/csv; charset=utf-8", name+".csv", s.report(q).csv())
	case "report.html":
		h, err := page(s.report(q))
		if err != nil {
			return err
		}
		return download(c, "text/html; charset=utf-8", name+".html", h)
	case "report.json":
		b, err := json.MarshalIndent(s.report(q).data(), "", "  ")
		if err != nil {
			return err
		}
		return download(c, "application/json", name+".json", string(b))
	}
	return platform.ErrNotFound
}

var alone = template.Must(template.New("").Funcs(template.FuncMap{"day": day, "refs": refText, "by": byName}).Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'"><title>{{.Q.S "title"}}</title><style>body{font:1rem/1.6 Georgia,serif;max-width:46rem;margin:2.5rem auto;padding:0 1.2rem;color:#142a33}h1,h2,h3,h4{line-height:1.25}h2{margin-top:2.2em;border-bottom:2px solid #1b6a9c;padding-bottom:.2em}blockquote{margin:.4em 0;padding-left:1em;border-left:3px solid #1b6a9c}small{color:#4d616a;overflow-wrap:anywhere}li{margin:.5em 0}table{border-collapse:collapse;width:100%}td{vertical-align:top;border:1px solid #b9c8c9;padding:.6em;width:50%}</style></head><body>
<h1>{{.Q.S "title"}}</h1><p><small>Edition {{.Q.I "edition"}}, begun on {{day (.Q.I "created_at")}}.{{if ne (.Q.S "status") "done"}} This inquiry is not finished ({{.Q.S "status"}}).{{end}}</small></p>
<h2>Answer</h2>{{template "lines" .Root}}
{{if .Clashes}}<h2>Contradictions</h2>{{range .Clashes}}<table><tr><td>F{{.A.I "n"}}: {{.A.S "says"}}</td><td>F{{.B.I "n"}}: {{.B.S "says"}}</td></tr></table><p>{{.S "why"}} {{if eq (.S "state") "settled"}}Decided: {{.S "verdict"}}{{else}}Nobody has decided this yet.{{end}}</p>{{end}}{{end}}
<h2>The questions</h2>{{range .Branches}}{{if and .Number (ne (.S "state") "cut")}}<h3>{{.Number}} {{.S "ask"}}</h3>{{template "lines" .}}{{end}}{{end}}
<h2>Findings</h2>{{range .All}}{{if eq (.S "state") "open"}}<h4 id="f{{.I "n"}}">F{{.I "n"}} {{.S "says"}}</h4>{{if .S "quote"}}<blockquote>{{.S "quote"}}</blockquote><small>Source {{.Src}}, {{.S "place"}}.</small>{{end}}{{range .Steps}}<div>{{.Text}}</div>{{end}}{{if .S "doubt"}}<div>Doubt: {{.S "doubt"}}</div>{{end}} <small>Read by {{by (.S "by")}}.</small>{{end}}{{end}}
{{if .Missing}}<h2>Open questions</h2><ul>{{range .Missing}}<li>{{.Ask}} {{.Why}}</li>{{end}}</ul>{{end}}
<h2>Sources</h2><ol>{{range .Sources}}<li>{{.S "title"}}<br><small>{{.S "url"}} Read on {{day (.I "created_at")}}. SHA-256 {{.S "sha"}}</small></li>{{end}}</ol></body></html>
{{define "lines"}}{{if .Answer}}<ul>{{range .Answer}}<li>{{.Text}} <small>{{refs .Refs}}</small></li>{{end}}</ul>{{else}}<p>No answer. {{.S "missing"}}</p>{{end}}{{end}}`))

// page writes the report as one file that needs nothing else.
func page(r *report) (string, error) {
	var b strings.Builder
	err := alone.Execute(&b, r)
	return b.String(), err
}
