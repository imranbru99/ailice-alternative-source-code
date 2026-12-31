package form

import (
	"regexp"
	"slices"
	"strings"

	"github.com/imranbru99/ailice-alternative-source-code/internal/find"
	"github.com/imranbru99/ailice-alternative-source-code/internal/num"
	"github.com/imranbru99/ailice-alternative-source-code/internal/read"
)

// The rules below stand in when no model does a job. They are plain and predictable: they split at words such as “compare” and “and”,
// and they choose the sentence that shares the most words with the question. They understand nothing.

var (
	compare = regexp.MustCompile(`(?i)^\s*(?:please\s+)?compare\s+(.+?)\s+(?:and|with|to|vs\.?|versus)\s+(.+?)(?:\s+(?:in terms of|by|regarding|on|for|in)\s+(.+?))?\s*[.?]?\s*$`)
	listed  = regexp.MustCompile(`(?i)^\s*(?:what (?:is|are|was|were)|give|list|find|show|name)\s+(?:me\s+)?(?:the\s+)?(.+?)\s+(?:of|for)\s+(.+?)\s*[.?]?\s*$`)
	joins   = regexp.MustCompile(`\s*,\s*(?:and\s+)?|\s+and\s+|\s+&\s+`)
	asking  = regexp.MustCompile(`(?i)^(who|what|which|when|where|why|how|does|do|did|is|are|was|were|can|has|have|will)\b`)
	both    = regexp.MustCompile(`(?i)^\s*((?:what|how much|how long|when|where) (?:do|did|will|can))\s+(.+?)\s+(cost|use|need|weigh|last|open|close|start|end|take|earn)(\s.*?)?\s*\?*\s*$`)
	counts  = regexp.MustCompile(`(?i)^\s*how (many|much) (.+?) and how (many|much) (.+?) ((?:do|does|did|are|is|were|was|will|can)\s.+?)\s*\?*\s*$`)
	joinAsk = regexp.MustCompile(`(?i)\s*(?:,\s*and|;|,|\s+and)\s+((?:who|what|which|when|where|why|how)\b)`)
)

func items(s string) []string {
	out := []string{}
	for _, x := range joins.Split(s, -1) {
		if x = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(x), "the ")); x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// RuleDivide splits a question by its words. It returns nothing when the question has one part.
func RuleDivide(q string, n int) []string {
	q = line(q)
	out := []string{}
	add := func(s string) {
		if s = strings.TrimSpace(s); len(out) < n && len(find.Terms(s)) > 0 && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if parts := strings.SplitAfter(q, "? "); len(parts) > 1 {
		for _, p := range parts {
			add(p)
		}
		return out
	}
	if m := compare.FindStringSubmatch(q); m != nil {
		things := append(items(m[1]), items(m[2])...)
		if m[3] == "" {
			for _, t := range things {
				add("What is said about " + t + "?")
			}
			return out
		}
		for _, by := range items(m[3]) {
			for _, t := range things {
				add("What is the " + by + " of " + t + "?")
			}
		}
		return out
	}
	if m := counts.FindStringSubmatch(q); m != nil {
		add("How " + strings.ToLower(m[1]) + " " + m[2] + " " + m[5] + "?")
		add("How " + strings.ToLower(m[3]) + " " + m[4] + " " + m[5] + "?")
		return out
	}
	if m := both.FindStringSubmatch(q); m != nil {
		if a := items(m[2]); len(a) > 1 {
			for _, x := range a {
				add(m[1] + " the " + x + " " + m[3] + m[4] + "?")
			}
			return out
		}
	}
	if cut := joinAsk.ReplaceAllString(q, "\n$1"); strings.Contains(cut, "\n") {
		parts := strings.Split(cut, "\n")
		ok := true
		for _, p := range parts {
			ok = ok && asking.MatchString(p) && len(find.Terms(p)) > 1
		}
		if ok {
			for _, p := range parts {
				p = strings.TrimRight(p, " ?.,")
				add(strings.ToUpper(p[:1]) + p[1:] + "?")
			}
			return out
		}
	}
	if m := listed.FindStringSubmatch(q); m != nil {
		if a := items(m[1]); len(a) > 1 {
			for _, x := range a {
				add("What is the " + x + " of " + m[2] + "?")
			}
			return out
		}
		if b := items(m[2]); len(b) > 1 {
			for _, x := range b {
				add("What is the " + m[1] + " of " + x + "?")
			}
			return out
		}
	}
	return nil
}

var amount = regexp.MustCompile(`(?i)\bhow (?:many|much|long|high|far|large|big|old|often)\b|\b(?:price|cost|costs|number|share|percentage|amount|rate|revenue|population|weight|height|length|capacity|size|total|fee|salary|distance|wie ?viele?|combien|cuánto)\b`)

// RulePick chooses the sentence or table row of a passage that shares the most words with a question. It needs more than half of the words of the question, and words that say little count little.
func RulePick(question, text string, bs []read.Block, p find.Passage) Picked {
	q := slices.Compact(slices.Sorted(slices.Values(find.Terms(question))))
	if len(q) == 0 {
		return Picked{Nothing: true}
	}
	wantsNumber := amount.MatchString(question)
	total := 0
	for _, w := range q {
		total += find.Weight(w)
	}
	under := find.Terms(p.Under)
	best, score := Picked{Nothing: true}, 0
	try := func(a, z int, under []string, says string) {
		have, hit, direct := find.Terms(text[a:z]), 0, 0
		for _, w := range q {
			if slices.Contains(have, w) {
				hit, direct = hit+find.Weight(w), direct+find.Weight(w)
			} else if slices.Contains(under, w) {
				hit += find.Weight(w)
			}
		}
		if direct == 0 || hit*2 <= total {
			return
		}
		s := hit*40 + direct*8 - min(60, (z-a)/20)
		if wantsNumber {
			if num.Best(num.Figures(text[a:z])) == nil {
				return
			}
			s += 60
		}
		if s > score {
			best, score = Picked{From: a - p.From, To: z - p.From, Says: clip(says, 300), Fit: hit * 100 / total}, s
		}
	}
	for i := max(0, read.At(bs, p.From)); i < len(bs) && bs[i].From < p.To; i++ {
		b := bs[i]
		if b.Kind == "head" {
			continue
		}
		if b.Kind == "row" {
			if b.Head > 0 && b.Head <= len(bs) {
				h := text[bs[b.Head-1].From:bs[b.Head-1].To]
				try(b.From, b.To, append(find.Terms(h), under...), RowWords(h, text[b.From:b.To]))
			}
			continue
		}
		a, z := max(b.From, p.From), min(b.To, p.To)
		if a >= z {
			continue
		}
		for _, s := range find.Sentences(text[a:z]) {
			try(a+s[0], a+s[1], under, line(text[a+s[0]:a+s[1]]))
		}
	}
	return best
}

// RowWords writes a table row with the names of its columns.
func RowWords(head, row string) string {
	hs, cs := strings.Split(head, "\t"), strings.Split(row, "\t")
	out := []string{}
	for i, c := range cs {
		switch {
		case c == "":
		case i == 0 || i >= len(hs) || hs[i] == "":
			out = append(out, c)
		default:
			out = append(out, hs[i]+": "+c)
		}
	}
	return strings.Join(out, ", ")
}

// RuleSum writes one line for each finding, without words of its own.
func RuleSum(fs []Fact) []Line {
	out := []Line{}
	for _, f := range fs[:min(len(fs), 8)] {
		out = append(out, Line{clip(line(f.Says), 400), []int{f.N}})
	}
	return out
}
