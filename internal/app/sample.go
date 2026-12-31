package app

import (
	"fmt"
	"strings"
	"sync"

	"github.com/imranbru99/ailice-alternative-source-code/internal/find"
	"github.com/imranbru99/ailice-alternative-source-code/internal/form"
	"github.com/imranbru99/ailice-alternative-source-code/internal/num"
	"github.com/imranbru99/ailice-alternative-source-code/internal/platform"
	"github.com/imranbru99/ailice-alternative-source-code/internal/read"
)

// sampleSource is an invented text for the example, the demo and new workspaces.
type sampleSource struct{ Name, Title, Text string }

// sample is an invented town that thinks about an electric ferry. Two of its sources contradict each other on purpose.
var sample = struct {
	Question string
	Tree     string
	Sources  []sampleSource
}{
	Question: "Should Brackwater buy an electric ferry?",
	Tree: `What does the electric ferry cost?
	What is the purchase price of the electric ferry?
	What does the charging station cost?
	Ferry and charging station = B1.1 + B1.2
How much does the ferry use in a year?
	How much diesel does the old ferry use each year?
	How much electricity would the electric ferry use each year?
How long does the battery last?
How many passengers use the ferry each year?
What do the residents of the harbour street think about the noise?`,
	Sources: []sampleSource{
		{"offer.md", "Offer of the Tarn shipyard", "# Offer of the Tarn shipyard\n\n## Price\n\nThe purchase price of the electric ferry Heron 24 is 2.4 million euros. The price is valid until the end of June.\n\n## Battery\n\nThe battery lasts about 12 years with six crossings a day. A new battery pack costs 310,000 euros today.\n\n## Delivery\n\nThe ferry is delivered 14 months after the order.\n"},
		{"minutes.md", "Minutes of the harbour council, 4 March", "# Minutes of the harbour council, 4 March\n\n## Ferry\n\nThe old diesel ferry uses 86,000 litres of diesel each year. The treasurer reports that the charging station costs 420,000 euros, and the grid operator pays nothing towards it.\n\nMs Okafor asks whether the battery really lasts. The engineer of the neighbouring town says that their battery lasts 8 years, not longer, because of the cold winters.\n\n## Other business\n\nThe benches at the pier will be painted in May.\n"},
		{"figures.csv", "Ferry figures", "Year,Passengers,Crossings,Diesel in litres\n2023,183000,4310,87200\n2024,191500,4322,86400\n2025,204300,4318,86000\n"},
		{"energy.md", "Energy study for the ferry line", "# Energy study for the ferry line\n\n## Consumption\n\nThe electric ferry would use 390,000 kWh of electricity each year. This is an estimate for calm water; strong wind was not studied.\n\n## Passengers\n\nIn 2025 the ferry carried 204,300 passengers.\n"},
	},
}

func (s *store) keepText(ws, user, shelf int64, title, name, text string) error {
	d, err := read.Any(name, "", []byte(text))
	if err != nil {
		return err
	}
	d.Title = title
	_, err = s.keep(keeping{ws: ws, user: user, shelf: shelf, kind: "file", name: name, doc: d, sha: shaOf([]byte(text)), size: len(text)})
	return err
}

