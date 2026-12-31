package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/imranbru99/ailice-alternative-source-code/internal/find"
	"github.com/imranbru99/ailice-alternative-source-code/internal/num"
	"github.com/imranbru99/ailice-alternative-source-code/internal/platform"
)

// over reports whether nothing more happens in a branch by itself.
func over(state string) bool {
	return state == "done" || state == "empty" || state == "cut" || state == "failed"
}

func (s *store) branches(inquiry int64) []Row {
	rs, _ := s.DB.All("SELECT * FROM branches WHERE inquiry_id=?", inquiry)
	slices.SortFunc(rs, func(a, b Row) int { return comparePath(a.S("path"), b.S("path")) })
	return rs
}

func comparePath(a, b string) int {
	return slices.CompareFunc(strings.Split(a, "."), strings.Split(b, "."), func(x, y string) int {
		if len(x) != len(y) {
			return len(x) - len(y)
		}
		return strings.Compare(x, y)
	})
}

func children(bs []Row, id int64) []Row {
	out := []Row{}
	for _, b := range bs {
		if b.I("parent_id") == id {
			out = append(out, b)
		}
	}
	return out
}

// below returns a branch and everything under it.
func below(bs []Row, id int64) []Row {
	out := []Row{}
	for _, b := range bs {
		if b.I("id") == id {
			out = append(out, b)
		}
	}
	for _, c := range children(bs, id) {
		out = append(out, below(bs, c.I("id"))...)
	}
	return out
}

// inTx runs a function in one transaction that no other writer can interrupt.
func (s *store) inTx(fn func(tx *sql.Tx) error) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

type child struct{ ask, kind, formula, by string }

// grow adds branches below a branch. It is the only way in which a tree becomes larger, so all limits are checked here,
// in the same transaction in which the branches are written. It returns why the rest was refused.
func (s *store) grow(inquiry, parent int64, cs []child) (added int, refused []string, err error) {
	err = s.inTx(func(tx *sql.Tx) error {
		added, refused, err = growIn(tx, inquiry, parent, cs)
		return err
	})
	return added, refused, err
}

func growIn(tx *sql.Tx, inquiry, parent int64, cs []child) (added int, refused []string, err error) {
	var ws, depth, maxDepth, maxWidth, maxAll, all, width, last int64
	var path, state string
	if err := tx.QueryRow("SELECT q.workspace_id,b.depth,b.path,b.state,q.max_depth,q.max_width,q.max_branches,(SELECT COUNT(*) FROM branches WHERE inquiry_id=q.id),(SELECT COUNT(*) FROM branches WHERE parent_id=b.id AND state<>'cut'),(SELECT COALESCE(MAX(pos),0) FROM branches WHERE parent_id=b.id) FROM branches b JOIN inquiries q ON q.id=b.inquiry_id WHERE b.id=? AND q.id=?", parent, inquiry).
		Scan(&ws, &depth, &path, &state, &maxDepth, &maxWidth, &maxAll, &all, &width, &last); err != nil {
		return 0, nil, err
	}
	if state == "cut" {
		return 0, nil, errMoved
	}
	keys := []string{}
	rows, err := tx.Query("SELECT k FROM branches WHERE inquiry_id=? AND state<>'cut' AND kind='ask'", inquiry)
	if err != nil {
		return 0, nil, err
	}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			_ = rows.Close()
			return 0, nil, err
		}
		keys = append(keys, k)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, nil, err
	}
	no := func(c child, why string) { refused = append(refused, "“"+c.ask+"” "+why) }
	for _, c := range cs {
		k := find.Key(c.ask)
		switch {
		case depth+1 > maxDepth:
			no(c, fmt.Sprintf("would be deeper than %s", plural(maxDepth, "level", "levels")))
			continue
		case width >= maxWidth:
			no(c, fmt.Sprintf("would be more than %s next to each other", plural(maxWidth, "branch", "branches")))
			continue
		case all >= maxAll:
			no(c, fmt.Sprintf("would be more than %s in this inquiry", plural(maxAll, "branch", "branches")))
			continue
		case c.kind != "calc" && (k == "" || slices.ContainsFunc(keys, func(o string) bool { return find.Alike(o, k) })):
			no(c, "is asked already in this inquiry")
			continue
		}
		last++
		p := fmt.Sprint(last)
		if path != "0" {
			p = path + "." + p
		}
		if c.kind == "" {
			c.kind = "ask"
		}
		if _, err := tx.Exec("INSERT INTO branches(workspace_id,inquiry_id,parent_id,depth,pos,path,kind,ask,k,formula,by,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", ws, inquiry, parent, depth+1, last, p, c.kind, c.ask, k, c.formula, c.by, platform.Now()); err != nil {
			return added, refused, err
		}
		keys = append(keys, k)
		added, all, width = added+1, all+1, width+1
	}
	return added, refused, nil
}

// touch marks the answers of the branches above as out of date.
func (s *store) touch(bs []Row, id int64) {
	for id > 0 {
		var b Row
		for _, x := range bs {
			if x.I("id") == id {
				b = x
			}
		}
		if b == nil {
			return
		}
		if (over(b.S("state")) || b.S("state") == "working") && b.S("state") != "cut" {
			_, _ = s.DB.Run("UPDATE branches SET state='split',stale=1,gen=gen+1 WHERE id=? AND (state IN ('done','empty','failed') OR state='working' AND EXISTS(SELECT 1 FROM branches c WHERE c.parent_id=branches.id))", id)
		}
		id = b.I("parent_id")
	}
}

