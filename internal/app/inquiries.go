package app

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/ailice-alternative-source-code/internal/find"
	"github.com/imranbru99/ailice-alternative-source-code/internal/num"
	"github.com/imranbru99/ailice-alternative-source-code/internal/platform"
	"github.com/imranbru99/ailice-alternative-source-code/internal/web"
)

// bound is one limit of an inquiry.
type bound struct {
	Key, Name, Unit string
	Lo, Def, Hi     int64
}

var bounds = []bound{
	{"max_depth", "Levels below the question", "levels", 0, 2, 5},
	{"max_width", "Branches next to each other", "branches", 1, 5, 12},
	{"max_branches", "Branches in all", "branches", 1, 25, 200},
	{"max_reads", "Passages read for a branch", "passages", 1, 4, 20},
	{"max_pages", "Web pages opened", "pages", 0, 15, 200},
	{"max_tokens", "Tokens", "tokens", 1000, 150000, 20000000},
	{"max_minutes", "Minutes of work", "minutes", 1, 30, 1440},
}

// order is everything that is needed to start an inquiry.
type order struct {
	title, seen, every string
	models, web, fixed bool
	shelves            []int64
	links              []string
	limits             map[string]int64
	cost               int64
	tree               []*node
	text               string // pasted text that becomes a source
}

// begin checks an order and starts the work.
func (s *store) begin(c *ctx, o order) (int64, error) {
	o.title = oneLine(o.title, 400)
	if len(find.Terms(o.title)) == 0 {
		return 0, userErr("Write a question with at least one word that can be searched for.")
	}
	if o.seen != "me" {
		o.seen = "team"
	}
	if o.every != "" && o.every != "week" && o.every != "month" {
		return 0, userErr("An inquiry is repeated every week, every month, or not at all.")
	}
	for _, id := range o.shelves {
		if _, err := s.shelf(c, id); err != nil {
			return 0, userErr("One of the collections does not exist.")
		}
	}
	links := []string{}
	for _, l := range o.links {
		if strings.TrimSpace(l) == "" {
			continue
		}
		u, err := web.Clean(l)
		if err != nil {
			return 0, refusal(err)
		}
		if !slices.Contains(links, u) {
			links = append(links, u)
		}
	}
	if len(links) > 50 {
		return 0, userErr("Name at most 50 links.")
	}
	if o.models && len(s.engines(c.WSID())) == 0 {
		return 0, userErr("No model is connected. A manager can connect one under Settings or Models. Without one, choose the rules.")
	}
	limits := map[string]int64{}
	for _, b := range bounds {
		v, ok := o.limits[b.Key]
		if !ok {
			v = b.Def
		}
		if v < b.Lo || v > b.Hi {
			return 0, userErr("%s: from %s to %s.", b.Name, platform.Big(b.Lo), platform.Big(b.Hi))
		}
		limits[b.Key] = v
	}
	if deep, wide, all := measure(o.tree); all > 0 {
		if all+1 > 200 || wide > 12 || deep > 5 {
			return 0, userErr("The outline is too large: at most 199 lines, 12 next to each other, and 5 levels.")
		}
		limits["max_depth"], limits["max_width"], limits["max_branches"] = max(limits["max_depth"], deep), max(limits["max_width"], wide), max(limits["max_branches"], all+1)
	}
	if o.cost < 0 || o.cost > 1e9 {
		return 0, userErr("The limit in dollars is from 0 to 1,000.")
	}
	var text keeping
	if strings.TrimSpace(o.text) != "" {
		var err error
		if text, err = s.take(c, "", "", o.text, noFile); err != nil {
			return 0, err
		}
	}
	s.begins.Lock()
	defer s.begins.Unlock()
	now := platform.Now()
	sig := platform.Hash(js([]any{o.title, o.seen, o.every, o.models, o.web, o.fixed, o.shelves, links, limits, o.cost, o.tree, o.text}))
	if same, _ := s.DB.One("SELECT id FROM inquiries WHERE workspace_id=? AND user_id=? AND sig=? AND status='running' AND created_at>?", c.WSID(), c.UID(), sig, now-60); same != nil {
		return same.I("id"), nil // a second click: the same question is being worked on
	}
	if err := s.Spend(c.WSID(), "inquiries", 1); err != nil {
		return 0, err
	}
	rec := Row{"workspace_id": c.WSID(), "user_id": c.UID(), "title": o.title, "seen": o.seen, "status": "paused", "models": flag(o.models), "web": flag(o.web || len(links) > 0), "shelves": js(orEmpty(o.shelves)), "links": js(links), "max_cost": o.cost, "every": o.every, "next_at": after(o.every, now), "run_at": now, "sig": sig, "created_at": now}
	for k, v := range limits {
		rec[k] = v
	}
	id, err := s.DB.Insert("inquiries", rec)
	if err != nil {
		return 0, err
	}
	drop := func(err error) (int64, error) {
		_, _ = s.DB.Run("DELETE FROM inquiries WHERE id=?", id)
		return 0, err
	}
	if text.doc != nil {
		text.inquiry = id
		if _, err := s.keep(text); err != nil {
			return drop(err)
		}
	}
	err = s.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE inquiries SET root_id=id WHERE id=?", id); err != nil {
			return err
		}
		state := "waiting"
		if len(o.tree) > 0 {
			state = "split"
		}
		res, err := tx.Exec("INSERT INTO branches(workspace_id,inquiry_id,depth,pos,path,ask,k,state,created_at) VALUES(?,?,0,0,'0',?,?,?,?)", c.WSID(), id, o.title, find.Key(o.title), state, now)
		if err != nil {
			return err
		}
		root, err := res.LastInsertId()
		if err != nil {
			return err
		}
		return plant(tx, id, root, o.tree)
	})
	if err != nil {
		return drop(err)
	}
	_, _ = s.DB.Run("UPDATE inquiries SET status='running' WHERE id=?", id)
	s.write(id, "", 0, "Started.")
	c.Audit("inquiry.start", fmt.Sprintf("#%d", id))
	s.start(id)
	return id, nil
}

