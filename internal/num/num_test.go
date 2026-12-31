package num

import (
	"errors"
	"strings"
	"testing"
)

func TestFigures(t *testing.T) {
	for s, want := range map[string]string{
		"The ferry carried 412,300 passengers in 2025":           "412300 passenger|2025 year",
		"costs rose to € 3.4 million because":                    "3400000 €",
		"€3.4m and $12k":                                         "3400000 €|12000 $",
		"Es kostet 1.234.567,89 EUR":                             "123456789/100 €",
		"about 1.234 kg":                                         "617/500 kg unsure rough",
		"1 234,5 km and 5'000 CHF":                               "2469/2 km|5000 CHF",
		"6 % more, 6 per cent, 6.5 percent":                      "6 %|6 %|13/2 %",
		"at 22:30 on 2025-01-02 or 1/2/2025, version 1.2.3, B12": "",
		"the 21st, the 1990s, a 3D film [12]":                    "",
		"from -5 °C to −3.5 °C":                                  "-5 °C|-7/2 °C",
		"nearly 3 Mrd. Euro":                                     "3000000000 € rough",
		"0.125 g":                                                "1/8 g",
		"US$ 40":                                                 "40 $",
		"12 and 13":                                              "12|13",
		"300 000 people":                                         "300000 people",
		"2,000 seats in 1999":                                    "2000 seat|1999 year",
		"(5) 3 boats, 10-12 days":                                "5|3 boat|10|12 day",
		"999999999999999999999999999999999999999999999999 is long": "",
	} {
		got := []string{}
		for _, f := range Figures(s) {
			g := strings.TrimSpace(f.Value + " " + f.Unit)
			for k, on := range map[string]bool{" year": f.Year, " unsure": f.Unsure != "" && !f.Rough, " unsure rough": f.Unsure != "" && f.Rough, " rough": f.Rough && f.Unsure == ""} {
				if on {
					g += k
				}
			}
			got = append(got, g)
			if s[f.From:f.To] != f.Raw {
				t.Errorf("%q: %q is not at its place", s, f.Raw)
			}
		}
		if strings.Join(got, "|") != want {
			t.Errorf("%q: got %q, want %q", s, strings.Join(got, "|"), want)
		}
	}
	if b := Best(Figures("In 2025 the 3 boats took € 40")); b == nil || b.Raw != "€ 40" {
		t.Error(b)
	}
}

func TestDiffer(t *testing.T) {
	f := func(s string) Figure { return Figures(s)[0] }
	for _, x := range []struct {
		a, b string
		want bool
	}{
		{"412,300 passengers", "398,000 passengers", true},
		{"412,300 passengers", "412,312 passengers", false}, // rounding
		{"412,300 passengers", "412,300 boats", false},
		{"€ 3.4 million", "€ 3,412,000", false},
		{"€ 3.4 million", "€ 3.6 million", true},
		{"about 400,000 passengers", "412,300 passengers", false},
		{"1.234 kg", "5 kg", false}, // the first one is not clear
		{"6 %", "7 %", true},
		{"6 %", "6.4 %", false},
		{"6.0 %", "6.04 %", false},
	} {
		if Differ(f(x.a), f(x.b)) != x.want || Differ(f(x.b), f(x.a)) != x.want {
			t.Errorf("%s / %s: not %v", x.a, x.b, x.want)
		}
	}
}

func TestCalc(t *testing.T) {
	look := func(n string) (Figure, error) {
		if v, ok := map[string]string{"F1": "€ 39", "F2": "412,300 passengers", "B1.2": "365 days", "F3": "€ 2.80"}[n]; ok {
			return Figures(v)[0], nil
		}
		return Figure{}, errors.New(n + " does not exist")
	}
	for s, want := range map[string]string{
		"F1 * 12":             "468 €",
		"(F1 - f3) / 2":       "18.1 €",
		"F2 / B1.2":           "≈ 1,129.589041 ",
		"round(F2/B1.2, 1)":   "1,129.6 ",
		"0.1 + 0.2":           "0.3 ",
		"1/3*3":               "1 ",
		"share(F3, F1)":       "≈ 7.179487 %",
		"change(F3, F1)":      "≈ 1,292.857143 %",
		"mean(1,2,6) - -2":    "5 ",
		"max(1, 5, 3)*min(2)": "10 ",
		"sum(F1, F3)":         "41.8 €",
	} {
		v, u, steps, err := Calc(s, look)
		if err != nil {
			t.Errorf("%s: %v", s, err)
		} else if Show(v)+" "+u != want || len(steps) == 0 {
			t.Errorf("%s: %s %s", s, Show(v), u)
		}
	}
	for _, s := range []string{"", "1/0", "F1 + F2", "F9", "1 +", "(1", "2 ** 3", "os.exit()", "1;2", strings.Repeat("(", 60) + "1", strings.Repeat("-", 60) + "1", "x", "F1 * €", "round(1, 99)", "sum(F1, F2)", "9..9", strings.Repeat("1+", 250) + "1"} {
		if v, _, _, err := Calc(s, look); err == nil {
			t.Errorf("%q gives %v", s, v)
		}
	}
	if n := Names("F1 * (b1.2 + 3) / sum(F2)"); strings.Join(n, ",") != "F1,B1.2,F2" {
		t.Error(n)
	}
	_, _, steps, _ := Calc("F1 * 12", look)
	if len(steps) != 2 || steps[0].Text != "F1 = 39 €" || steps[1].Text != "39 × 12 = 468" {
		t.Error(steps)
	}
}

func FuzzNum(f *testing.F) {
	f.Add("€ 1.234,5 Mio. 3-4-5 1 000 000", "F1*(2-3)")
	f.Fuzz(func(t *testing.T, s, e string) {
		for _, x := range Figures(s) {
			if x.From < 0 || x.To > len(s) || x.From >= x.To {
				t.Fatal(x)
			}
			Differ(x, x)
		}
		_, _, _, _ = Calc(e, func(string) (Figure, error) { return Figure{Value: "7/3"}, nil })
	})
}
