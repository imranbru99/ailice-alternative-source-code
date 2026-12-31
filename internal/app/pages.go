package app

import (
	"database/sql"
	"encoding/csv"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/ailice-alternative-source-code/internal/platform"
)

func (s *store) limitsOf(q Row) []Row {
	r, _ := s.DB.One("SELECT (SELECT COUNT(*) FROM branches WHERE inquiry_id=?) AS branches,COALESCE(SUM("+burnt+"),0) AS tokens,COALESCE(SUM("+paid+"),0) AS cost FROM asks WHERE inquiry_id=?", q.I("id"), q.I("id"))
	return []Row{
		{"Name": "Branches", "Is": platform.Big(r.I("branches")), "Of": platform.Big(q.I("max_branches")), "V": r.I("branches"), "Max": q.I("max_branches")},
		{"Name": "Pages", "Is": platform.Big(q.I("pages")), "Of": platform.Big(q.I("max_pages")), "V": q.I("pages"), "Max": q.I("max_pages")},
		{"Name": "Tokens", "Is": platform.Big(r.I("tokens")), "Of": platform.Big(q.I("max_tokens")), "V": r.I("tokens"), "Max": q.I("max_tokens")},
		{"Name": "Money", "Is": usd(r.I("cost")), "Of": usd(q.I("max_cost")), "V": r.I("cost"), "Max": q.I("max_cost")},
		{"Name": "Minutes", "Is": fmt.Sprint(q.I("ran") / 60), "Of": platform.Big(q.I("max_minutes")), "V": q.I("ran"), "Max": q.I("max_minutes") * 60},
	}
}

// undecided joins the contradictions that still wait for a person.
const undecided = " FROM clashes k JOIN findings a ON a.id=k.a_id JOIN findings b ON b.id=k.b_id JOIN branches x ON x.id=a.branch_id JOIN branches y ON y.id=b.branch_id WHERE k.state='open' AND a.state='open' AND b.state='open' AND x.state<>'cut' AND y.state<>'cut'"

func boundsWith(q Row) []Row {
	out := []Row{}
	for _, b := range bounds {
		v := b.Def
		if q != nil {
			v = q.I(b.Key)
		}
		out = append(out, Row{"Key": b.Key, "Name": b.Name, "Lo": b.Lo, "Hi": b.Hi, "V": v})
	}
	return out
}

func plainUSD(n int64) string { return strconv.FormatFloat(float64(n)/1e6, 'f', -1, 64) }