func flag(b bool) int {
	if b {
		return 1
	}
	return 0
}

func orEmpty(x []int64) []int64 {
	if x == nil {
		return []int64{}
	}
	return x
}

func after(every string, at int64) int64 {
	t := time.Unix(at, 0).UTC()
	switch every {
	case "week":
		return t.AddDate(0, 0, 7).Unix()
	case "month":
		return t.AddDate(0, 1, 0).Unix()
	}
	return 0
}

// plant writes the branches of an outline. Questions of an outline are not divided any further.
func plant(tx *sql.Tx, inquiry, parent int64, ns []*node) error {
	for _, n := range ns {
		kind := "ask"
		if n.Formula != "" {
			kind = "calc"
		}
		_, refused, err := growIn(tx, inquiry, parent, []child{{n.Ask, kind, n.Formula, "outline"}})
		if err != nil {
			return err
		}
		if len(refused) > 0 {
			return userErr("The outline cannot be used: %s.", refused[0])
		}
		var id int64
		if err := tx.QueryRow("SELECT MAX(id) FROM branches WHERE parent_id=?", parent).Scan(&id); err != nil {
			return err
		}
		state := "waiting"
		if len(n.Kids) > 0 {
			state = "split"
		}
		if _, err := tx.Exec("UPDATE branches SET fixed=1,state=? WHERE id=?", state, id); err != nil {
			return err
		}
		if err := plant(tx, inquiry, id, n.Kids); err != nil {
			return err
		}
	}
	return nil
}

// may tells whether a person or key may change an inquiry: editors change what the team sees, and only its owner changes a private one.
func (s *store) may(c *ctx, q Row) error {
	if !c.Can("editor") {
		return platform.ErrForbidden
	}
	return nil // inquiry() has already hidden private ones from everybody else
}

// goOn lets an inquiry continue after somebody changed it.
func (s *store) goOn(id int64) {
	_, _ = s.DB.Run("UPDATE inquiries SET status='running',why='',ended_at=0,run_at=? WHERE id=? AND status IN ('done','paused')", platform.Now(), id)
	s.start(id)
}

