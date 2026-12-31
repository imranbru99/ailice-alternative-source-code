package app

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/imranbru99/ailice-alternative-source-code/internal/find"
	"github.com/imranbru99/ailice-alternative-source-code/internal/num"
	"github.com/imranbru99/ailice-alternative-source-code/internal/read"
)

// node is one line of an outline.
type node struct {
	Ask, Formula, Path string
	Kids               []*node
}

var hole = regexp.MustCompile(`\{([a-z][a-z0-9_ ]{0,30})\}`)

// holes lists the places of an outline that are filled in at the start.
func holes(s string) []string {
	out := []string{}
	for _, m := range hole.FindAllStringSubmatch(s, -1) {
		if !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}

func fill(s string, with map[string]string) string {
	return hole.ReplaceAllStringFunc(s, func(m string) string { return with[m[1:len(m)-1]] })
}

func oneLine(s string, n int) string {
	return clipText(strings.Join(strings.Fields(read.Clean(s)), " "), n)
}

// parseOutline reads questions, one on each line. Lines that stand further to the right belong to the line above them.
// "Name = formula" is a calculation, for example "Price for a year = B1 * 12".
func parseOutline(s string) ([]*node, error) {
	type open struct {
		in int
		n  *node
	}
	root := &node{}
	stack := []open{{-1, root}}
	total := 0
	for i, l := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		body := strings.TrimSpace(l)
		if body == "" {
			continue
		}
		if total++; total > 200 {
			return nil, userErr("An outline has at most 200 lines.")
		}
		in := 0
		for _, r := range l {
			if r == '\t' {
				in += 4
			} else if r == ' ' {
				in++
			} else {
				break
			}
		}
		body = strings.TrimSpace(strings.TrimLeft(body, "-*•"))
		n := &node{Ask: oneLine(body, 240)}
		if name, f, ok := strings.Cut(body, "="); ok && len(num.Names(f)) > 0 {
			n.Ask, n.Formula = oneLine(name, 200), strings.TrimSpace(f)
			if n.Ask == "" {
				return nil, userErr("Line %d: a calculation needs a name before the sign =.", i+1)
			}
			if _, _, _, err := num.Calc(n.Formula, func(string) (num.Figure, error) { return num.Figure{Value: "1"}, nil }); err != nil && !strings.Contains(err.Error(), "division by zero") {
				return nil, userErr("Line %d: %s.", i+1, err.Error())
			}
		} else if len(find.Terms(hole.ReplaceAllString(body, "place"))) == 0 {
			return nil, userErr("Line %d has no word that can be searched for.", i+1)
		}
		for in <= stack[len(stack)-1].in {
			stack = stack[:len(stack)-1]
		}
		up := stack[len(stack)-1].n
		if up.Formula != "" {
			return nil, userErr("Line %d: nothing can stand below a calculation.", i+1)
		}
		up.Kids = append(up.Kids, n)
		n.Path = fmt.Sprint(len(up.Kids))
		if up != root {
			n.Path = up.Path + "." + n.Path
		}
		stack = append(stack, open{in, n})
	}
	return root.Kids, nil
}

// measure returns how deep and wide a tree is, and how many branches it has.
func measure(ns []*node) (deep, wide, all int64) {
	wide = int64(len(ns))
	for _, n := range ns {
		d, w, a := measure(n.Kids)
		deep, wide, all = max(deep, d), max(wide, w), all+a+1
	}
	if len(ns) > 0 {
		deep++
	}
	return deep, wide, all
}

// filled puts values into the places of an outline.
func filled(o Row, value func(i int, name string) string) (question, tree string, err error) {
	with := map[string]string{}
	for i, h := range holes(o.S("question") + "\n" + o.S("tree")) {
		if with[h] = oneLine(value(i, h), 100); with[h] == "" {
			return "", "", userErr("Fill in “%s”.", h)
		}
	}
	return fill(o.S("question"), with), fill(o.S("tree"), with), nil
}
