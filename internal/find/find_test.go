package find

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/imranbru99/ailice-alternative-source-code/internal/read"
)

func TestTerms(t *testing.T) {
	for s, want := range map[string]string{
		"How many passengers did the Ferries carry?": "passenger ferry carry",
		"Größe der Fähren, café":                     "groß fahren cafe",
		"stopped planning prices":                    "stop plan pric",
		"世界一":                                        "世界 界一",
		"What is it?":                                "",
	} {
		if got := strings.Join(Terms(s), " "); got != want {
			t.Errorf("%q: %q", s, got)
		}
	}
	if Key("What does the ferry cost?") != Key("the cost of the ferries") {
		t.Error(Key("What does the ferry cost?"), Key("the cost of the ferries"))
	}
	if !Alike(Key("price of a month pass for the ferry in summer season 2025 for adults with bicycle"), Key("price of a month pass for the ferry in summer season 2025 for adults with a big bicycle")) || Alike(Key("ferry cost 2024"), Key("ferry cost 2025")) {
		t.Error("alike")
	}
}

func TestSentences(t *testing.T) {
	s := "Dr. Weber paid 3.5 million. That is a lot! “Really?” asked J. Doe.\nNew line e.g. this 世界。次"
	got := []string{}
	for _, x := range Sentences(s) {
		got = append(got, s[x[0]:x[1]])
	}
	if want := "Dr. Weber paid 3.5 million.|That is a lot!|“Really?” asked J. Doe.|New line e.g. this 世界。|次"; strings.Join(got, "|") != want {
		t.Error(strings.Join(got, "|"))
	}
}

func TestRank(t *testing.T) {
	long := strings.Repeat("Nothing about the subject stands in this long paragraph of filler. ", 80)
	d, err := read.Any("a.md", "", []byte("# Ferry\nThe ferry carried 412,300 passengers.\n# Prices\nA month pass costs € 39.\n"+long))
	if err != nil {
		t.Fatal(err)
	}
	ps := Passages(3, d.Text, d.Blocks)
	end := 0
	for _, p := range ps {
		if p.From < end || p.To-p.From > 2*passage+100 || !utf8.ValidString(d.Text[p.From:p.To]) || p.Source != 3 {
			t.Error(p.From, p.To, end)
		}
		end = p.To
	}
	if end < len(d.Text)-1 {
		t.Error("text is missing", end, len(d.Text))
	}
	r := Rank(ps, Terms("What does a month pass cost?"))
	if len(r) == 0 || !strings.Contains(d.Text[r[0].From:r[0].To], "€ 39") || r[0].Under != "Prices" || len(r[0].Why) != 3 {
		t.Errorf("%+v", r)
	}
	if len(Rank(ps, Terms("zebra"))) != 0 || len(Rank(nil, Terms("x"))) != 0 {
		t.Error("found nothing where nothing is")
	}
}

func FuzzPassages(f *testing.F) {
	f.Add("# a\n\nb.\nc")
	f.Add(strings.Repeat("é", 3000))
	f.Fuzz(func(t *testing.T, s string) {
		d, err := read.Any("a.md", "", []byte(s))
		if err != nil {
			return
		}
		for _, p := range Passages(0, d.Text, d.Blocks) {
			if p.From >= p.To || !utf8.ValidString(d.Text[p.From:p.To]) {
				t.Fatal(p)
			}
			Sentences(d.Text[p.From:p.To])
		}
	})
}
