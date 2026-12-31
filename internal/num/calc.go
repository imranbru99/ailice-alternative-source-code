package num

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
	"unicode"
)

// Step is one operation of a calculation, in words for people.
type Step struct {
	Text  string `json:"text"`
	Value string `json:"v"`
}

// Lookup returns the figure behind a name such as F3 or B1.2.
type Lookup func(name string) (Figure, error)

type calc struct {
	s     string
	i     int
	deep  int
	look  Lookup
	steps []Step
}

type part struct {
	v    *big.Rat
	unit string
	text string
}

// Calc works out a formula without rounding: + - * / and brackets, sum, mean, min, max, round, share(a, b) and change(a, b).
func Calc(formula string, look Lookup) (v *big.Rat, unit string, steps []Step, err error) {
	if len(formula) > 400 {
		return nil, "", nil, errors.New("the formula is longer than 400 characters")
	}
	c := &calc{s: formula, look: look}
	p, err := c.sum()
	if err != nil {
		return nil, "", nil, err
	}
	if c.peek() != 0 {
		return nil, "", nil, fmt.Errorf("“%s” is not expected here", c.s[c.i:])
	}
	return p.v, p.unit, c.steps, nil
}

// Names lists the names in a formula, such as F3 and B1.2.
func Names(formula string) []string {
	out := []string{}
	for _, w := range strings.FieldsFunc(formula, func(r rune) bool { return !(r == '.' || r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r))) }) {
		if w = strings.ToUpper(w); isName(w) {
			out = append(out, w)
		}
	}
	return out
}

func isName(w string) bool { return len(w) > 1 && (w[0] == 'F' || w[0] == 'B') && digit(w[1]) }

func (c *calc) peek() byte {
	for c.i < len(c.s) && (c.s[c.i] == ' ' || c.s[c.i] == '\t') {
		c.i++
	}
	if c.i >= len(c.s) {
		return 0
	}
	return c.s[c.i]
}

func (c *calc) note(text string, v *big.Rat) { c.steps = append(c.steps, Step{text, v.RatString()}) }

func named(u string) string {
	if u == "" {
		return "a plain number"
	}
	return u
}

func (c *calc) into() error {
	if c.deep++; c.deep > 40 {
		return errors.New("the formula is nested too deeply")
	}
	return nil
}

func (c *calc) sum() (part, error) {
	if err := c.into(); err != nil {
		return part{}, err
	}
	defer func() { c.deep-- }()
	a, err := c.product()
	for err == nil {
		o := c.peek()
		if o != '+' && o != '-' {
			break
		}
		c.i++
		var b part
		if b, err = c.product(); err != nil {
			break
		}
		if a.unit != b.unit {
			return part{}, fmt.Errorf("%s and %s count different things (%s and %s) and cannot be added or subtracted", a.text, b.text, named(a.unit), named(b.unit))
		}
		v, sign := new(big.Rat), "+"
		if o == '+' {
			v.Add(a.v, b.v)
		} else {
			v.Sub(a.v, b.v)
			sign = "−"
		}
		c.note(a.text+" "+sign+" "+b.text+" = "+Show(v), v)
		a = part{v, a.unit, Show(v)}
	}
	return a, err
}

func (c *calc) product() (part, error) {
	a, err := c.unary()
	for err == nil {
		o := c.peek()
		if o != '*' && o != '/' {
			break
		}
		c.i++
		var b part
		if b, err = c.unary(); err != nil {
			break
		}
		v, sign, unit := new(big.Rat), "×", a.unit
		if o == '*' {
			v.Mul(a.v, b.v)
			if a.unit == "" {
				unit = b.unit
			} else if b.unit != "" {
				unit = ""
			}
		} else {
			if b.v.Sign() == 0 {
				return part{}, errors.New("a division by zero")
			}
			v.Quo(a.v, b.v)
			sign = "÷"
			if b.unit != "" {
				unit = ""
			}
		}
		c.note(a.text+" "+sign+" "+b.text+" = "+Show(v), v)
		a = part{v, unit, Show(v)}
	}
	return a, err
}

func (c *calc) unary() (part, error) {
	if c.peek() != '-' {
		return c.atom()
	}
	c.i++
	if err := c.into(); err != nil {
		return part{}, err
	}
	defer func() { c.deep-- }()
	a, err := c.unary()
	if err != nil {
		return a, err
	}
	return part{new(big.Rat).Neg(a.v), a.unit, "−" + a.text}, nil
}

