package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/imranbru99/ailice-alternative-source-code/internal/form"
	"github.com/imranbru99/ailice-alternative-source-code/internal/platform"
	"github.com/imranbru99/ailice-alternative-source-code/internal/quote"
	"github.com/imranbru99/ailice-alternative-source-code/internal/read"
)

// keeping describes a source that is about to be kept.
type keeping struct {
	ws, user, shelf, inquiry int64
	kind, url, asked, name   string
	doc                      *read.Doc
	sha                      string
	size                     int
	chain                    int64 // the first copy, when this is a newer one
}

func shaOf(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// keep stores the text of a source with its places and check sum. The same text twice in one place is kept once; then the id is 0.
func (s *store) keep(k keeping) (int64, error) {
	w, _ := s.DB.One("SELECT * FROM workspaces WHERE id=?", k.ws)
	d := k.doc
	title := d.Title
	if title == "" {
		title = k.name
	}
	if title == "" {
		title = k.url
	}
	if title == "" {
		title = "Text without a title"
	}
	links := d.Links
	if k.kind != "web" || links == nil {
		links = []read.Link{}
	}
	cut := 0
	if d.Cut {
		cut = 1
	}
	most, limited := s.PlanOf(w).Limits["sources"]
	var id int64
	err := s.inTx(func(tx *sql.Tx) error {
		var n int64
		// a page may take a minute to arrive, and its place may be deleted meanwhile
		if err := tx.QueryRow("SELECT (SELECT COUNT(*) FROM shelves WHERE id=? AND ?=0)+(SELECT COUNT(*) FROM inquiries WHERE id=?)", k.shelf, k.inquiry, k.inquiry).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return userErr("The place for this source was deleted meanwhile.")
		}
		if k.chain > 0 {
			if err := tx.QueryRow("SELECT COUNT(*) FROM sources WHERE chain=?", k.chain).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return userErr("This source was deleted meanwhile.")
			}
		}
		if err := tx.QueryRow("SELECT COUNT(*) FROM sources WHERE workspace_id=?", k.ws).Scan(&n); err != nil {
			return err
		}
		if limited && most >= 0 && n >= most {
			return userErr("Your plan keeps %d sources. Delete some or choose a larger plan.", most)
		}
		where, at := "shelf_id", k.shelf
		if k.inquiry > 0 {
			where, at = "inquiry_id", k.inquiry
		}
		if err := tx.QueryRow("SELECT COUNT(*) FROM sources WHERE "+where+"=? AND old=0 AND text_sha=? AND url=?", at, platform.Hash(d.Text), k.url).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		var shelf, inquiry any
		if k.inquiry > 0 {
			inquiry = k.inquiry
		} else {
			shelf = k.shelf
		}
		if k.chain > 0 {
			if _, err := tx.Exec("UPDATE sources SET old=1 WHERE chain=?", k.chain); err != nil {
				return err
			}
		}
		res, err := tx.Exec("INSERT INTO sources(workspace_id,shelf_id,inquiry_id,chain,kind,url,name,title,form,charset,dated,size,sha,text_sha,text,blocks,links,part,checked_at,user_id,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			k.ws, shelf, inquiry, k.chain, k.kind, k.url, k.name, platform.Trunc(200, title), d.Kind, d.Charset, d.Dated, k.size, k.sha, platform.Hash(d.Text), d.Text, js(d.Blocks), js(links), cut, platform.Now(), k.user, platform.Now())
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil || k.chain > 0 {
			return err
		}
		_, err = tx.Exec("UPDATE sources SET chain=id WHERE id=?", id)
		return err
	})
	return id, err
}

// source finds a source that the person or key may see: on a shelf of the workspace, or in an inquiry that they may see.
func (s *store) source(c *ctx, id int64) (Row, error) {
	r, err := s.DB.One("SELECT * FROM sources WHERE id=? AND workspace_id=?", id, c.WSID())
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, platform.ErrNotFound
	}
	if q := r.I("inquiry_id"); q > 0 {
		if _, err := s.inquiry(c, q); err != nil {
			return nil, platform.ErrNotFound
		}
	}
	return r, nil
}

func (s *store) shelf(c *ctx, id int64) (Row, error) {
	r, err := s.DB.One("SELECT * FROM shelves WHERE id=? AND workspace_id=?", id, c.WSID())
	if err == nil && r == nil {
		err = platform.ErrNotFound
	}
	return r, err
}