// act carries out what a person or key wants to change in a running or finished tree.
func (s *store) act(c *ctx, q Row, do string, path string, get func(string) string) (string, error) {
	id := q.I("id")
	if err := s.may(c, q); err != nil {
		return "", err
	}
	note := func(f string, a ...any) {
		s.write(id, path, 0, "%s: %s", c.User.S("name"), fmt.Sprintf(f, a...))
		s.tell(q)
	}
	switch do {
	case "pause":
		if n, _ := s.DB.Changed("UPDATE inquiries SET status='paused',why='Somebody paused it. Requests that are out are still finished.' WHERE id=? AND status='running'", id); n == 0 {
			return "", userErr("It is not running.")
		}
		s.start(id)
		note("paused")
		return "Paused. A request that is out is finished and kept, and no new one begins.", nil
	case "stop":
		if n, _ := s.DB.Changed("UPDATE inquiries SET status='stopped',why='',every='',ended_at=? WHERE id=? AND status IN ('running','paused')", platform.Now(), id); n == 0 {
			return "", userErr("It has ended already.")
		}
		s.interrupt(id)
		s.start(id)
		_, _ = s.DB.Run("UPDATE branches SET state='cut',gen=gen+1,note=?,ended_at=? WHERE inquiry_id=? AND state IN ('waiting','working','split','hand')", stoppedNote, platform.Now(), id)
		_, _ = s.DB.Run("UPDATE asks SET reply='' WHERE inquiry_id=?", id)
		note("stopped")
		return "Stopped. What was found stays.", nil
	case "resume":
		if q.S("status") != "paused" {
			return "", userErr("It is not paused.")
		}
		if err := s.raise(q, get); err != nil {
			return "", err
		}
		if get("plain") == "1" {
			_, _ = s.DB.Run("UPDATE inquiries SET models=0 WHERE id=?", id)
		}
		s.goOn(id)
		note("continued")
		return "It goes on.", nil
	case "limits":
		if err := s.raise(q, get); err != nil {
			return "", err
		}
		note("changed the limits")
		return "The limits are changed.", nil
	case "sum":
		if q.S("status") == "stopped" {
			return "", userErr("This inquiry was stopped. Repeat it instead.")
		}
		s.goOn(id)
		return "The answers are written again.", nil
	}
	if q.S("status") == "stopped" {
		return "", userErr("This inquiry was stopped. Repeat it to work on it again.")
	}
	b, _ := s.DB.One("SELECT * FROM branches WHERE inquiry_id=? AND path=?", id, path)
	if b == nil {
		return "", userErr("This branch does not exist.")
	}
	bs := s.branches(id)
	ids := []int64{}
	for _, x := range below(bs, b.I("id")) {
		ids = append(ids, x.I("id"))
	}
	halt := func(sqlText string, a ...any) error {
		n, err := s.DB.Changed(sqlText, a...)
		if err == nil && n == 0 {
			err = userErr("The branch has changed in the meantime.")
		}
		s.interrupt(id, ids...)
		return err
	}
	list := js(ids)
	switch do {
	case "cut":
		if path == "0" {
			return "", userErr("The question itself cannot be cut off. Stop the inquiry instead.")
		}
		if b.S("state") == "cut" {
			return "", userErr("This branch is cut off already.")
		}
		if err := halt("UPDATE branches SET state='cut',gen=gen+1,note=?,ended_at=? WHERE id IN (SELECT value FROM json_each(?)) AND state<>'cut'", c.User.S("name")+" cut it off.", platform.Now(), list); err != nil {
			return "", err
		}
		s.unanswer(id, ids)
		s.recalc(id, ids)
		s.touch(bs, b.I("parent_id"))
		note("cut off")
		s.after(q)
		return "The branch is cut off. What it found no longer counts.", nil
	case "ask", "again":
		ask := oneLine(get("ask"), 240)
		if do == "again" {
			ask = b.S("ask")
		}
		if ask == b.S("ask") && b.S("kind") == "ask" && (b.S("state") == "waiting" || b.S("state") == "working") && (get("fixed") != "1" || b.I("fixed") == 1) {
			s.goOn(id)
			return "This question is being worked on already.", nil // a second click must not send a second request
		}
		if b.S("kind") == "calc" {
			f := strings.TrimSpace(get("formula"))
			if do == "again" {
				f = b.S("formula")
			}
			ns, err := parseOutline(strings.ReplaceAll(ask, "=", " ") + " = " + f)
			if err != nil || len(ns) != 1 || ns[0].Formula == "" {
				if err == nil {
					err = userErr("A calculation names findings (F3) or branches (B1.2).")
				}
				return "", err
			}
			if err := s.exists(id, f, b.S("path")); err != nil {
				return "", err
			}
			if err := halt("UPDATE branches SET ask=?,formula=?,state='waiting',gen=gen+1,note='',missing='',ended_at=0 WHERE id=?", ns[0].Ask, f, b.I("id")); err != nil {
				return "", err
			}
		} else {
			k := find.Key(ask)
			if k == "" {
				return "", userErr("Write a question with at least one word that can be searched for.")
			}
			for _, o := range bs {
				if do == "ask" && !slices.Contains(ids, o.I("id")) && o.S("kind") == "ask" && o.S("state") != "cut" && find.Alike(o.S("k"), k) {
					return "", userErr("Branch %s asks this already.", o.S("path"))
				}
			}
			s.interrupt(id, ids...)
			if err := s.inTx(func(tx *sql.Tx) error {
				if err := clearBranch(tx, b.I("id")); err != nil {
					return err
				}
				_, err := tx.Exec("UPDATE branches SET ask=?,k=?,state='waiting',stale=0,taker=0,gen=gen+1,note='',missing='',open='[]',ended_at=0,fixed=CASE WHEN ?='1' THEN 1 ELSE fixed END WHERE id=?", ask, k, get("fixed"), b.I("id"))
				return err
			}); err != nil {
				return "", err
			}
			if path == "0" {
				_, _ = s.DB.Run("UPDATE inquiries SET title=? WHERE id=?", ask, id)
			}
		}
		s.recalc(id, ids)
		s.touch(bs, b.I("parent_id"))
		note("asked “%s”", ask)
		s.goOn(id)
		return "The branch starts again with your question.", nil
	case "take":
		if over(b.S("state")) && b.S("state") != "empty" && b.S("state") != "failed" || b.S("kind") == "calc" || b.S("state") == "hand" {
			return "", userErr("Only a question that is waiting, being worked on, or without an answer can be taken over.")
		}
		if len(ids) > 1 {
			return "", userErr("This question has branches below it. Take over one of those.")
		}
		if err := halt("UPDATE branches SET state='hand',taker=?,gen=gen+1,note='',missing='' WHERE id=?", c.UID(), b.I("id")); err != nil {
			return "", err
		}
		s.touch(bs, b.I("parent_id"))
		note("took it over")
		if q.S("status") == "done" { // it is open again, and waits for the person
			s.goOn(id)
		}
		return "The branch is yours. Add findings from the sources, then finish it.", nil
	case "back":
		if err := halt("UPDATE branches SET state='waiting',taker=0,gen=gen+1 WHERE id=? AND state='hand'", b.I("id")); err != nil {
			return "", err
		}
		note("gave it back")
		s.goOn(id)
		return "The branch is worked on by the program again.", nil
	case "finish":
		if err := halt("UPDATE branches SET state='split',stale=1,gen=gen+1,missing=? WHERE id=? AND state='hand'", oneLine(get("missing"), 240), b.I("id")); err != nil {
			return "", err
		}
		note("finished it")
		s.goOn(id)
		return "The branch is finished.", nil
	case "add":
		ns, err := parseOutline(get("ask"))
		if err != nil {
			return "", err
		}
		if len(ns) != 1 || len(ns[0].Kids) > 0 {
			return "", userErr("Write one question, or one calculation such as “Price for a year = B1 * 12”.")
		}
		if b.S("kind") == "calc" {
			return "", userErr("Nothing can stand below a calculation.")
		}
		n := ns[0]
		kind := "ask"
		if n.Formula != "" {
			kind = "calc"
			if err := s.exists(id, n.Formula, ""); err != nil {
				return "", err
			}
		}
		added, refused, err := s.grow(id, b.I("id"), []child{{n.Ask, kind, n.Formula, "person"}})
		if errors.Is(err, errMoved) {
			return "", userErr("This branch is cut off.")
		}
		if err != nil {
			return "", err
		}
		if added == 0 {
			return "", userErr("Not added: %s. You can change the limits of this inquiry.", refused[0])
		}
		// the branch above waits for the new one; work on it that is under way is not lost, because its findings stay
		_, _ = s.DB.Run("UPDATE branches SET state='split',stale=1,gen=gen+1 WHERE id=? AND state IN ('waiting','working','hand','done','empty','failed')", b.I("id"))
		s.interrupt(id, b.I("id"))
		s.touch(bs, b.I("parent_id"))
		note("added “%s”", n.Ask)
		s.goOn(id)
		return "The branch is added.", nil
	case "finding":
		src, err := s.source(c, Row{"n": get("source")}.I("n"))
		if err != nil {
			return "", userErr("Choose a source.")
		}
		if !slices.ContainsFunc(s.materials(q), func(m material) bool { return m.I("id") == src.I("id") }) && src.I("inquiry_id") != id {
			return "", userErr("This inquiry does not read that source. Add its collection first.")
		}
		if b.S("kind") == "calc" || b.S("state") == "cut" {
			return "", userErr("A finding belongs to a question that is not cut off.")
		}
		at, _ := strconv.Atoi(get("at"))
		if get("at") == "" {
			at = -1
		}
		fid, err := s.personFinding(c, b, src, get("quote"), get("says"), get("doubt"), at)
		if err != nil {
			return "", err
		}
		if fid == 0 {
			return "", userErr("This place is a finding of the branch already.")
		}
		f, _ := s.DB.One("SELECT f.* FROM findings f WHERE id=?", fid)
		others, _ := s.DB.All("SELECT f.* FROM findings f JOIN branches b ON b.id=f.branch_id WHERE f.inquiry_id=? AND f.id<>? AND f.state='open' AND f.kind<>'note' AND b.state<>'cut'", id, fid)
		for _, o := range others {
			if why := contradiction(o, f); why != "" {
				s.clash(q, o, f, "figure", why, byRules)
			}
		}
		note("added finding F%d", f.I("n"))
		if b.S("state") != "hand" {
			_, _ = s.DB.Run("UPDATE branches SET state='split',stale=1,gen=gen+1 WHERE id=? AND state IN ('done','empty','failed')", b.I("id"))
			s.touch(bs, b.I("parent_id"))
			s.after(q)
		}
		return fmt.Sprintf("Finding F%d is added to branch %s.", f.I("n"), b.S("path")), nil
	case "note":
		says := oneLine(get("says"), 300)
		if says == "" {
			return "", userErr("Write a statement.")
		}
		if b.S("kind") == "calc" || b.S("state") == "cut" {
			return "", userErr("A finding belongs to a question that is not cut off.")
		}
		f := newFinding{kind: "note", says: says, doubt: "No source: a statement by a person of the team.", by: "person", user: c.UID(), figure: num.Best(num.Figures(says))}
		if _, err := s.record(id, b.I("id"), b.I("gen"), "waiting,working,split,hand,done,empty,failed", f); err != nil {
			return "", moved(err)
		}
		note("added a statement without a source")
		if b.S("state") != "hand" {
			_, _ = s.DB.Run("UPDATE branches SET state='split',stale=1,gen=gen+1 WHERE id=? AND state IN ('done','empty','failed')", b.I("id"))
			s.touch(bs, b.I("parent_id"))
			s.after(q)
		}
		return "The statement is added. It is marked as one without a source.", nil
	}
	return "", platform.ErrNotFound
}