func (s *store) inquiryRoutes() {
	s.Member("GET /app/inquiries", "viewer", func(c *ctx) error {
		where, args := mine(c, "q")
		if v := strings.TrimSpace(c.F("q")); v != "" {
			where += " AND instr(lower(q.title),lower(?))>0"
			args = append(args, v)
		}
		if v := c.F("status"); slices.Contains([]string{"running", "paused", "done", "stopped"}, v) {
			where += " AND q.status=?"
			args = append(args, v)
		}
		n := s.DB.Int("SELECT COUNT(*) FROM inquiries q WHERE "+where, args...)
		pg := max(1, Row{"n": c.F("page")}.I("n"))
		rs, err := s.DB.All("SELECT q.*,u.name AS by,(SELECT COUNT(*) FROM findings f JOIN branches b ON b.id=f.branch_id WHERE f.inquiry_id=q.id AND f.state='open' AND b.state<>'cut') AS findings,(SELECT COUNT(*)"+undecided+" AND k.inquiry_id=q.id) AS clashes FROM inquiries q LEFT JOIN users u ON u.id=q.user_id WHERE "+where+" ORDER BY q.id DESC LIMIT 30 OFFSET ?", append(args, (min(pg, 1e6)-1)*30)...)
		if err != nil {
			return err
		}
		return c.Render("inquiries", Row{"Title": "Inquiries", "Rows": rs, "N": n, "Q": c.F("q"), "Status": c.F("status"), "Page": pg, "Next": pg + 1, "Prev": pg - 1, "More": n > pg*30, "Write": c.Can("editor")})
	})
	s.Member("GET /app/inquiries/export.csv", "viewer", func(c *ctx) error {
		where, args := mine(c, "q")
		rs, err := s.DB.All("SELECT q.id,q.title,q.status,q.edition,q.created_at,q.ended_at,(SELECT COUNT(*) FROM findings f JOIN branches b ON b.id=f.branch_id WHERE f.inquiry_id=q.id AND f.state='open' AND b.state<>'cut') AS findings,(SELECT COUNT(*)"+undecided+" AND k.inquiry_id=q.id) AS clashes FROM inquiries q WHERE "+where+" ORDER BY q.id LIMIT 100000", args...)
		if err != nil {
			return err
		}
		c.W.Header().Set("Content-Type", "text/csv; charset=utf-8")
		c.W.Header().Set("Content-Disposition", `attachment; filename="inquiries.csv"`)
		w := csv.NewWriter(c.W)
		_ = w.Write([]string{"id", "question", "status", "edition", "findings", "undecided contradictions", "begun", "finished"})
		on := func(n int64) string {
			if n == 0 {
				return ""
			}
			return time.Unix(n, 0).UTC().Format(time.RFC3339)
		}
		for _, r := range rs {
			_ = w.Write([]string{r.S("id"), cell(r.S("title")), r.S("status"), r.S("edition"), r.S("findings"), r.S("clashes"), on(r.I("created_at")), on(r.I("ended_at"))})
		}
		w.Flush()
		return w.Error()
	})
	s.Member("GET /app/inquiries/new", "editor", func(c *ctx) error {
		d := Row{"Title": "Ask a question", "Bounds": boundsWith(nil), "Cost": "0.50", "Question": c.F("question"), "Ready": len(s.engines(c.WSID())) > 0, "Search": s.desk(c.WSID()).S("search") != ""}
		if id := (Row{"n": c.F("outline")}).I("n"); id > 0 {
			o, err := s.Record("outlines", c.WSID(), id)
			if err != nil {
				return err
			}
			d["Outline"], d["Holes"] = o, holes(o.S("question")+"\n"+o.S("tree"))
			if d["Question"] == "" {
				d["Question"] = o.S("question")
			}
		}
		d["Outlines"], _ = s.DB.All("SELECT id,name FROM outlines WHERE workspace_id=? ORDER BY name", c.WSID())
		d["Shelves"], _ = s.DB.All("SELECT s.id,s.name,(SELECT COUNT(*) FROM sources x WHERE x.shelf_id=s.id AND x.old=0) AS n FROM shelves s WHERE s.workspace_id=? ORDER BY s.name COLLATE NOCASE", c.WSID())
		return c.Render("inquiry_new", d)
	})
	s.Member("POST /app/inquiries", "editor", func(c *ctx) error {
		o := order{title: c.F("question"), models: c.F("mode") == "model", web: c.F("web") == "1", links: strings.Split(c.F("links"), "\n"), text: c.F("text"), limits: map[string]int64{}, seen: c.F("seen"), every: c.F("every")}
		for _, v := range c.R.Form["shelf"] {
			if n, _ := strconv.ParseInt(v, 10, 64); n > 0 && !slices.Contains(o.shelves, n) {
				o.shelves = append(o.shelves, n)
			}
		}
		for _, b := range bounds {
			if v := strings.ReplaceAll(c.F(b.Key), ",", ""); v != "" {
				n, err := strconv.ParseInt(v, 10, 64)
				if err != nil {
					return userErr("%s: write a number.", b.Name)
				}
				o.limits[b.Key] = n
			}
		}
		cost := c.F("max_cost")
		if cost == "" {
			cost = "0"
		}
		var err error
		if o.cost, err = dollars(cost); err != nil {
			return err
		}
		tree := c.R.FormValue("tree")
		if id := (Row{"n": c.F("outline")}).I("n"); id > 0 {
			r, err := s.Record("outlines", c.WSID(), id)
			if err != nil {
				return err
			}
			if o.title, tree, err = filled(r, func(i int, _ string) string { return c.F(fmt.Sprintf("hole%d", i)) }); err != nil {
				return err
			}
		}
		if o.tree, err = parseOutline(tree); err != nil {
			return err
		}
		id, err := s.begin(c, o)
		if err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/app/inquiries/%d", id), "")
	})
	s.Member("GET /app/inquiries/{id}", "viewer", func(c *ctx) error {
		q, err := s.inquiry(c, c.ID("id"))
		if err != nil {
			return err
		}
		r := s.report(q)
		d := Row{"Title": fmt.Sprintf("Inquiry %d", q.I("id")), "Q": q, "R": r, "Map": draw(r.streams(), false), "Small": draw(r.streams(), true), "Limits": s.limitsOf(q), "Bounds": boundsWith(q), "Cost": plainUSD(q.I("max_cost")), "Write": c.Can("editor")}
		d["Diary"], _ = s.DB.All("SELECT * FROM diary WHERE inquiry_id=? ORDER BY id DESC LIMIT 60", q.I("id"))
		d["Read"], _ = s.DB.All("SELECT id,title,url,kind,form,shelf_id FROM sources WHERE workspace_id=? AND old=0 AND (inquiry_id=? OR shelf_id IN (SELECT value FROM json_each(?))) ORDER BY inquiry_id IS NULL, id LIMIT 200", c.WSID(), q.I("id"), q.S("shelves"))
		d["Editions"], _ = s.DB.All("SELECT id,edition,created_at,status FROM inquiries WHERE root_id=? AND seen=? AND (seen='team' OR user_id=?) ORDER BY edition DESC", q.I("root_id"), q.S("seen"), c.UID())
		d["Shelves"], _ = s.DB.All("SELECT id,name,id IN (SELECT value FROM json_each(?)) AS picked FROM shelves WHERE workspace_id=? ORDER BY name COLLATE NOCASE", q.S("shelves"), c.WSID())
		if q.S("share") != "" {
			d["Link"] = s.Cfg.BaseURL + "/r/" + q.S("share")
		}
		if u, _ := s.DB.One("SELECT name FROM users WHERE id=?", q.I("user_id")); u != nil {
			d["By"] = u.S("name")
		}
		return c.Render("inquiry", d)
	})
	s.Member("GET /app/inquiries/{id}/branches/{path}", "viewer", func(c *ctx) error {
		q, err := s.inquiry(c, c.ID("id"))
		if err != nil {
			return err
		}
		r := s.report(q)
		var b *reportBranch
		for _, x := range r.Branches {
			if x.S("path") == c.R.PathValue("path") {
				b = x
			}
		}
		if b == nil {
			return platform.ErrNotFound
		}
		kids := []*reportBranch{}
		var up *reportBranch
		for _, x := range r.Branches {
			if x.I("parent_id") == b.I("id") {
				kids = append(kids, x)
			}
			if x.I("id") == b.I("parent_id") {
				up = x
			}
		}
		asks, _ := s.DB.All("SELECT job,model,state,form,tokens,cost,hold,hold_tokens,ms,why FROM asks WHERE branch_id=? ORDER BY id", b.I("id"))
		for _, a := range asks {
			a["usd"] = usd(a.I("cost"))
			if a.S("state") == "unknown" || a.S("state") == "out" {
				a["usd"], a["tokens"] = "up to "+usd(a.I("hold")), a.I("hold_tokens")
			}
		}
		title := "Branch " + b.S("path")
		if b.I("depth") == 0 {
			title = "The question itself"
		}
		read, _ := s.DB.All("SELECT id,title FROM sources WHERE workspace_id=? AND old=0 AND (inquiry_id=? OR shelf_id IN (SELECT value FROM json_each(?))) ORDER BY title COLLATE NOCASE LIMIT 500", c.WSID(), q.I("id"), q.S("shelves"))
		return c.Render("branch", Row{"Title": title, "Q": q, "R": r, "Branch": b, "Kids": kids, "Up": up, "Asks": asks, "Read": read, "Write": c.Can("editor") && q.S("status") != "stopped", "Over": over(b.S("state"))})
	})
	s.Member("POST /app/inquiries/{id}/do", "editor", func(c *ctx) error {
		q, err := s.inquiry(c, c.ID("id"))
		if err != nil {
			return err
		}
		msg, err := s.act(c, q, c.F("do"), c.F("path"), c.F)
		if err != nil {
			return err
		}
		c.Audit("inquiry."+c.F("do"), fmt.Sprintf("#%d %s", q.I("id"), c.F("path")))
		to := fmt.Sprintf("/app/inquiries/%d", q.I("id"))
		if c.F("path") != "" && c.F("do") != "cut" && c.F("do") != "add" {
			to += "/branches/" + c.F("path")
		}
		return c.Go(to, msg)
	})
	s.Member("POST /app/inquiries/{id}/findings/{n}", "editor", func(c *ctx) error {
		q, err := s.inquiry(c, c.ID("id"))
		if err != nil {
			return err
		}
		if err := s.judge(c, q, c.ID("n"), c.F("use") == "1", c.F("note")); err != nil {
			return err
		}
		b, _ := s.DB.One("SELECT b.path FROM findings f JOIN branches b ON b.id=f.branch_id WHERE f.inquiry_id=? AND f.n=?", q.I("id"), c.ID("n"))
		return c.Go(fmt.Sprintf("/app/inquiries/%d/branches/%s", q.I("id"), b.S("path")), "Changed. The answers above are written again.")
	})
	s.Member("POST /app/inquiries/{id}/contradictions/{k}", "editor", func(c *ctx) error {
		q, err := s.inquiry(c, c.ID("id"))
		if err != nil {
			return err
		}
		if err := s.decide(c, q, c.ID("k"), c.F("verdict"), c.F("note")); err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/app/inquiries/%d", q.I("id")), "Decided.")
	})
	s.Member("POST /app/inquiries/{id}/sources", "editor", func(c *ctx) error {
		q, err := s.inquiry(c, c.ID("id"))
		if err != nil {
			return err
		}
		k, err := s.take(c, c.F("url"), c.F("title"), c.F("text"), formFile(c))
		if err != nil {
			return err
		}
		n, err := s.supply(c, q, k, c.F("again") == "1")
		if err != nil {
			return err
		}
		msg := "The source is added."
		if n > 0 {
			msg += " " + plural(n, "question is", "questions are") + " asked again."
		}
		return c.Go(fmt.Sprintf("/app/inquiries/%d", q.I("id")), msg)
	})
	s.Member("POST /app/inquiries/{id}/settings", "editor", func(c *ctx) error {
		q, err := s.inquiry(c, c.ID("id"))
		if err != nil {
			return err
		}
		if every := c.F("every"); every == "" || every == "week" || every == "month" {
			if every != q.S("every") {
				_, _ = s.DB.Run("UPDATE inquiries SET every='',next_at=0 WHERE root_id=?", q.I("root_id"))
				_, _ = s.DB.Run("UPDATE inquiries SET every=?,next_at=? WHERE id=?", every, after(every, platform.Now()), q.I("id"))
			}
		}
		ids := []int64{}
		for _, v := range c.R.Form["shelf"] {
			n, _ := strconv.ParseInt(v, 10, 64)
			if _, err := s.shelf(c, n); err != nil {
				return userErr("One of the collections does not exist.")
			}
			ids = append(ids, n)
		}
		_, _ = s.DB.Run("UPDATE inquiries SET shelves=? WHERE id=?", js(ids), q.I("id"))
		if v := c.F("seen"); q.I("user_id") == c.UID() && (v == "me" || v == "team") && v != q.S("seen") {
			_, _ = s.DB.Run("UPDATE inquiries SET seen=? WHERE root_id=? AND user_id=?", v, q.I("root_id"), c.UID())
			if v == "me" {
				_, _ = s.DB.Run("UPDATE inquiries SET share='' WHERE root_id=?", q.I("root_id"))
			}
		}
		return c.Go(fmt.Sprintf("/app/inquiries/%d", q.I("id")), "Saved.")
	})
	s.Member("POST /app/inquiries/{id}/repeat", "editor", func(c *ctx) error {
		q, err := s.inquiry(c, c.ID("id"))
		if err != nil {
			return err
		}
		id, err := s.repeat(q, c.UID())
		if err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/app/inquiries/%d", id), "The same questions are asked again. Pages are read anew.")
	})
	s.Member("POST /app/inquiries/{id}/share", "editor", func(c *ctx) error {
		q, err := s.inquiry(c, c.ID("id"))
		if err != nil {
			return err
		}
		t, msg := "", "The link does not work any more."
		if c.F("on") == "1" {
			t, msg = platform.Token(16), "Whoever has the link can read this report now."
		}
		if _, err := s.DB.Run("UPDATE inquiries SET share=? WHERE id=?", t, q.I("id")); err != nil {
			return err
		}
		c.Audit("inquiry.share", fmt.Sprintf("#%d %s", q.I("id"), map[bool]string{true: "on", false: "off"}[t != ""]))
		return c.Go(fmt.Sprintf("/app/inquiries/%d", q.I("id")), msg)
	})
	s.Member("POST /app/inquiries/{id}/delete", "editor", func(c *ctx) error {
		q, err := s.inquiry(c, c.ID("id"))
		if err != nil {
			return err
		}
		if !c.Can("manager") && q.I("user_id") != c.UID() {
			return platform.ErrForbidden
		}
		if err := s.eraseInquiry(q); err != nil {
			return err
		}
		c.Audit("inquiry.delete", fmt.Sprintf("#%d", q.I("id")))
		return c.Go("/app/inquiries", "Deleted, with everything it had read for itself.")
	})
	s.Member("GET /app/inquiries/{id}/changes", "viewer", func(c *ctx) error {
		q, err := s.inquiry(c, c.ID("id"))
		if err != nil {
			return err
		}
		d := s.compare(q)
		return c.Render("changes", Row{"Title": "What has changed", "Q": q, "D": d})
	})
	s.Member("GET /app/contradictions", "viewer", func(c *ctx) error {
		where, args := mine(c, "q")
		rs, err := s.DB.All("SELECT k.id,k.why,q.id AS inquiry,q.title,a.n AS an,a.says AS asays,b.n AS bn,b.says AS bsays FROM clashes k JOIN inquiries q ON q.id=k.inquiry_id JOIN findings a ON a.id=k.a_id JOIN findings b ON b.id=k.b_id JOIN branches x ON x.id=a.branch_id JOIN branches y ON y.id=b.branch_id WHERE "+where+" AND k.state='open' AND a.state='open' AND b.state='open' AND x.state<>'cut' AND y.state<>'cut' ORDER BY k.id DESC LIMIT 200", args...)
		if err != nil {
			return err
		}
		return c.Render("contradictions", Row{"Title": "Contradictions", "Rows": rs, "Write": c.Can("editor")})
	})
}