// refusal turns a problem with a source into a message for people.
func refusal(err error) error {
	var no read.Refusal
	switch {
	case errors.As(err, &no):
		return platform.UserError(string(no))
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return userErr("The page did not arrive in time.")
	}
	return err
}

// take reads what somebody hands over: a link, a file, or text. Exactly one of them.
func (s *store) take(c *ctx, address, title, text string, file func() (string, string, []byte, error)) (keeping, error) {
	k := keeping{ws: c.WSID(), user: c.UID()}
	name, ctype, raw, err := file()
	if err != nil {
		return k, err
	}
	n := 0
	for _, on := range []bool{address != "", strings.TrimSpace(text) != "", raw != nil} {
		if on {
			n++
		}
	}
	if n != 1 {
		return k, userErr("Give one of the three: a link, a file, or text.")
	}
	switch {
	case address != "":
		if !s.Allow(fmt.Sprintf("page:%d", c.WSID()), 60, time.Hour) {
			return k, userErr("This workspace has opened 60 pages by hand in the last hour. Try again later.")
		}
		x, cancel := context.WithTimeout(c.R.Context(), 60*time.Second)
		defer cancel()
		p, err := s.pages.Get(x, address, time.Duration(s.desk(c.WSID()).I("pause"))*time.Second)
		if err != nil {
			return k, refusal(err)
		}
		k.kind, k.url, k.doc, k.sha, k.size = "web", p.URL, p.Doc, p.Sha, p.Size
	case raw != nil:
		d, err := read.Any(name, ctype, raw)
		if err != nil {
			return k, refusal(err)
		}
		k.kind, k.name, k.doc, k.sha, k.size = "file", fileName(name), d, shaOf(raw), len(raw)
	default:
		if len(text) > read.MaxText {
			return k, userErr("The text is longer than 1 MB. Send it as a file.")
		}
		d, err := read.Any("", "text/plain; charset=utf-8", []byte(text))
		if err != nil {
			return k, refusal(err)
		}
		k.kind, k.doc, k.sha, k.size = "text", d, shaOf([]byte(text)), len(text)
	}
	if t := strings.Join(strings.Fields(read.Clean(title)), " "); t != "" {
		k.doc.Title = platform.Trunc(200, t)
	}
	return k, nil
}