func moved(err error) error {
	if errors.Is(err, errMoved) {
		return userErr("The branch has changed in the meantime. Look at it again.")
	}
	return err
}

// exists checks the names in a formula.
func (s *store) exists(inquiry int64, formula, self string) error {
	for _, n := range num.Names(formula) {
		ok := false
		if n[0] == 'B' {
			ok = n[1:] != self && s.DB.Int("SELECT COUNT(*) FROM branches WHERE inquiry_id=? AND path=? AND state<>'cut'", inquiry, n[1:]) > 0
		} else {
			ok = s.DB.Int("SELECT COUNT(*) FROM findings WHERE inquiry_id=? AND n=?", inquiry, n[1:]) > 0
		}
		if !ok {
			return userErr("%s does not exist in this inquiry.", n)
		}
	}
	return nil
}

// after continues an inquiry that was finished, when somebody changed its findings. With models, people decide when the answers are written again, because that costs requests.
func (s *store) after(q Row) {
	s.refresh(q.I("id"))
}

// unanswer removes answer lines that rest on findings of some branches.
func (s *store) unanswer(inquiry int64, branches []int64) {
	fs, _ := s.DB.All("SELECT n FROM findings WHERE branch_id IN (SELECT value FROM json_each(?))", js(branches))
	s.unlines(inquiry, fs)
}

