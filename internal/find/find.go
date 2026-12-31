// Package find searches by words. It needs no model, gives the same result every time, and can say why something was found.
package find

import (
	"math"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/imranbru99/ailice-alternative-source-code/internal/read"
)

var stop = map[string]bool{}

func init() {
	for w := range strings.FieldsSeq(`a an the and or but of to in on at by for from with without into as is are was were be been being am do does did done has have had having it its this that these those there here
what which who whom whose when where why how much many more most than then so such not no nor only own same too very can could will would shall should may might must about over under between per each any all some
i you he she they we me him her them us my your his their our if because while during before after again also just up down out off tell give show find list say said says according compare compared versus vs please
der die das den dem des ein eine einer eines einem einen und oder aber ist sind war waren wird werden hat haben mit von zu zum zur im am auf für fur nicht wie was wer wo wann warum welche welcher welches viel viele sich es er sie wir
le la les un une des du de et ou est sont dans pour par sur avec que qui quoi combien comment quand quel quelle quels quelles ce cette ces au aux el los las una unos unas y o es son en con por para como cuanto cuando donde que`) {
		stop[w] = true
	}
}

// Terms cuts a text into words for searching: small letters without marks, no filler words, plain endings removed.
func Terms(s string) []string {
	out := []string{}
	for _, w := range words(s) {
		if !stop[w] {
			out = append(out, stem(w))
		}
	}
	return out
}

// light words say little about what a text is about.
var light = map[string]bool{}

func init() {
	for w := range strings.FieldsSeq("use uses used using year years day days month months week today need needs get gets make makes take takes go goes new old think get number time times cost costs jahr jahre tag tage monat brauchen an ans année kwh mwh kw mw km kg euro euros eur dollar dollars usd litre litres liter liters metre metres meter meters percent tonne tonnes million millions billion thousand") {
		light[stem(w)] = true
	}
}

// Weight says how much a word of a question counts: 1 for a light word, else 3.
func Weight(term string) int {
	if light[term] {
		return 1
	}
	return 3
}

func words(s string) []string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return unicode.ToLower(r)
	}, norm.NFKD.String(s))
	out := []string{}
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, string(cur))
			cur = cur[:0]
		}
	}
	rs := []rune(s)
	for i, r := range rs {
		switch {
		case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai): // no spaces between words: pairs of signs
			flush()
			if i+1 < len(rs) && unicode.IsLetter(rs[i+1]) {
				out = append(out, string(rs[i:i+2]))
			}
		case unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r):
			if len(cur) < 60 {
				cur = append(cur, r)
			}
		default:
			flush()
		}
	}
	flush()
	return out
}

// stem removes the endings that only change the number or the time of an English word. It is the same for questions and sources.
func stem(w string) string {
	if len(w) < 4 || !strings.ContainsFunc(w, unicode.IsLetter) {
		return w
	}
	switch {
	case strings.HasSuffix(w, "ies") && len(w) > 4:
		return w[:len(w)-3] + "y"
	case strings.HasSuffix(w, "sses"):
		return w[:len(w)-2]
	case strings.HasSuffix(w, "ing") && len(w) > 6:
		w = w[:len(w)-3]
	case strings.HasSuffix(w, "ed") && len(w) > 5 && !strings.HasSuffix(w, "eed"):
		w = w[:len(w)-2]
	case strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && !strings.HasSuffix(w, "us") && !strings.HasSuffix(w, "is"):
		w = w[:len(w)-1]
	}
	if len(w) > 4 && w[len(w)-1] == w[len(w)-2] && strings.IndexByte("bdgmnprt", w[len(w)-1]) >= 0 {
		return w[:len(w)-1]
	}
	if len(w) > 4 {
		w = strings.TrimSuffix(w, "e")
	}
	return w
}

// Key names a question by its words, so that the same question in another order has the same name.
func Key(s string) string {
	t := Terms(s)
	slices.Sort(t)
	return strings.Join(slices.Compact(t), " ")
}

// Alike reports whether two keys name nearly the same question. Figures and names that differ make another question.
func Alike(a, b string) bool {
	if a == b {
		return true
	}
	x, y := strings.Fields(a), strings.Fields(b)
	both, odd := 0, 0
	for _, w := range x {
		if slices.Contains(y, w) {
			both++
		} else {
			odd++
		}
	}
	all := len(y) + odd
	return all > 6 && both*100 >= all*88
}

// Passage is a stretch of a source that is short enough for one request to a small model.
type Passage struct {
	Source int // index given by the caller
	From   int
	To     int
	Under  string // the heading above, or the names of the columns
	Why    []string
	Score  float64
	terms  map[string]int
	n      int
}

const passage = 700 // letters, about 200 tokens