// example answers the sample question with the same rules as a real inquiry, but without a database.
var example = sync.OnceValue(func() *report {
	now := int64(1772600000)
	q := Row{"id": int64(0), "title": sample.Question, "status": "done", "edition": int64(1), "created_at": now, "root_id": int64(0)}
	r := &report{Q: q, Asks: Row{"n": int64(0), "tokens": int64(0), "cost": int64(0), "usd": "$0"}}
	docs := []*read.Doc{}
	ps := []find.Passage{}
	for i, x := range sample.Sources {
		d, err := read.Any(x.Name, "", []byte(x.Text))
		if err != nil {
			panic(err)
		}
		docs = append(docs, d)
		ps = append(ps, find.Passages(i, d.Text, d.Blocks)...)
	}
	tree, err := parseOutline(sample.Tree)
	if err != nil {
		panic(err)
	}
	used := map[int]bool{}
	n, id := int64(0), int64(0)
	var walk func(x *node, parent *reportBranch, depth int64) *reportBranch
	walk = func(x *node, parent *reportBranch, depth int64) *reportBranch {
		id++
		b := &reportBranch{Row: Row{"id": id, "path": x.Path, "ask": x.Ask, "depth": depth, "state": "done", "kind": "ask", "missing": "", "formula": x.Formula}, Kids: len(x.Kids)}
		if parent != nil {
			b.Row["parent_id"] = parent.I("id")
		}
		r.Branches = append(r.Branches, b)
		add := func(f reportFinding) {
			n++
			f.Row["n"], f.Row["id"], f.Row["branch_id"], f.Row["state"] = n, n, id, "open"
			b.Findings = append(b.Findings, f)
			b.Below++
			r.Count++
		}
		for _, k := range x.Kids {
			b.Below += walk(k, b, depth+1).Below
		}
		mine := b.I("id")
		switch {
		case x.Formula != "":
			b.Row["kind"] = "calc"
			refs := []int64{}
			v, unit, steps, err := num.Calc(x.Formula, func(name string) (num.Figure, error) {
				for _, o := range r.Branches {
					if "B"+o.S("path") == name && len(o.Findings) > 0 {
						refs = append(refs, o.Findings[0].I("n"))
						return *o.Findings[0].Figure, nil
					}
				}
				return num.Figure{}, fmt.Errorf("no figure for %s", name)
			})
			if err != nil {
				panic(err)
			}
			g := num.Figure{Raw: strings.TrimSpace(num.Show(v) + " " + unit), Value: v.RatString(), Unit: unit, Half: "0"}
			id = mine
			add(reportFinding{Row: Row{"kind": "calc", "says": x.Ask + ": " + g.Raw, "quote": "", "doubt": "", "by": byRules}, Figure: &g, Steps: steps, Refs: refs})
		case len(x.Kids) == 0:
			top := find.Rank(ps, find.Terms(x.Ask))
			seen, best := map[string]bool{}, 0
			for _, p := range top[:min(len(top), 4)] {
				best = max(best, form.RulePick(x.Ask, docs[p.Source].Text, docs[p.Source].Blocks, p).Fit)
			}
			for _, p := range top[:min(len(top), 4)] {
				d := docs[p.Source]
				got := form.RulePick(x.Ask, d.Text, d.Blocks, p)
				if got.Nothing || got.Fit*100 < best*85 {
					continue
				}
				a, z := p.From+got.From, p.From+got.To
				at := fmt.Sprint(p.Source, a, z)
				if seen[at] {
					continue
				}
				seen[at] = true
				used[p.Source] = true
				quoted := d.Text[a:z]
				doubt := ""
				if w := hedge(quoted); w != "" {
					doubt = "The source is not sure itself: “" + w + "”."
				}
				add(reportFinding{Row: Row{"kind": "quote", "says": got.Says, "quote": quoted, "place": d.Place(a, z), "under": read.Under(d.Text, d.Blocks, a), "doubt": doubt, "by": byRules, "source_id": int64(p.Source + 1), "a": int64(a), "z": int64(z)}, Figure: num.Best(num.Figures(quoted))})
			}
			if len(b.Findings) == 0 {
				b.Row["state"], b.Row["missing"] = "empty", "None of the sources answers this."
			}
		}
		return b
	}
	r.Root = walk(&node{Ask: sample.Question, Path: "0", Kids: tree}, nil, 0)
	no := map[int]int{}
	for i, x := range sample.Sources {
		if used[i] {
			no[i] = len(r.Sources) + 1
			r.Sources = append(r.Sources, Row{"id": int64(i + 1), "no": int64(no[i]), "title": x.Title, "url": "", "sha": shaOf([]byte(x.Text)), "created_at": now, "size": int64(len(x.Text)), "kind": "file"})
		}
	}
	for _, b := range r.Branches {
		for i := range b.Findings {
			if s := b.Findings[i].I("source_id"); s > 0 {
				b.Findings[i].Src = no[int(s-1)]
			}
		}
	}
	fact := func(f reportFinding) form.Fact {
		return form.Fact{N: int(f.I("n")), Says: f.S("says"), Have: f.S("quote")}
	}
	under := func(b *reportBranch) []reportFinding {
		out := []reportFinding{}
		for _, x := range r.Branches {
			if b == r.Root && x != r.Root || x == b || strings.HasPrefix(x.S("path"), b.S("path")+".") {
				if len(x.Findings) > 0 {
					most := len(x.Findings)
					if b == r.Root {
						most = 1
					}
					out = append(out, x.Findings[:most]...)
				}
			}
		}
		return out
	}
	for _, b := range r.Branches {
		fs := []form.Fact{}
		for _, f := range under(b) {
			fs = append(fs, fact(f))
		}
		for _, l := range form.RuleSum(fs) {
			refs := []int64{}
			for _, x := range l.Refs {
				refs = append(refs, int64(x))
			}
			b.Answer = append(b.Answer, answerLine{l.Text, refs, byRules})
		}
		if b.S("state") == "empty" {
			r.Missing = append(r.Missing, openQuestion{b.S("path"), b.S("ask"), b.S("missing")})
		}
	}
	all := r.All()
	for i := range all {
		for j := i + 1; j < len(all); j++ {
			a, b := all[i], all[j]
			if a.Figure == nil || b.Figure == nil || a.S("kind") == "calc" || b.S("kind") == "calc" {
				continue
			}
			x, y := Row{"branch_id": a.I("branch_id"), "figure": js(a.Figure), "says": a.S("says"), "quote": a.S("quote"), "under": a.S("under")}, Row{"branch_id": b.I("branch_id"), "figure": js(b.Figure), "says": b.S("says"), "quote": b.S("quote"), "under": b.S("under")}
			if why := contradiction(x, y); why != "" {
				r.Clashes = append(r.Clashes, reportClash{Row{"id": int64(len(r.Clashes) + 1), "why": why, "state": "open", "kind": "figure"}, a, b})
				r.Undecide++
			}
		}
	}
	return r
})

// exampleSource is a text of the example with the places that were quoted.
func exampleSource(n int64) (Row, []shown, error) {
	if n < 1 || n > int64(len(sample.Sources)) {
		return nil, nil, platform.ErrNotFound
	}
	x := sample.Sources[n-1]
	d, err := read.Any(x.Name, "", []byte(x.Text))
	if err != nil {
		return nil, nil, err
	}
	marks := []Row{}
	for _, f := range example().All() {
		if f.I("source_id") == n {
			marks = append(marks, f.Row)
		}
	}
	return Row{"id": n, "title": x.Title, "sha": shaOf([]byte(x.Text)), "form": d.Kind, "size": int64(len(x.Text))}, blocksOf(d.Text, d.Blocks, 0, len(d.Blocks), marks, 0, 0), nil
}