func (s *store) unlines(inquiry int64, fs []Row) {
	ns := []int64{}
	for _, f := range fs {
		ns = append(ns, f.I("n"))
	}
	as, _ := s.DB.All("SELECT a.branch_id,a.seq,a.refs FROM answers a JOIN branches b ON b.id=a.branch_id WHERE b.inquiry_id=?", inquiry)
	for _, a := range as {
		if slices.ContainsFunc(from[[]int64](a.S("refs")), func(n int64) bool { return slices.Contains(ns, n) }) {
			_, _ = s.DB.Run("DELETE FROM answers WHERE branch_id=? AND seq=?", a.I("branch_id"), a.I("seq"))
		}
	}
}

// recalc lets the calculations run again that use findings or numbers of changed branches.
func (s *store) recalc(inquiry int64, changed []int64) {
	bs := s.branches(inquiry)
	paths := []string{}
	for _, b := range bs {
		if slices.Contains(changed, b.I("id")) {
			paths = append(paths, b.S("path"))
		}
	}
	for more := true; more; {
		more = false
		for _, b := range bs {
			if b.S("kind") != "calc" || b.S("state") == "cut" || slices.Contains(paths, b.S("path")) {
				continue
			}
			if slices.ContainsFunc(s.waitsFor(inquiry, b.S("formula")), func(p string) bool { return slices.Contains(paths, p) }) {
				_, _ = s.DB.Run("UPDATE branches SET state='waiting',gen=gen+1,note='' WHERE id=?", b.I("id"))
				_, _ = s.DB.Run("DELETE FROM findings WHERE branch_id=? AND kind='calc'", b.I("id"))
				_, _ = s.DB.Run("DELETE FROM answers WHERE branch_id=?", b.I("id"))
				s.touch(bs, b.I("parent_id"))
				paths = append(paths, b.S("path"))
				more = true
			}
		}
	}
}