// Passages cuts a source at its paragraphs, lines and rows.
func Passages(source int, text string, bs []read.Block) []Passage {
	out := []Passage{}
	under := ""
	for i := 0; i < len(bs); {
		b := bs[i]
		if b.Kind == "head" {
			under = clip(strings.TrimLeft(text[b.From:b.To], "# "), 160)
		}
		j, n := i+1, b.To-b.From
		for ; j < len(bs) && bs[j].Kind != "head" && bs[j].Page == b.Page; j++ {
			alone := b.Kind == "head" && j == i+1 // a heading never stands alone
			if size := bs[j].To - bs[j].From; !alone && (n+size > passage || bs[j].Table != bs[j-1].Table) {
				break
			} else {
				n += size
			}
		}
		u := under
		if b := bs[j-1]; b.Table > 0 && b.Head > 0 && b.Head <= len(bs) {
			u = strings.TrimSpace(under + " | " + strings.ReplaceAll(clip(text[bs[b.Head-1].From:bs[b.Head-1].To], 200), "\t", " | "))
		}
		out = append(out, long(source, text, b.From, bs[j-1].To, u)...)
		i = j
	}
	for i := range out {
		p := &out[i]
		p.terms = map[string]int{}
		for _, t := range Terms(text[p.From:p.To]) {
			p.terms[t]++
			p.n++
		}
		for _, t := range Terms(p.Under) {
			if p.terms[t] == 0 {
				p.terms[t] = 1
			}
		}
	}
	return out
}

// long cuts a very long paragraph at the ends of sentences.
func long(source int, text string, from, to int, under string) []Passage {
	out := []Passage{}
	for to-from > 2*passage {
		cut := from + passage
		for _, s := range Sentences(text[from:min(to, from+2*passage)]) {
			if s[1] > passage/2 {
				cut = from + s[1]
				break
			}
		}
		for cut < to && cut > from && text[cut]&0xC0 == 0x80 {
			cut--
		}
		if cut <= from || cut >= to {
			break
		}
		out = append(out, Passage{Source: source, From: from, To: cut, Under: under})
		from = cut
	}
	return append(out, Passage{Source: source, From: from, To: to, Under: under})
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// Rank orders passages by how well they fit the words. Rare words count more than common ones. Passages without any of the words are left out.
func Rank(ps []Passage, query []string) []Passage {
	q := slices.Compact(slices.Sorted(slices.Values(query)))
	in, total := map[string]int{}, 0
	for i := range ps {
		total += ps[i].n
		for _, t := range q {
			if ps[i].terms[t] > 0 {
				in[t]++
			}
		}
	}
	if len(ps) == 0 {
		return nil
	}
	mean := math.Max(1, float64(total)/float64(len(ps)))
	out := []Passage{}
	for _, p := range ps {
		p.Score, p.Why = 0, nil
		for _, t := range q {
			f := float64(p.terms[t])
			if f == 0 {
				continue
			}
			idf := math.Log(1 + (float64(len(ps))-float64(in[t])+.5)/(float64(in[t])+.5))
			p.Score += idf * f * 2.2 / (f + 1.2*(.25+.75*float64(p.n)/mean))
			p.Why = append(p.Why, t)
		}
		if p.Score > 0 {
			p.Score *= .5 + .5*float64(len(p.Why))/float64(len(q)) // several words together count more than one word often
			out = append(out, p)
		}
	}
	slices.SortStableFunc(out, func(a, b Passage) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		case a.Source != b.Source:
			return a.Source - b.Source
		}
		return a.From - b.From
	})
	return out
}

var short = map[string]bool{}

func init() {
	for w := range strings.FieldsSeq("mr mrs ms dr prof st no nr vs etc e.g i.e ca approx fig vol pp al inc ltd co bzw z.b u.a mio mrd bn jan feb mar apr jun jul aug sep sept oct nov dec") {
		short[w] = true
	}
}

// Sentences finds the sentences of a text as pairs of positions.
func Sentences(s string) [][2]int {
	out := [][2]int{}
	from := 0
	add := func(to int) {
		a, z := from, to
		for a < z && (s[a] == ' ' || s[a] == '\n' || s[a] == '\t') {
			a++
		}
		for z > a && (s[z-1] == ' ' || s[z-1] == '\n' || s[z-1] == '\t') {
			z--
		}
		if a < z {
			out = append(out, [2]int{a, z})
		}
		from = to
	}
	for i, r := range s {
		switch r {
		case '\n':
			add(i)
		case '。', '！', '？', '।', '؟':
			add(i + len(string(r)))
		case '.', '!', '?':
			j := i + 1
			for j < len(s) && strings.HasPrefix(s[j:], "”") {
				j += 3
			}
			for j < len(s) && (s[j] == '"' || s[j] == ')' || s[j] == '\'') {
				j++
			}
			if j < len(s) && s[j] != ' ' && s[j] != '\n' {
				continue
			}
			if rest := strings.TrimLeft(s[j:], " "); rest != "" && rest[0] >= 'a' && rest[0] <= 'z' {
				continue
			}
			if r == '.' {
				w := s[from:i]
				w = strings.ToLower(w[strings.LastIndexAny(w, " (\n\t")+1:])
				if short[w] || len([]rune(w)) == 1 && !(w[0] >= '0' && w[0] <= '9') {
					continue
				}
			}
			if j > from {
				add(j)
			}
		}
	}
	add(len(s))
	return out
}