// judge lets a finding count or not.
func (s *store) judge(c *ctx, q Row, n int64, use bool, note string) error {
	f, err := s.finding(q, n)
	if err != nil {
		return err
	}
	state, say := "dropped", oneLine(note, 200)
	if use {
		state, say = "open", ""
	}
	if err := s.drop(q, f, state, say); err != nil {
		return err
	}
	s.write(q.I("id"), "", 0, "%s: finding F%d %s", c.User.S("name"), n, map[bool]string{true: "counts again", false: "does not count"}[use])
	s.after(q)
	return nil
}

// supply gives an inquiry one more source, and asks its unanswered questions again if somebody wants that.
func (s *store) supply(c *ctx, q Row, k keeping, again bool) (int64, error) {
	if q.S("status") == "stopped" {
		return 0, userErr("This inquiry was stopped. Repeat it to work on it again.")
	}
	k.inquiry, k.shelf = q.I("id"), 0
	id, err := s.keep(k)
	if err != nil {
		return 0, err
	}
	if id == 0 {
		return 0, userErr("The inquiry has this text already.")
	}
	s.write(q.I("id"), "", id, "%s added a source", c.User.S("name"))
	if !again {
		s.tell(q)
		return 0, nil
	}
	n := int64(0)
	bs := s.branches(q.I("id"))
	for _, b := range bs {
		if b.S("state") != "empty" || b.S("kind") != "ask" || len(children(bs, b.I("id"))) > 0 {
			continue
		}
		if err := s.inTx(func(tx *sql.Tx) error {
			_, err := tx.Exec("UPDATE branches SET state='waiting',fixed=1,gen=gen+1,missing='',note='' WHERE id=? AND state='empty'", b.I("id"))
			return err
		}); err != nil {
			return n, err
		}
		s.touch(bs, b.I("parent_id"))
		n++
	}
	if n > 0 && q.S("status") != "paused" {
		s.goOn(q.I("id"))
	}
	return n, nil
}