// raise changes the limits of an inquiry.
func (s *store) raise(q Row, get func(string) string) error {
	set := map[string]int64{}
	for _, b := range bounds {
		v := strings.NewReplacer(",", "", " ", "").Replace(get(b.Key))
		if v == "" {
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < b.Lo || n > b.Hi {
			return userErr("%s: from %s to %s.", b.Name, platform.Big(b.Lo), platform.Big(b.Hi))
		}
		set[b.Key] = n
	}
	if v := get("max_cost"); v != "" {
		n, err := dollars(v)
		if err != nil {
			return err
		}
		set["max_cost"] = n
	}
	for k, v := range set {
		if _, err := s.DB.Run("UPDATE inquiries SET "+k+"=? WHERE id=?", v, q.I("id")); err != nil { // k comes from the list above
			return err
		}
	}
	return nil
}

// dollars reads an amount into millionths.
func dollars(v string) (int64, error) {
	f, err := strconv.ParseFloat(strings.TrimPrefix(strings.TrimSpace(v), "$"), 64)
	if err != nil || !(f >= 0 && f <= 1000) {
		return 0, userErr("The limit in dollars is a number from 0 to 1,000.")
	}
	return int64(f*1e6 + .5), nil
}

// drop takes a finding out of the answers, or puts it back.
func (s *store) drop(q Row, f Row, state, note string) error {
	n, err := s.DB.Changed("UPDATE findings SET state=?,note=? WHERE id=? AND state<>'gone' AND state<>?", state, note, f.I("id"), state)
	if err != nil {
		return err
	}
	if n == 0 {
		return userErr("Nothing changed: this finding is not there any more, or it is in this state already.")
	}
	id := q.I("id")
	if state == "dropped" {
		s.unlines(id, []Row{f})
	}
	bs := s.branches(id)
	s.recalc(id, []int64{f.I("branch_id")})
	s.touch(bs, f.I("branch_id"))
	return nil
}

func (s *store) finding(q Row, n int64) (Row, error) {
	f, err := s.DB.One("SELECT * FROM findings WHERE inquiry_id=? AND n=?", q.I("id"), n)
	if err == nil && f == nil {
		err = platform.ErrNotFound
	}
	return f, err
}

// verdicts are the ways to decide a contradiction.
var verdicts = []string{"first", "second", "both", "neither"}

func (s *store) decide(c *ctx, q Row, clash int64, verdict, note string) error {
	k, _ := s.DB.One("SELECT * FROM clashes WHERE id=? AND inquiry_id=?", clash, q.I("id"))
	if k == nil {
		return platform.ErrNotFound
	}
	if !slices.Contains(verdicts, verdict) {
		return userErr("Choose which of the two counts.")
	}
	a, _ := s.DB.One("SELECT * FROM findings WHERE id=?", k.I("a_id"))
	b, _ := s.DB.One("SELECT * FROM findings WHERE id=?", k.I("b_id"))
	note = oneLine(note, 300)
	say := map[string]string{"first": fmt.Sprintf("F%d counts.", a.I("n")), "second": fmt.Sprintf("F%d counts.", b.I("n")), "both": "Both are true.", "neither": "Neither counts."}[verdict]
	if note != "" {
		say += " " + note
	}
	if _, err := s.DB.Run("UPDATE clashes SET state='settled',verdict=?,user_id=? WHERE id=?", say, c.UID(), clash); err != nil {
		return err
	}
	if (verdict == "second" || verdict == "neither") && a.S("state") == "open" {
		if err := s.drop(q, a, "dropped", "Not used: see the contradiction with F"+b.S("n")+"."); err != nil {
			return err
		}
	}
	if (verdict == "first" || verdict == "neither") && b.S("state") == "open" {
		if err := s.drop(q, b, "dropped", "Not used: see the contradiction with F"+a.S("n")+"."); err != nil {
			return err
		}
	}
	failed := s.ids("SELECT id FROM branches WHERE inquiry_id=? AND kind='calc' AND state='failed'", q.I("id"))
	for _, id := range failed { // a calculation may have waited for this decision
		_, _ = s.DB.Run("UPDATE branches SET state='waiting',gen=gen+1,note='' WHERE id=?", id)
		s.touch(s.branches(q.I("id")), id)
	}
	s.write(q.I("id"), "", 0, "%s decided the contradiction of F%d and F%d: %s", c.User.S("name"), a.I("n"), b.I("n"), say)
	s.after(q)
	if len(failed) > 0 && q.S("status") == "done" {
		s.goOn(q.I("id"))
	}
	return nil
}

// repeat asks the same tree again. Pages are read anew; passages that did not change are not paid for again.
func (s *store) repeat(q Row, user int64) (int64, error) {
	s.begins.Lock()
	defer s.begins.Unlock()
	if s.DB.Int("SELECT COUNT(*) FROM inquiries WHERE root_id=? AND status IN ('running','paused')", q.I("root_id")) > 0 {
		return 0, userErr("An edition of this inquiry is still being worked on.")
	}
	if err := s.Spend(q.I("workspace_id"), "inquiries", 1); err != nil {
		return 0, err
	}
	now := platform.Now()
	links := from[[]string](q.S("links"))
	pages, _ := s.DB.All("SELECT url FROM sources WHERE inquiry_id=? AND kind='web' ORDER BY id", q.I("id"))
	for _, p := range pages {
		if !slices.Contains(links, p.S("url")) {
			links = append(links, p.S("url"))
		}
	}
	bs := s.branches(q.I("id"))
	var id int64
	err := s.inTx(func(tx *sql.Tx) error {
		var edition int64
		if err := tx.QueryRow("SELECT COALESCE(MAX(edition),0)+1 FROM inquiries WHERE root_id=?", q.I("root_id")).Scan(&edition); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE inquiries SET every='',next_at=0 WHERE root_id=?", q.I("root_id")); err != nil {
			return err
		}
		res, err := tx.Exec("INSERT INTO inquiries(workspace_id,user_id,title,seen,status,models,web,shelves,links,max_depth,max_width,max_branches,max_reads,max_pages,max_tokens,max_cost,max_minutes,root_id,edition,every,next_at,run_at,created_at) SELECT workspace_id,?,title,seen,'running',models,web,shelves,?,max_depth,max_width,max_branches,max_reads,max(max_pages,?),max_tokens,max_cost,max_minutes,root_id,?,?,?,?,? FROM inquiries WHERE id=?",
			user, js(links), len(links), edition, q.S("every"), after(q.S("every"), now), now, now, q.I("id"))
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		made := map[int64]int64{}
		for _, b := range bs {
			if gone(b) || b.I("parent_id") > 0 && made[b.I("parent_id")] == 0 {
				continue
			}
			state := "waiting"
			if slices.ContainsFunc(children(bs, b.I("id")), func(k Row) bool { return !gone(k) }) {
				state = "split"
			}
			var parent any
			if p := made[b.I("parent_id")]; p > 0 {
				parent = p
			}
			formula := b.S("formula")
			res, err := tx.Exec("INSERT INTO branches(workspace_id,inquiry_id,parent_id,origin_id,depth,pos,path,kind,ask,k,formula,by,state,fixed,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,1,?)", b.I("workspace_id"), id, parent, b.I("id"), b.I("depth"), b.I("pos"), b.S("path"), b.S("kind"), b.S("ask"), b.S("k"), formula, b.S("by"), state, now)
			if err != nil {
				return err
			}
			if made[b.I("id")], err = res.LastInsertId(); err != nil {
				return err
			}
		}
		// files and texts of the inquiry itself go along
		_, err = tx.Exec("INSERT INTO sources(workspace_id,inquiry_id,chain,kind,url,name,title,form,charset,dated,size,sha,text_sha,text,blocks,links,part,checked_at,user_id,created_at) SELECT workspace_id,?,chain,kind,url,name,title,form,charset,dated,size,sha,text_sha,text,blocks,links,part,checked_at,user_id,created_at FROM sources WHERE inquiry_id=? AND kind<>'web'", id, q.I("id"))
		return err
	})
	if err != nil {
		return 0, err
	}
	// formulas name findings of the old edition by number; in the new one they go by branch
	for _, b := range s.branches(id) {
		if b.S("kind") != "calc" {
			continue
		}
		f := b.S("formula")
		for _, n := range num.Names(f) {
			if n[0] == 'F' {
				if o, _ := s.DB.One("SELECT b.path FROM findings f JOIN branches b ON b.id=f.branch_id WHERE f.inquiry_id=? AND f.n=?", q.I("id"), n[1:]); o != nil {
					f = replaceName(f, n, "B"+o.S("path"))
				}
			}
		}
		_, _ = s.DB.Run("UPDATE branches SET formula=? WHERE id=?", f, b.I("id"))
	}
	s.write(id, "", 0, "Started as a repeat of the edition of %s.", time.Unix(q.I("created_at"), 0).UTC().Format("2 January 2006"))
	s.start(id)
	return id, nil
}