// waitsFor lists the paths of the branches that a formula needs.
func (s *store) waitsFor(inquiry int64, formula string) []string {
	out := []string{}
	for _, n := range num.Names(formula) {
		if n[0] == 'B' {
			out = append(out, n[1:])
			continue
		}
		if r, _ := s.DB.One("SELECT b.path FROM findings f JOIN branches b ON b.id=f.branch_id WHERE f.inquiry_id=? AND f.n=?", inquiry, n[1:]); r != nil {
			out = append(out, r.S("path"))
		}
	}
	return out
}

// lookup finds the figure behind F3 or B1.2 for a calculation.
func (s *store) lookup(inquiry int64, refs *[]int64) num.Lookup {
	return func(n string) (num.Figure, error) {
		if n[0] == 'F' {
			r, _ := s.DB.One("SELECT f.n,f.figure,CASE WHEN b.state='cut' THEN 'dropped' ELSE f.state END AS state FROM findings f JOIN branches b ON b.id=f.branch_id WHERE f.inquiry_id=? AND f.n=?", inquiry, n[1:])
			if r == nil {
				return num.Figure{}, fmt.Errorf("there is no finding %s", n)
			}
			return figureOf(r, n, refs)
		}
		rs, _ := s.DB.All("SELECT f.n,f.figure,f.state,f.id FROM findings f JOIN branches b ON b.id=f.branch_id WHERE b.inquiry_id=? AND b.path=? AND b.state<>'cut' AND f.state='open' AND f.figure<>'' ORDER BY f.kind='calc' DESC, f.n", inquiry, n[1:])
		if len(rs) == 0 {
			return num.Figure{}, fmt.Errorf("branch %s has no finding with a figure", n[1:])
		}
		if s.DB.Int("SELECT COUNT(*) FROM clashes c JOIN findings a ON a.id=c.a_id JOIN findings z ON z.id=c.b_id WHERE c.state='open' AND c.kind='figure' AND (a.id=? OR z.id=?) AND a.state='open' AND z.state='open'", rs[0].I("id"), rs[0].I("id")) > 0 {
			return num.Figure{}, fmt.Errorf("the figure of branch %s is contradicted. Decide the contradiction first", n[1:])
		}
		return figureOf(rs[0], n, refs)
	}
}

func figureOf(r Row, name string, refs *[]int64) (num.Figure, error) {
	if r.S("state") != "open" {
		return num.Figure{}, fmt.Errorf("finding F%s is not used any more", r.S("n"))
	}
	var f num.Figure
	if json.Unmarshal([]byte(r.S("figure")), &f) != nil || f.Value == "" {
		return f, fmt.Errorf("%s has no figure", name)
	}
	if f.Unsure != "" {
		return f, fmt.Errorf("the figure of %s is not clear: %s", name, f.Unsure)
	}
	if !slices.Contains(*refs, r.I("n")) {
		*refs = append(*refs, r.I("n"))
	}
	return f, nil
}

// newFinding is what a branch brings back. It has a fixed form: a statement, a quotation with its place, a doubt.
type newFinding struct {
	kind, says, quote, place, under, doubt, by string
	source                                     int64
	a, z                                       int
	figure                                     *num.Figure
	steps                                      []num.Step
	refs                                       []int64
	user                                       int64
}

// record writes a finding, if the branch is still in the state in which the work began. It returns 0 when the same place was found before.
func (s *store) record(inquiry, branch, gen int64, states string, f newFinding) (int64, error) {
	var id int64
	err := s.inTx(func(tx *sql.Tx) error {
		var ws, n int64
		if err := tx.QueryRow("SELECT q.workspace_id,q.last_n+1 FROM branches b JOIN inquiries q ON q.id=b.inquiry_id WHERE b.id=? AND q.id=? AND b.gen=? AND instr(?,b.state)>0", branch, inquiry, gen, states).Scan(&ws, &n); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errMoved
			}
			return err
		}
		fig := ""
		if f.figure != nil {
			fig = js(f.figure)
		}
		var src any
		if f.source > 0 {
			var one int
			if tx.QueryRow("SELECT 1 FROM sources WHERE id=?", f.source).Scan(&one) != nil {
				return nil // somebody deleted the source while it was read
			}
			src = f.source
		}
		if f.refs == nil {
			f.refs = []int64{}
		}
		if f.steps == nil {
			f.steps = []num.Step{}
		}
		res, err := tx.Exec("INSERT OR IGNORE INTO findings(workspace_id,inquiry_id,branch_id,n,kind,says,quote,source_id,a,z,place,under,doubt,figure,steps,refs,by,user_id,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			ws, inquiry, branch, n, f.kind, f.says, f.quote, src, f.a, f.z, f.place, f.under, f.doubt, fig, js(f.steps), js(f.refs), f.by, f.user, platform.Now())
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return nil
		}
		id, _ = res.LastInsertId()
		_, err = tx.Exec("UPDATE inquiries SET last_n=? WHERE id=?", n, inquiry)
		return err
	})
	return id, err
}

// clear removes everything a branch brought back, and the branches below it.
func clearBranch(tx *sql.Tx, id int64) error {
	for _, q := range []string{"DELETE FROM branches WHERE parent_id=?", "DELETE FROM findings WHERE branch_id=?", "DELETE FROM answers WHERE branch_id=?"} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	return nil
}