func fileName(s string) string {
	s = path.Base(strings.ReplaceAll(read.Clean(s), `\`, "/"))
	return platform.Trunc(120, strings.Map(func(r rune) rune {
		if strings.ContainsRune("\n\t\"<>", r) {
			return -1
		}
		return r
	}, s))
}

func formFile(c *ctx) func() (string, string, []byte, error) {
	return func() (string, string, []byte, error) {
		f, h, err := c.R.FormFile("file")
		if errors.Is(err, http.ErrMissingFile) || errors.Is(err, http.ErrNotMultipart) {
			return "", "", nil, nil
		}
		if err != nil {
			return "", "", nil, userErr("The file did not arrive completely. The limit is 5 MB.")
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, read.MaxRaw+1))
		if err != nil {
			return "", "", nil, err
		}
		if h.Filename == "" && len(b) == 0 {
			return "", "", nil, nil
		}
		if len(b) == 0 {
			return "", "", nil, userErr("The file is empty.")
		}
		return h.Filename, "", b, nil
	}
}

func noFile() (string, string, []byte, error) { return "", "", nil, nil }

// traces counts what rests on sources: the findings, and the calculations made from them.
func (s *store) traces(ids []int64) (findings []Row) {
	fs, _ := s.DB.All("SELECT id,inquiry_id,branch_id,n FROM findings WHERE state<>'gone' AND source_id IN (SELECT value FROM json_each(?))", js(ids))
	seen := map[int64]bool{}
	for _, f := range fs {
		seen[f.I("id")] = true
	}
	for i := 0; i < len(fs); i++ { // calculations with these findings, and calculations with those
		more, _ := s.DB.All("SELECT id,inquiry_id,branch_id,n FROM findings WHERE inquiry_id=? AND state<>'gone' AND kind='calc' AND EXISTS(SELECT 1 FROM json_each(refs) WHERE value=?)", fs[i].I("inquiry_id"), fs[i].I("n"))
		for _, m := range more {
			if !seen[m.I("id")] {
				seen[m.I("id")] = true
				fs = append(fs, m)
			}
		}
	}
	return fs
}

// erase deletes sources and every word that was taken from them: quotations, statements, answers, calculations, stored replies of models.
func (s *store) erase(ids []int64) error {
	fs := s.traces(ids)
	fids := []int64{}
	inquiries := map[int64]bool{}
	for _, f := range fs {
		fids = append(fids, f.I("id"))
		inquiries[f.I("inquiry_id")] = true
	}
	type cell struct{ branch, seq int64 }
	cells := []cell{}
	stale := map[int64][]int64{}
	for _, f := range fs {
		as, _ := s.DB.All("SELECT a.branch_id,a.seq FROM answers a JOIN branches b ON b.id=a.branch_id WHERE b.inquiry_id=? AND EXISTS(SELECT 1 FROM json_each(a.refs) WHERE value=?)", f.I("inquiry_id"), f.I("n"))
		for _, a := range as {
			cells = append(cells, cell{a.I("branch_id"), a.I("seq")})
		}
		stale[f.I("inquiry_id")] = append(stale[f.I("inquiry_id")], f.I("branch_id"))
	}
	err := s.inTx(func(tx *sql.Tx) error {
		run := func(q string, a ...any) error { _, err := tx.Exec(q, a...); return err }
		l, src := js(fids), js(ids)
		if err := errors.Join(
			run("DELETE FROM clashes WHERE a_id IN (SELECT value FROM json_each(?)) OR b_id IN (SELECT value FROM json_each(?))", l, l),
			run("DELETE FROM memos WHERE (workspace_id,text_sha) IN (SELECT workspace_id,text_sha FROM sources WHERE id IN (SELECT value FROM json_each(?)))", src),
			run("UPDATE asks SET reply='',form=CASE WHEN form IN ('','ok') THEN form ELSE 'refused' END,wipe=(state='out') WHERE state IN ('done','out') AND inquiry_id IN (SELECT inquiry_id FROM findings WHERE id IN (SELECT value FROM json_each(?)) UNION SELECT q.id FROM inquiries q JOIN sources s ON s.workspace_id=q.workspace_id WHERE s.id IN (SELECT value FROM json_each(?)))", l, src),
			run("UPDATE findings SET state='gone',says='',quote='',under='',place='',doubt='',figure='',steps='[]',note='',source_id=NULL WHERE id IN (SELECT value FROM json_each(?))", l),
			run("DELETE FROM diary WHERE text LIKE '%, because %' AND inquiry_id IN (SELECT q.id FROM inquiries q JOIN sources s ON s.workspace_id=q.workspace_id WHERE s.id IN (SELECT value FROM json_each(?)))", src), // reasons can name a number that a model had read
			run("DELETE FROM sources WHERE id IN (SELECT value FROM json_each(?))", src),
		); err != nil {
			return err
		}
		for _, a := range cells {
			if err := run("DELETE FROM answers WHERE branch_id=? AND seq=?", a.branch, a.seq); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for q, bs := range stale {
		all := s.branches(q)
		for _, b := range bs {
			s.touch(all, b)
		}
		s.write(q, "", 0, "A source was deleted. What was taken from it is gone too.")
		s.refresh(q)
	}
	_, _ = s.DB.Exec("PRAGMA wal_checkpoint(TRUNCATE)") // nothing stays behind in the journal of the database
	return nil
}

// refresh sums up again where the answers are out of date. With models that costs requests, so then people decide.
func (s *store) refresh(id int64) {
	q, _ := s.DB.One("SELECT * FROM inquiries WHERE id=?", id)
	if q == nil {
		return
	}
	s.tell(q)
	if q.S("status") == "running" {
		s.start(id)
		return
	}
	if q.S("status") == "done" && (q.I("models") == 0 || len(s.engines(q.I("workspace_id"))) == 0) {
		if n, _ := s.DB.Changed("UPDATE inquiries SET status='running',run_at=? WHERE id=? AND status='done' AND EXISTS(SELECT 1 FROM branches WHERE inquiry_id=? AND state IN ('waiting','split'))", platform.Now(), id, id); n > 0 {
			s.start(id)
		}
	}
}

func (s *store) sourceRoutes() {
	s.Member("GET /app/shelves", "viewer", func(c *ctx) error {
		rs, err := s.DB.All("SELECT s.*,(SELECT COUNT(*) FROM sources x WHERE x.shelf_id=s.id AND x.old=0) AS n,(SELECT MAX(created_at) FROM sources x WHERE x.shelf_id=s.id) AS last FROM shelves s WHERE s.workspace_id=? ORDER BY s.name COLLATE NOCASE", c.WSID())
		if err != nil {
			return err
		}
		return c.Render("shelves", Row{"Title": "Sources", "Rows": rs, "Write": c.Can("editor")})
	})
	s.Member("POST /app/shelves", "editor", func(c *ctx) error {
		id, err := s.newShelf(c, c.F("name"), c.F("note"))
		if err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/app/shelves/%d", id), "The collection is ready. Add the first source.")
	})
	s.Member("GET /app/shelves/{id}", "viewer", func(c *ctx) error {
		sh, err := s.shelf(c, c.ID("id"))
		if err != nil {
			return err
		}
		rs, err := s.DB.All("SELECT id,title,kind,form,url,size,dated,created_at,(SELECT COUNT(*) FROM findings f WHERE f.source_id=sources.id) AS used,(SELECT COUNT(*) FROM sources o WHERE o.chain=sources.chain) AS copies FROM sources WHERE shelf_id=? AND old=0 ORDER BY id DESC LIMIT 1000", sh.I("id"))
		if err != nil {
			return err
		}
		return c.Render("shelf", Row{"Title": sh.S("name"), "Shelf": sh, "Rows": rs, "Write": c.Can("editor"), "Own": c.Can("manager") || sh.I("user_id") == c.UID()})
	})
	s.Member("POST /app/shelves/{id}", "editor", func(c *ctx) error {
		sh, err := s.shelf(c, c.ID("id"))
		if err != nil {
			return err
		}
		name, note, err := shelfForm(c.F("name"), c.F("note"))
		if err != nil {
			return err
		}
		if _, err := s.DB.Run("UPDATE shelves SET name=?,note=? WHERE id=?", name, note, sh.I("id")); err != nil {
			return err
		}
		return c.Go("", "Saved.")
	})
	s.Member("POST /app/shelves/{id}/delete", "editor", func(c *ctx) error {
		sh, err := s.shelf(c, c.ID("id"))
		if err != nil {
			return err
		}
		if !c.Can("manager") && sh.I("user_id") != c.UID() {
			return platform.ErrForbidden
		}
		ids := s.ids("SELECT id FROM sources WHERE shelf_id=?", sh.I("id"))
		if err := s.erase(ids); err != nil {
			return err
		}
		if _, err := s.DB.Run("DELETE FROM shelves WHERE id=?", sh.I("id")); err != nil {
			return err
		}
		c.Audit("collection.delete", fmt.Sprintf("%d sources", len(ids)))
		return c.Go("/app/shelves", "The collection and everything taken from it is deleted.")
	})
	s.Member("POST /app/shelves/{id}/sources", "editor", func(c *ctx) error {
		sh, err := s.shelf(c, c.ID("id"))
		if err != nil {
			return err
		}
		k, err := s.take(c, c.F("url"), c.F("title"), c.F("text"), formFile(c))
		if err != nil {
			return err
		}
		k.shelf = sh.I("id")
		id, err := s.keep(k)
		if err != nil {
			return err
		}
		if id == 0 {
			return userErr("This text is in the collection already.")
		}
		c.Audit("source.add", k.kind)
		return c.Go(fmt.Sprintf("/app/shelves/%d", sh.I("id")), "The source is kept.")
	})
	s.Member("GET /app/sources/{id}", "viewer", s.readerPage)
	s.Member("GET /app/sources/{id}/text", "viewer", func(c *ctx) error {
		r, err := s.source(c, c.ID("id"))
		if err != nil {
			return err
		}
		return download(c, "text/plain; charset=utf-8", fmt.Sprintf("source-%d.txt", r.I("id")), r.S("text"))
	})
	s.Member("POST /app/sources/{id}/again", "editor", func(c *ctx) error {
		r, err := s.source(c, c.ID("id"))
		if err != nil {
			return err
		}
		if r.S("kind") != "web" || r.I("shelf_id") == 0 {
			return userErr("Only web pages in a collection can be read again. An inquiry reads its own pages again when you repeat it.")
		}
		k, err := s.take(c, r.S("url"), "", "", noFile)
		if err != nil {
			return err
		}
		k.shelf, k.chain, k.url = r.I("shelf_id"), r.I("chain"), r.S("url")
		id, err := s.keep(k)
		if err != nil {
			return err
		}
		if id == 0 {
			_, _ = s.DB.Run("UPDATE sources SET checked_at=? WHERE id=?", platform.Now(), r.I("id"))
			return c.Go(fmt.Sprintf("/app/sources/%d", r.I("id")), "The page has the same text as before.")
		}
		return c.Go(fmt.Sprintf("/app/sources/%d", id), "The page has changed. The new text is kept, and the old copy stays.")
	})
	s.Member("POST /app/sources/{id}/move", "editor", func(c *ctx) error {
		r, err := s.source(c, c.ID("id"))
		if err != nil {
			return err
		}
		if r.I("inquiry_id") == 0 {
			return userErr("This source is in a collection already.")
		}
		q, err := s.inquiry(c, r.I("inquiry_id"))
		if err != nil {
			return err
		}
		if err := s.may(c, q); err != nil {
			return err
		}
		sh, err := s.shelf(c, Row{"n": c.F("shelf")}.I("n"))
		if err != nil {
			return userErr("Choose a collection.")
		}
		// the inquiry keeps its access: the collection is added to what it may read
		ids := from[[]int64](q.S("shelves"))
		has := false
		for _, i := range ids {
			has = has || i == sh.I("id")
		}
		if !has {
			ids = append(ids, sh.I("id"))
		}
		if err := s.inTx(func(tx *sql.Tx) error {
			_, e1 := tx.Exec("UPDATE sources SET shelf_id=?,inquiry_id=NULL WHERE id=?", sh.I("id"), r.I("id"))
			_, e2 := tx.Exec("UPDATE inquiries SET shelves=? WHERE id=?", js(ids), q.I("id"))
			return errors.Join(e1, e2)
		}); err != nil {
			return err
		}
		return c.Go("", "Everybody in the workspace finds this source in “"+sh.S("name")+"” now.")
	})
	s.Member("GET /app/sources/{id}/delete", "editor", func(c *ctx) error {
		r, err := s.source(c, c.ID("id"))
		if err != nil {
			return err
		}
		if err := s.mayDelete(c, r); err != nil {
			return err
		}
		one, all := s.copies(c, r)
		return c.Render("source_delete", Row{"Title": "Delete a source", "R": r, "One": s.count(one), "All": s.count(all), "Versions": len(one), "Copies": len(all) - len(one)})
	})
	s.Member("POST /app/sources/{id}/delete", "editor", func(c *ctx) error {
		r, err := s.source(c, c.ID("id"))
		if err != nil {
			return err
		}
		if err := s.mayDelete(c, r); err != nil {
			return err
		}
		ids, all := s.copies(c, r)
		if c.F("all") == "1" {
			ids = all
		}
		if err := s.erase(ids); err != nil {
			return err
		}
		c.Audit("source.delete", fmt.Sprintf("%d copies", len(ids)))
		to := fmt.Sprintf("/app/shelves/%d", r.I("shelf_id"))
		if r.I("shelf_id") == 0 {
			to = fmt.Sprintf("/app/inquiries/%d", r.I("inquiry_id"))
		}
		return c.Go(to, "The source is deleted, and everything that was taken from it.")
	})
}

func shelfForm(name, note string) (string, string, error) {
	name = strings.Join(strings.Fields(read.Clean(name)), " ")
	if name == "" || utf8.RuneCountInString(name) > 80 || utf8.RuneCountInString(note) > 500 {
		return "", "", userErr("A collection needs a name of at most 80 letters, and a note of at most 500.")
	}
	return name, note, nil
}

func (s *store) newShelf(c *ctx, name, note string) (int64, error) {
	name, note, err := shelfForm(name, note)
	if err != nil {
		return 0, err
	}
	if s.DB.Int("SELECT COUNT(*) FROM shelves WHERE workspace_id=?", c.WSID()) >= 500 {
		return 0, userErr("A workspace has at most 500 collections.")
	}
	c.Audit("collection.create", name)
	return s.DB.Insert("shelves", Row{"workspace_id": c.WSID(), "name": name, "note": note, "user_id": c.UID(), "created_at": platform.Now()})
}

func (s *store) ids(q string, a ...any) []int64 {
	rs, _ := s.DB.All(q, a...)
	out := []int64{}
	for _, r := range rs {
		out = append(out, r.I("id"))
	}
	return out
}

type tally struct{ Findings, Inquiries int64 }

func (s *store) count(ids []int64) tally {
	fs, in := s.traces(ids), map[int64]bool{}
	for _, f := range fs {
		in[f.I("inquiry_id")] = true
	}
	return tally{int64(len(fs)), int64(len(in))}
}

// copies lists all versions of a source, and also the copies with the same address or text elsewhere that the person may see and delete.
func (s *store) copies(c *ctx, r Row) (one, all []int64) {
	one = s.ids("SELECT id FROM sources WHERE chain=? AND workspace_id=? AND COALESCE(shelf_id,0)=? AND COALESCE(inquiry_id,0)=?", r.I("chain"), c.WSID(), r.I("shelf_id"), r.I("inquiry_id"))
	all = append(all, one...)
	rs, _ := s.DB.All("SELECT * FROM sources WHERE workspace_id=? AND (text_sha=? OR url<>'' AND url=?)", c.WSID(), r.S("text_sha"), r.S("url"))
	for _, x := range rs {
		has := false
		for _, i := range all {
			has = has || i == x.I("id")
		}
		if _, err := s.source(c, x.I("id")); err == nil && !has && s.mayDelete(c, x) == nil {
			all = append(all, x.I("id"))
		}
	}
	return one, all
}

func (s *store) mayDelete(c *ctx, r Row) error {
	if c.Can("manager") || r.I("user_id") == c.UID() {
		return nil
	}
	return platform.ErrForbidden
}

// piece is a stretch of a source for the page: plain, or marked as a finding.
type piece struct {
	Text  string
	Mark  int64
	Here  bool
	First bool // where the marked stretch begins
}

type shown struct {
	read.Block
	Label  string
	Pieces []piece
	Cells  [][]piece
}

const perPage = 400 // blocks on one page of the reader

func (s *store) readerPage(c *ctx) error {
	r, err := s.source(c, c.ID("id"))
	if err != nil {
		return err
	}
	text, bs := r.S("text"), from[[]read.Block](r.S("blocks"))
	var q Row
	branches := []Row{}
	if id := (Row{"n": c.F("inquiry")}).I("n"); id > 0 {
		if q, err = s.inquiry(c, id); err != nil {
			return err
		}
	} else if r.I("inquiry_id") > 0 {
		q, _ = s.inquiry(c, r.I("inquiry_id"))
	}
	marks := []Row{}
	if q != nil {
		marks, _ = s.DB.All("SELECT n,a,z FROM findings WHERE inquiry_id=? AND source_id=? AND state='open' AND kind='quote' ORDER BY a", q.I("id"), r.I("id"))
		if c.Can("editor") && s.may(c, q) == nil {
			for _, b := range s.branches(q.I("id")) {
				if b.S("state") != "cut" && b.S("kind") == "ask" {
					branches = append(branches, b)
				}
			}
		}
	}
	a, z := int(Row{"n": c.F("from")}.I("n")), int(Row{"n": c.F("to")}.I("n"))
	if a < 0 || z > len(text) || a >= z {
		a, z = 0, 0
	} else {
		a, z = quote.Snap(text, a, z)
	}
	if words := c.F("find"); words != "" && z == 0 {
		if at := quote.Find(text, words); len(at) > 0 {
			a, z = at[0].From, at[0].To
		}
	}
	page := int(max(1, Row{"n": c.F("page")}.I("n")))
	if z > 0 && c.F("page") == "" && len(bs) > 0 {
		page = read.At(bs, a)/perPage + 1
	}
	last := max(1, (len(bs)+perPage-1)/perPage)
	page = min(page, last)
	out := blocksOf(text, bs, (page-1)*perPage, page*perPage, marks, a, z)
	versions, _ := s.DB.All("SELECT id,created_at,sha,old FROM sources WHERE chain=? AND COALESCE(shelf_id,0)=? AND COALESCE(inquiry_id,0)=? ORDER BY id DESC", r.I("chain"), r.I("shelf_id"), r.I("inquiry_id"))
	shelves := []Row{}
	if r.I("inquiry_id") > 0 && c.Can("editor") {
		shelves, _ = s.DB.All("SELECT id,name FROM shelves WHERE workspace_id=? ORDER BY name", c.WSID())
	}
	return c.Render("reader", Row{"Title": r.S("title"), "R": r, "Blocks": out, "Q": q, "Branches": branches, "Branch": c.F("branch"), "Versions": versions, "Shelves": shelves, "Page": page, "Last": last, "Next": page + 1, "Prev": page - 1, "Write": c.Can("editor"), "Delete": s.mayDelete(c, r) == nil, "Found": z > 0, "Find": c.F("find"), "N": len(bs)})
}

// blocksOf prepares the blocks of a text for the page.
func blocksOf(text string, bs []read.Block, first, last int, marks []Row, a, z int) []shown {
	out := []shown{}
	for i := first; i < min(len(bs), last); i++ {
		b := bs[i]
		x := shown{Block: b}
		x.Label = read.Place(text, bs, b.From, b.To)
		if b.Kind == "row" {
			at := b.From
			for cell := range strings.SplitSeq(text[b.From:b.To], "\t") {
				x.Cells = append(x.Cells, pieces(text, at, at+len(cell), marks, a, z))
				at += len(cell) + 1
			}
		} else {
			x.Pieces = pieces(text, b.From, b.To, marks, a, z)
		}
		out = append(out, x)
	}
	return out
}

// pieces cuts a stretch where findings begin and end.
func pieces(text string, from, to int, marks []Row, a, z int) []piece {
	cuts := []int{from, to}
	add := func(p int) {
		if p > from && p < to {
			cuts = append(cuts, p)
		}
	}
	add(a)
	add(z)
	for _, m := range marks {
		add(int(m.I("a")))
		add(int(m.I("z")))
	}
	slices.Sort(cuts)
	out := []piece{}
	for i := 0; i+1 < len(cuts); i++ {
		if cuts[i] == cuts[i+1] {
			continue
		}
		p := piece{Text: text[cuts[i]:cuts[i+1]], Here: z > 0 && cuts[i] >= a && cuts[i+1] <= z}
		p.First = p.Here && cuts[i] == a
		for _, m := range marks {
			if int64(cuts[i]) >= m.I("a") && int64(cuts[i+1]) <= m.I("z") {
				p.Mark = m.I("n")
				p.First = p.First || !p.Here && int64(cuts[i]) == m.I("a")
				break
			}
		}
		out = append(out, p)
	}
	return out
}

func abs(n int) int { return max(n, -n) }

// personFinding writes a finding that a person made. The words must stand in the source.
func (s *store) personFinding(c *ctx, b, src Row, words, says, doubt string, at int) (int64, error) {
	text := src.S("text")
	spans := quote.Find(text, words)
	if len(spans) == 0 || quote.Letters(words) < 2 {
		return 0, userErr("These words do not stand in the source, so they are not accepted as a quotation.")
	}
	sp := spans[0]
	if at >= 0 {
		for _, x := range spans { // the words may stand there several times; the marked place counts
			if abs(x.From-at) < abs(sp.From-at) {
				sp = x
			}
		}
	}
	if quote.Letters(text[sp.From:sp.To]) > 900 {
		return 0, userErr("The quotation is too long. Choose one or two sentences.")
	}
	says = platform.Trunc(300, strings.Join(strings.Fields(read.Clean(says)), " "))
	if says == "" {
		says = platform.Trunc(300, strings.Join(strings.Fields(text[sp.From:sp.To]), " "))
	} else if n := form.Strange(says, text[sp.From:sp.To]+" "+b.S("ask")); n != "" {
		return 0, userErr("The statement has the number %s, which does not stand in the quotation.", n)
	}
	return s.keepQuote(b, "waiting,working,split,hand,done,empty,failed", material{src, from[[]read.Block](src.S("blocks"))}, sp.From, sp.To, says, platform.Trunc(200, read.Clean(doubt)), "person", c.UID())
}

func download(c *ctx, typ, name, body string) error {
	c.W.Header().Set("Content-Type", typ)
	c.W.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	c.W.Header().Set("X-Content-Type-Options", "nosniff")
	_, err := io.WriteString(c.W, body)
	return err
}