const stoppedNote = "The inquiry was stopped."

// gone reports whether somebody cut a branch off. Branches that ended with a stopped inquiry are asked again in a repeat.
func gone(b Row) bool { return b.S("state") == "cut" && b.S("note") != stoppedNote }

func replaceName(f, old, new string) string {
	var b strings.Builder
	for i := 0; i < len(f); {
		if len(f)-i >= len(old) && strings.EqualFold(f[i:i+len(old)], old) && (i+len(old) == len(f) || f[i+len(old)] < '0' || f[i+len(old)] > '9') && (i == 0 || !wordByte(f[i-1])) {
			b.WriteString(new)
			i += len(old)
			continue
		}
		b.WriteByte(f[i])
		i++
	}
	return b.String()
}

func wordByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '.'
}

// erase deletes an inquiry with everything that belongs to it.
func (s *store) eraseInquiry(q Row) error {
	id := q.I("id")
	_, _ = s.DB.Run("UPDATE inquiries SET status='stopped' WHERE id=?", id)
	s.interrupt(id)
	for range 100 { // the work ends first, so that nothing is written behind the deletion
		s.mu.Lock()
		r := s.runs[id]
		s.mu.Unlock()
		if r == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	err := s.inTx(func(tx *sql.Tx) error {
		// notes about answers belong to the first edition; they move to the next one that is left
		var next sql.NullInt64
		if err := tx.QueryRow("SELECT MIN(id) FROM inquiries WHERE root_id=? AND id<>?", id, id).Scan(&next); err != nil {
			return err
		}
		if next.Valid {
			for _, t := range []string{"UPDATE memos SET root_id=? WHERE root_id=?", "UPDATE inquiries SET root_id=? WHERE root_id=?"} {
				if _, err := tx.Exec(t, next.Int64, id); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec("UPDATE asks SET reply='',k='gone:'||id WHERE inquiry_id=?", id); err != nil { // the sums stay for the monthly limit
			return err
		}
		_, err := tx.Exec("DELETE FROM inquiries WHERE id=?", id)
		return err
	})
	_, _ = s.DB.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}

func (s *store) sweep() {
	now := platform.Now()
	rs, _ := s.DB.All("SELECT * FROM inquiries WHERE every<>'' AND next_at>0 AND next_at<=? AND status='done'", now)
	for _, q := range rs {
		if s.DB.Int("SELECT COUNT(*) FROM members m JOIN users u ON u.id=m.user_id JOIN workspaces w ON w.id=m.workspace_id WHERE m.workspace_id=? AND m.user_id=? AND m.role<>'viewer' AND u.status='active' AND w.status='active'", q.I("workspace_id"), q.I("user_id")) == 0 {
			_, _ = s.DB.Run("UPDATE inquiries SET every='',next_at=0 WHERE id=?", q.I("id")) // whoever asked is gone
			continue
		}
		if _, err := s.repeat(q, q.I("user_id")); err != nil {
			_, _ = s.DB.Run("UPDATE inquiries SET next_at=? WHERE id=?", now+86400, q.I("id"))
			s.Notify(q.I("user_id"), "“"+platform.Trunc(60, q.S("title"))+"” was not repeated: "+err.Error(), fmt.Sprintf("/app/inquiries/%d", q.I("id")))
		}
	}
	old, _ := s.DB.All("SELECT q.* FROM inquiries q JOIN desks d ON d.workspace_id=q.workspace_id WHERE d.keep_days>0 AND q.status IN ('done','stopped') AND q.every='' AND q.ended_at>0 AND q.ended_at<?-d.keep_days*86400 LIMIT 50", now)
	for _, q := range old {
		_ = s.eraseInquiry(q)
	}
	_, _ = s.DB.Run("DELETE FROM sendings WHERE created_at<?", now-30*86400)
}