func (s *store) dashboard(c *ctx) (string, Row, error) {
	where, args := mine(c, "q")
	d := Row{"Title": "Overview", "Write": c.Can("editor"), "Manage": c.Can("manager")}
	list := func(more string) []Row {
		rs, _ := s.DB.All("SELECT q.id,q.title,q.status,q.why,q.created_at,q.ended_at,q.edition,(SELECT COUNT(*) FROM findings f JOIN branches b ON b.id=f.branch_id WHERE f.inquiry_id=q.id AND f.state='open' AND b.state<>'cut') AS findings,(SELECT COUNT(*) FROM branches b WHERE b.inquiry_id=q.id AND b.state NOT IN ('waiting','working','split','hand')) AS over,(SELECT COUNT(*) FROM branches b WHERE b.inquiry_id=q.id) AS branches FROM inquiries q WHERE "+where+" AND "+more, args...)
		return rs
	}
	d["Live"] = list("q.status IN ('running','paused') ORDER BY q.id DESC LIMIT 8")
	d["Done"] = list("q.status='done' ORDER BY q.ended_at DESC,q.id DESC LIMIT 6")
	d["N"] = s.DB.Int("SELECT COUNT(*) FROM inquiries q WHERE "+where, args...)
	d["Sources"] = s.DB.Int("SELECT COUNT(*) FROM sources WHERE workspace_id=? AND shelf_id IS NOT NULL AND old=0", c.WSID())
	d["Clashes"] = s.DB.Int("SELECT COUNT(*) FROM clashes k JOIN inquiries q ON q.id=k.inquiry_id JOIN findings a ON a.id=k.a_id JOIN findings b ON b.id=k.b_id JOIN branches x ON x.id=a.branch_id JOIN branches y ON y.id=b.branch_id WHERE "+where+" AND k.state='open' AND a.state='open' AND b.state='open' AND x.state<>'cut' AND y.state<>'cut'", args...)
	d["Spent"] = usd(s.DB.Int("SELECT COALESCE(SUM("+paid+"),0) FROM asks WHERE workspace_id=? AND month=?", c.WSID(), month()))
	d["Ceiling"] = usd(s.desk(c.WSID()).I("ceiling"))
	d["Hands"], _ = s.DB.All("SELECT b.path,b.ask,q.id,q.title FROM branches b JOIN inquiries q ON q.id=b.inquiry_id WHERE "+where+" AND b.state='hand' AND b.taker=? LIMIT 10", append(args, c.UID())...)
	d["Again"] = list("q.every<>'' AND q.next_at>0 ORDER BY q.next_at LIMIT 5")
	if last, _ := s.DB.One("SELECT q.* FROM inquiries q WHERE "+where+" AND q.status='done' AND (SELECT COUNT(*) FROM branches b WHERE b.inquiry_id=q.id)>3 ORDER BY q.ended_at DESC,q.id DESC LIMIT 1", args...); last != nil {
		r := s.report(last)
		d["Last"], d["Map"], d["Small"] = last, draw(r.streams(), false), draw(r.streams(), true)
	}
	return "dashboard", d, nil
}