func (c *calc) atom() (part, error) {
	b := c.peek()
	from := c.i
	switch {
	case b == 0:
		return part{}, errors.New("the formula stops too early")
	case b == '(':
		c.i++
		a, err := c.sum()
		if err != nil {
			return a, err
		}
		if c.peek() != ')' {
			return part{}, errors.New("a bracket is not closed")
		}
		c.i++
		return a, nil
	case digit(b):
		for c.i < len(c.s) && (digit(c.s[c.i]) || c.s[c.i] == '.') {
			c.i++
		}
		v, ok := new(big.Rat).SetString(c.s[from:c.i])
		if !ok || c.i-from > 30 {
			return part{}, fmt.Errorf("“%s” is not a number", c.s[from:c.i])
		}
		return part{v, "", c.s[from:c.i]}, nil
	case b < 0x80 && unicode.IsLetter(rune(b)):
		for c.i < len(c.s) && (digit(c.s[c.i]) || c.s[c.i] == '.' || c.s[c.i] < 0x80 && unicode.IsLetter(rune(c.s[c.i]))) {
			c.i++
		}
		w := c.s[from:c.i]
		if c.peek() == '(' {
			return c.call(strings.ToLower(w))
		}
		if n := strings.ToUpper(w); isName(n) {
			f, err := c.look(n)
			if err != nil {
				return part{}, err
			}
			c.note(n+" = "+strings.TrimSpace(Show(f.Rat())+" "+f.Unit), f.Rat())
			return part{f.Rat(), f.Unit, Show(f.Rat())}, nil
		}
		return part{}, fmt.Errorf("“%s” is not known. Use F and the number of a finding, or B and the number of a branch", w)
	}
	return part{}, fmt.Errorf("“%s” is not expected here", c.s[c.i:])
}

func (c *calc) call(fn string) (part, error) {
	c.i++
	args := []part{}
	for {
		a, err := c.sum()
		if err != nil {
			return a, err
		}
		args = append(args, a)
		b := c.peek()
		c.i++
		if b == ')' {
			break
		}
		if b != ',' {
			return part{}, errors.New("a bracket is not closed")
		}
	}
	texts, unit := []string{}, args[0].unit
	for i, a := range args {
		texts = append(texts, a.text)
		if a.unit != unit && !(fn == "round" && i == 1) {
			return part{}, fmt.Errorf("the numbers in %s( ) count different things", fn)
		}
	}
	if (fn == "share" || fn == "change" || fn == "round") && len(args) != 2 {
		return part{}, fmt.Errorf("%s( ) needs two numbers", fn)
	}
	v := new(big.Rat).Set(args[0].v)
	switch fn {
	case "sum", "mean":
		for _, a := range args[1:] {
			v.Add(v, a.v)
		}
		if fn == "mean" {
			v.Quo(v, big.NewRat(int64(len(args)), 1))
		}
	case "min", "max":
		for _, a := range args[1:] {
			if d := a.v.Cmp(v); d < 0 && fn == "min" || d > 0 && fn == "max" {
				v.Set(a.v)
			}
		}
	case "share", "change":
		of, by := args[0].v, args[1].v
		if fn == "change" {
			of, by = new(big.Rat).Sub(args[1].v, args[0].v), args[0].v
		}
		if by.Sign() == 0 {
			return part{}, errors.New("a division by zero")
		}
		v.Mul(new(big.Rat).Quo(of, by), big.NewRat(100, 1))
		unit = "%"
	case "round":
		n := args[1].v
		if !n.IsInt() || n.Sign() < 0 || n.Cmp(big.NewRat(12, 1)) > 0 {
			return part{}, errors.New("round( ) needs a number of places from 0 to 12")
		}
		v.SetString(v.FloatString(int(n.Num().Int64())))
	default:
		return part{}, fmt.Errorf("“%s( )” is not known. There are sum, mean, min, max, round, share and change", fn)
	}
	c.note(fn+"("+strings.Join(texts, ", ")+") = "+Show(v), v)
	return part{v, unit, Show(v)}, nil
}

// Show writes a number with thousands separated by commas. What is longer than six places gets the sign ≈.
func Show(v *big.Rat) string {
	s, pre := v.FloatString(6), ""
	if back, ok := new(big.Rat).SetString(s); ok && back.Cmp(v) != 0 {
		pre = "≈ "
	}
	s, neg := strings.CutPrefix(s, "-")
	whole, frac, _ := strings.Cut(s, ".")
	frac = strings.TrimRight(frac, "0")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if frac != "" {
		whole += "." + frac
	}
	if neg {
		whole = "−" + whole
	}
	return pre + whole
}