// starter gives a new workspace a collection with one text, so that the first question can be asked at once.
func (s *store) starter(ws, owner int64) error {
	id, err := s.DB.Insert("shelves", Row{"workspace_id": ws, "name": "First sources", "note": "An invented example to try things out. Replace it with your own.", "user_id": owner, "created_at": platform.Now()})
	if err != nil {
		return err
	}
	for _, x := range sample.Sources {
		if err := s.keepText(ws, owner, id, x.Title, x.Name, x.Text); err != nil {
			return err
		}
	}
	return s.starterOutlines(ws, owner)
}

func (s *store) starterOutlines(ws, owner int64) error {
	now := platform.Now()
	for _, o := range [][3]string{
		{"Look at a supplier", "Is {supplier} a good choice for {product}?", "What does {product} from {supplier} cost?\nHow long is the delivery time of {supplier}?\nWhat guarantee does {supplier} give?\nWhat complaints about {supplier} are there?"},
		{"Cost over some years", "What does {thing} cost over five years?", "What is the price of {thing}?\nWhat does {thing} cost in a year?\nFive years in all = B1 + B2 * 5"},
	} {
		if _, err := s.DB.Insert("outlines", Row{"workspace_id": ws, "name": o[0], "question": o[1], "tree": o[2], "created_by": owner, "created_at": now, "updated_at": now}); err != nil {
			return err
		}
	}
	return nil
}
