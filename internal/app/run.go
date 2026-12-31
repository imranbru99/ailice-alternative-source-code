package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/ailice-alternative-source-code/internal/agent"
	"github.com/imranbru99/ailice-alternative-source-code/internal/find"
	"github.com/imranbru99/ailice-alternative-source-code/internal/form"
	"github.com/imranbru99/ailice-alternative-source-code/internal/num"
	"github.com/imranbru99/ailice-alternative-source-code/internal/platform"
	"github.com/imranbru99/ailice-alternative-source-code/internal/read"
)

var jobKeys = func() []string {
	out := []string{}
	for _, j := range form.Jobs {
		out = append(out, j.Key)
	}
	return out
}()

const side = 3 // branches of one inquiry that are worked on at the same time

// run is the work on one inquiry.
type run struct {
	*store
	id    int64
	ws    int64
	ctx   context.Context
	stop  context.CancelFunc
	wake  chan struct{}
	again bool // guarded by store.mu
	mu    sync.Mutex
	cuts  map[int64]context.CancelFunc
	dead  map[int64]string // models that refused for a reason that does not pass
	urls  map[string]bool
	cache map[int64][]find.Passage
}

// start lets the work on an inquiry begin, or tells a running one to look again.
func (s *store) start(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.base.Err() != nil {
		return
	}
	if r := s.runs[id]; r != nil {
		r.again = true
		select {
		case r.wake <- struct{}{}:
		default:
		}
		return
	}
	x, cancel := context.WithCancel(s.base)
	r := &run{store: s, id: id, ctx: x, stop: cancel, wake: make(chan struct{}, 1), cuts: map[int64]context.CancelFunc{}, dead: map[int64]string{}, urls: map[string]bool{}, cache: map[int64][]find.Passage{}}
	s.runs[id] = r
	s.wg.Add(1)
	go r.drive()
}

// interrupt stops the requests of single branches that are out, or of all branches.
func (s *store) interrupt(id int64, branches ...int64) {
	s.mu.Lock()
	r := s.runs[id]
	s.mu.Unlock()
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for b, cancel := range r.cuts {
		if len(branches) == 0 || slices.Contains(branches, b) {
			cancel()
		}
	}
}

// pickUp continues after a restart. A request that was out may have been paid, so it is never sent again by itself.
func (s *store) pickUp() error {
	if _, err := s.DB.Exec("UPDATE asks SET state='unknown',why='the server stopped while the request was out' WHERE state='out'"); err != nil {
		return err
	}
	if _, err := s.DB.Exec("UPDATE branches SET state=CASE WHEN stale=1 OR EXISTS(SELECT 1 FROM branches c WHERE c.parent_id=branches.id) THEN 'split' ELSE 'waiting' END WHERE state='working'"); err != nil {
		return err
	}
	if _, err := s.DB.Run("UPDATE inquiries SET run_at=? WHERE status='running'", platform.Now()); err != nil {
		return err
	}
	rs, err := s.DB.All("SELECT id FROM inquiries WHERE status='running'")
	if err != nil {
		return err
	}
	for _, r := range rs {
		s.start(r.I("id"))
	}
	_, err = s.DB.Run("UPDATE trials SET status='stopped',why='The server was restarted.',ended_at=? WHERE status='running'", platform.Now())
	return err
}

func (r *run) row() Row {
	q, _ := r.DB.One("SELECT * FROM inquiries WHERE id=?", r.id)
	return q
}

func (r *run) drive() {
	defer r.wg.Done()
	defer r.stop()
	done := make(chan struct{}, side)
	active := 0
	idle := func() {
		select {
		case <-done:
			active--
		case <-r.wake:
		case <-r.ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
	for {
		r.store.mu.Lock()
		r.again = false
		r.store.mu.Unlock()
		q := r.row()
		if q == nil || q.S("status") != "running" || r.ctx.Err() != nil {
			if q == nil || q.S("status") == "stopped" || r.ctx.Err() != nil {
				r.interrupt(r.id)
			}
			for active > 0 {
				<-done
				active--
			}
			r.store.mu.Lock()
			if r.again && r.ctx.Err() == nil {
				r.store.mu.Unlock()
				continue
			}
			delete(r.runs, r.id)
			r.store.mu.Unlock()
			return
		}
		if r.ws == 0 { // before the first branch starts
			r.ws = q.I("workspace_id")
		}
		now := platform.Now()
		_, _ = r.DB.Run("UPDATE inquiries SET ran=ran+max(0,?-run_at),run_at=? WHERE id=? AND status='running'", now, now, r.id)
		if q.I("ran") >= q.I("max_minutes")*60 {
			r.pause("The limit of " + plural(q.I("max_minutes"), "minute", "minutes") + " is reached.")
			continue
		}
		if active < side {
			if b := r.claim(); b != nil {
				active++
				go func() {
					defer func() { done <- struct{}{} }()
					r.work(q, b)
				}()
				continue
			}
		}
		if active == 0 {
			r.settle(q)
			continue
		}
		idle()
	}
}

func (r *run) pause(why string) {
	if n, _ := r.DB.Changed("UPDATE inquiries SET status='paused',why=? WHERE id=? AND status='running'", why, r.id); n > 0 {
		r.write(r.id, "", 0, "Paused. %s", why)
		q := r.row()
		r.tell(q)
		r.Notify(q.I("user_id"), "“"+platform.Trunc(60, q.S("title"))+"” is paused: "+why, fmt.Sprintf("/app/inquiries/%d", r.id))
		r.event(r.ws, "paused", q)
	}
}

// claim takes the next branch whose turn has come: first those that only need to be summed up, then calculations, then questions from the top.
func (r *run) claim() Row {
	bs := r.branches(r.id)
	state := map[string]string{}
	for _, b := range bs {
		state[b.S("path")] = b.S("state")
	}
	ready := []Row{}
	for _, b := range bs {
		switch {
		case b.S("state") == "split":
			if !slices.ContainsFunc(children(bs, b.I("id")), func(c Row) bool { return !over(c.S("state")) }) {
				ready = append(ready, b)
			}
		case b.S("state") == "waiting" && b.S("kind") == "calc":
			if !slices.ContainsFunc(r.waitsFor(r.id, b.S("formula")), func(p string) bool { st, ok := state[p]; return ok && !over(st) }) {
				ready = append(ready, b)
			}
		case b.S("state") == "waiting":
			ready = append(ready, b)
		}
	}
	rank := func(b Row) int64 {
		switch {
		case b.S("state") == "split":
			return -100 - b.I("depth")
		case b.S("kind") == "calc":
			return -1
		}
		return b.I("depth")
	}
	slices.SortStableFunc(ready, func(a, b Row) int { return int(rank(a) - rank(b)) })
	for _, b := range ready {
		if n, _ := r.DB.Changed("UPDATE branches SET state='working',note='' WHERE id=? AND gen=? AND state=?", b.I("id"), b.I("gen"), b.S("state")); n > 0 {
			return b
		}
	}
	return nil
}

// settle decides what an inquiry is when nothing can go on by itself.
func (r *run) settle(q Row) {
	bs := r.branches(r.id)
	hands := []string{}
	for _, b := range bs {
		if b.S("state") == "hand" {
			hands = append(hands, b.S("path"))
		}
	}
	if len(hands) > 0 {
		r.pause("Only branches that people have taken over are left: " + strings.Join(hands, ", ") + ".")
		return
	}
	stuck := false
	for _, b := range bs {
		if b.S("state") == "waiting" && b.S("kind") == "calc" {
			stuck = true
			_, _ = r.DB.Run("UPDATE branches SET state='failed',note='This calculation waits for itself.',ended_at=? WHERE id=? AND state='waiting'", platform.Now(), b.I("id"))
		}
	}
	if stuck {
		return
	}
	if n, _ := r.DB.Changed("UPDATE inquiries SET status='done',why='',ended_at=? WHERE id=? AND status='running' AND NOT EXISTS(SELECT 1 FROM branches WHERE inquiry_id=? AND state IN ('waiting','working','split','hand'))", platform.Now(), r.id, r.id); n == 0 {
		return
	}
	_, _ = r.DB.Run("UPDATE asks SET reply='' WHERE inquiry_id=?", r.id) // the answers were read; only the numbers are kept
	r.write(r.id, "", 0, "Finished.")
	q = r.row()
	r.tell(q)
	r.Notify(q.I("user_id"), "“"+platform.Trunc(60, q.S("title"))+"” is finished", fmt.Sprintf("/app/inquiries/%d", r.id))
	r.event(r.ws, "finished", q)
	if q.I("edition") > 1 {
		if d := r.compare(q); d.Changed {
			r.event(r.ws, "changed", q)
			r.Notify(q.I("user_id"), "Something changed since the last edition of “"+platform.Trunc(50, q.S("title"))+"”", fmt.Sprintf("/app/inquiries/%d/changes", r.id))
		}
	}
}

// work does what a branch needs next.
func (r *run) work(q, b Row) {
	x, cancel := context.WithCancel(r.ctx)
	id := b.I("id")
	r.mu.Lock()
	r.cuts[id] = cancel
	r.mu.Unlock()
	defer func() {
		cancel()
		r.mu.Lock()
		delete(r.cuts, id)
		r.mu.Unlock()
	}()
	r.tell(q)
	err := func() (err error) {
		defer func() {
			if p := recover(); p != nil {
				slog.Error("a branch broke", "err", p, "stack", string(debug.Stack()))
				err = errors.New("something went wrong")
			}
		}()
		switch {
		case b.S("kind") == "calc" && b.I("stale") == 0:
			return r.reckon(b)
		case b.S("state") == "split":
			return r.sum(x, q, b)
		}
		return r.look(x, q, b)
	}()
	back := func(state, note string) {
		_, _ = r.DB.Run("UPDATE branches SET state=?,note=? WHERE id=? AND gen=? AND state='working'", state, note, id, b.I("gen"))
	}
	var limit limitErr
	switch {
	case err == nil:
	case errors.As(err, &limit):
		back(b.S("state"), "")
		r.pause(string(limit))
	case r.ctx.Err() != nil: // the server stops; pickUp continues
	case x.Err() != nil || errors.Is(err, errMoved):
		back(b.S("state"), "") // nothing happens here when somebody has changed the branch
	default:
		var ue platform.UserError
		text := "Something went wrong. The details are in the log of the server."
		if errors.As(err, &ue) {
			text = ue.Error()
		} else {
			slog.Error("branch failed", "inquiry", r.id, "branch", b.S("path"), "err", err)
		}
		_, _ = r.DB.Run("UPDATE branches SET state='failed',note=?,ended_at=? WHERE id=? AND gen=? AND state='working'", text, platform.Now(), id, b.I("gen"))
	}
	r.tell(q)
}

// ask sends one request and pays for it before it is sent. The key makes sure that the same step is never paid twice:
// an answer that is stored is used again, and a request whose fate is unknown is not repeated.
func (r *run) ask(x context.Context, q, b Row, job, step string, e engine, a form.Ask, textSha string) (string, int64, error) {
	memo := ""
	if job == "pick" {
		memo = platform.Hash(e.m.Name + "\x00" + a.System + "\x00" + a.User)
		if m, _ := r.DB.One("SELECT reply FROM memos WHERE root_id=? AND k=?", q.I("root_id"), memo); m != nil {
			_, _ = r.DB.Run("UPDATE inquiries SET saved=saved+1 WHERE id=?", r.id)
			return m.S("reply"), 0, nil
		}
	}
	for try := 1; ; try++ {
		key := fmt.Sprintf("i%d:%d:%d:%s:%d", r.id, b.I("id"), b.I("gen"), step, try)
		if old, _ := r.DB.One("SELECT id,state,reply FROM asks WHERE k=?", key); old != nil {
			switch {
			case old.S("state") == "done" && old.S("reply") != "":
				return old.S("reply"), old.I("id"), nil
			case old.S("state") == "failed" && try < 3:
				continue
			}
			return "", 0, errLost
		}
		select {
		case r.seats <- struct{}{}:
		case <-x.Done():
			return "", 0, x.Err()
		}
		reply, id, wait, err := r.once(x, q, b, job, key, e, a)
		<-r.seats
		if err == nil {
			if memo != "" {
				_, _ = r.DB.Run("INSERT OR IGNORE INTO memos(workspace_id,root_id,k,text_sha,reply,created_at) SELECT ?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM sources WHERE workspace_id=? AND text_sha=?)", r.ws, q.I("root_id"), memo, textSha, reply, platform.Now(), r.ws, textSha)
			}
			return reply, id, nil
		}
		if !wait || try >= 3 {
			return "", id, err
		}
		select { // written rule: at most two more tries, and only when the service said that nothing was done
		case <-time.After(time.Duration(try*try) * 2 * time.Second):
		case <-x.Done():
			return "", 0, x.Err()
		}
	}
}

// once pays for and sends one request. wait reports that the same request may work a little later and was not paid.
func (s *store) once(x context.Context, q, b Row, job, key string, e engine, a form.Ask) (reply string, id int64, wait bool, err error) {
	m := e.m
	m.MaxTokens = form.MaxOut
	size := a.Size()
	hold, holdTokens := e.cost(size, form.MaxOut), size+form.MaxOut
	ws := q.I("workspace_id")
	s.desk(ws)
	err = s.inTx(func(tx *sql.Tx) error {
		var spentTokens, spent, used, ceiling int64
		if b != nil {
			var status, state string
			if err := tx.QueryRow("SELECT q.status,b.state FROM inquiries q JOIN branches b ON b.inquiry_id=q.id WHERE q.id=? AND b.id=? AND b.gen=?", q.I("id"), b.I("id"), b.I("gen")).Scan(&status, &state); err != nil {
				return errMoved
			}
			if status != "running" || state != "working" {
				return errMoved
			}
			if err := tx.QueryRow("SELECT COALESCE(SUM("+burnt+"),0),COALESCE(SUM("+paid+"),0) FROM asks WHERE inquiry_id=?", q.I("id")).Scan(&spentTokens, &spent); err != nil {
				return err
			}
			if spentTokens+holdTokens > q.I("max_tokens") {
				return limitErr("The limit of " + platform.Big(q.I("max_tokens")) + " tokens is reached.")
			}
			if spent+hold > q.I("max_cost") && hold > 0 {
				return limitErr("The limit of " + usd(q.I("max_cost")) + " is reached.")
			}
		} else if err := tx.QueryRow("SELECT COALESCE(SUM("+paid+"),0) FROM asks WHERE trial_id=?", q.I("trial")).Scan(&spent); err != nil {
			return err
		} else if spent+hold > q.I("cap") && hold > 0 {
			return limitErr("The limit of " + usd(q.I("cap")) + " is reached.")
		}
		if err := tx.QueryRow("SELECT (SELECT COALESCE(SUM("+paid+"),0) FROM asks WHERE workspace_id=? AND month=?),ceiling FROM desks WHERE workspace_id=?", ws, month(), ws).Scan(&used, &ceiling); err != nil {
			return err
		}
		if used+hold > ceiling && hold > 0 {
			return limitErr("The limit of the workspace for this month, " + usd(ceiling) + ", is reached.")
		}
		var inquiry, branch int64
		if b != nil {
			inquiry, branch = q.I("id"), b.I("id")
		}
		res, err := tx.Exec("INSERT INTO asks(workspace_id,k,inquiry_id,branch_id,trial_id,job,model,month,state,hold_tokens,hold,created_at) VALUES(?,?,?,?,?,?,?,?,'out',?,?,?)", ws, key, inquiry, branch, q.I("trial"), job, m.Name, month(), holdTokens, hold, platform.Now())
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	if err != nil {
		return "", 0, false, err
	}
	at := time.Now()
	out, err := m.Ask(x, []agent.Message{{Role: "system", Content: a.System}, {Role: "user", Content: a.User}})
	ms := time.Since(at).Milliseconds()
	if b == nil {
		out.Text, reply = "", out.Text // measurements never need the raw answer again
	} else {
		reply = out.Text
	}
	end := func(state, why string, tokens, cost int64, keep string) {
		// a source may have been deleted while the request was out: then its answer is not kept
		_, _ = s.DB.Run("UPDATE asks SET state=?,why=?,tokens=?,cost=?,ms=?,reply=CASE WHEN wipe=1 THEN '' ELSE ? END WHERE id=?", state, why, tokens, cost, ms, keep, id)
	}
	if err == nil {
		tokens, cost := holdTokens, hold
		if out.Known {
			tokens, cost = out.In+out.Out, e.cost(out.In, out.Out)
		}
		end("done", "", tokens, cost, out.Text)
		if s.DB.Int("SELECT wipe FROM asks WHERE id=?", id) == 1 {
			return "", id, false, errMoved
		}
		return reply, id, false, nil
	}
	var f *agent.Failure
	var dial *net.OpError
	switch {
	case x.Err() != nil:
		end("unknown", "stopped while the request was out", 0, 0, "")
		return "", id, false, x.Err()
	case errors.As(err, &f) && f.Status == 200:
		end("unknown", "an unreadable answer", 0, 0, "") // it was probably paid
	case errors.As(err, &f) && f.Status > 0:
		end("failed", f.Error(), 0, 0, "")
		return "", id, f.Passing(), err
	case errors.As(err, &f) && f.Private(), errors.As(err, &dial) && dial.Op == "dial": // nothing was sent
		end("failed", err.Error(), 0, 0, "")
		return "", id, false, err
	default:
		end("unknown", err.Error(), 0, 0, "")
	}
	return "", id, false, errLost
}

// job lets a model do one of the five jobs. Its answer must have the form; if not, it is told why and may try once more.
// The error says why rules have to do the job instead, except for limits and changes by people, which end the work.
func (r *run) job(x context.Context, q, b Row, job, step string, a form.Ask, textSha string, take func(string) error) (string, error) {
	if q.I("models") == 0 {
		return "", errPlain
	}
	e, ok := r.engines(r.ws)[job]
	if !ok {
		return "", errPlain
	}
	r.mu.Lock()
	dead := r.dead[e.id]
	r.mu.Unlock()
	if dead != "" {
		return "", errors.New(dead)
	}
	var bad error
	for try := 1; try <= 2; try++ {
		reply, id, err := r.ask(x, q, b, job, fmt.Sprintf("%s:%d", step, try), e, a, textSha)
		var limit limitErr
		if errors.As(err, &limit) || errors.Is(err, errMoved) || x.Err() != nil {
			return "", errors.Join(err, x.Err())
		}
		if err != nil {
			var f *agent.Failure
			if errors.As(err, &f) && !f.Passing() {
				r.mu.Lock()
				if r.dead[e.id] == "" {
					r.dead[e.id] = f.Error()
					r.write(r.id, "", 0, "The model %s is not asked any more in this run: %s.", e.m.Name, f.Error())
				}
				r.mu.Unlock()
			}
			return "", err
		}
		bad = take(reply)
		mark := "ok"
		if bad != nil {
			mark = clipText(bad.Error(), 200)
		}
		if id > 0 {
			_, _ = r.DB.Run("UPDATE asks SET form=? WHERE id=?", mark, id)
		}
		if bad == nil {
			return e.m.Name, nil
		}
		a = a.Again(bad)
	}
	return "", errors.New("the answers of the model did not have the form: " + bad.Error())
}

func clipText(s string, n int) string { return platform.Trunc(n, s) }

// ends reports whether an error of a job must end the work on the branch.
func ends(x context.Context, err error) bool {
	var limit limitErr
	return errors.As(err, &limit) || errors.Is(err, errMoved) || x.Err() != nil
}

const byRules = "rules"

// rather explains in the diary why rules did a job, except when no model was wanted.
func (r *run) rather(b Row, what string, err error) {
	if !errors.Is(err, errPlain) {
		r.write(r.id, b.S("path"), 0, "%s by rules, because %s.", what, strings.TrimSuffix(err.Error(), "."))
	}
}

// look works on a question: it is divided, or it is answered from sources.
func (r *run) look(x context.Context, q, b Row) error {
	if err := r.begin(x, q); err != nil {
		return err
	}
	ask := b.S("ask")
	if b.I("fixed") == 0 && b.I("depth") < q.I("max_depth") {
		bs := r.branches(r.id)
		above, known := []string{}, []string{}
		for p := b.I("parent_id"); p > 0; {
			for _, o := range bs {
				if o.I("id") == p {
					above = append([]string{o.S("ask")}, above...)
					p = o.I("parent_id")
					break
				}
			}
		}
		for _, o := range bs {
			if o.I("id") != b.I("id") && o.S("kind") == "ask" {
				known = append(known, o.S("ask"))
			}
		}
		parts := []string{}
		by, err := r.job(x, q, b, "divide", "divide", form.Divide(ask, above, known, int(q.I("max_width"))), "", func(s string) (err error) {
			parts, err = form.ReadDivide(s, ask, int(q.I("max_width")))
			return err
		})
		if err != nil {
			if ends(x, err) {
				return err
			}
			r.rather(b, "Divided", err)
			parts, by = form.RuleDivide(ask, int(q.I("max_width"))), byRules
		}
		if len(parts) > 1 {
			cs := []child{}
			for _, p := range parts {
				cs = append(cs, child{ask: p, by: by})
			}
			added, refused := 0, []string{}
			if err := r.inTx(func(tx *sql.Tx) error {
				var one int
				if tx.QueryRow("SELECT 1 FROM branches WHERE id=? AND gen=? AND state='working'", b.I("id"), b.I("gen")).Scan(&one) != nil {
					return errMoved
				}
				var err error
				if added, refused, err = growIn(tx, r.id, b.I("id"), cs); err != nil || added == 0 {
					return err
				}
				_, err = tx.Exec("UPDATE branches SET state='split',open=? WHERE id=?", js(refused), b.I("id"))
				return err
			}); err != nil {
				return err
			}
			for _, no := range refused {
				r.write(r.id, b.S("path"), 0, "Not asked: %s.", no)
			}
			if added > 0 {
				r.write(r.id, b.S("path"), 0, "Divided into %s (%s).", plural(int64(added), "question", "questions"), by)
				return nil
			}
		}
	}
	return r.answer(x, q, b)
}

// material is a source with what is needed to read it.
type material struct {
	Row
	blocks []read.Block
}

// materials returns the sources an inquiry may read: the newest copies on its shelves, and its own.
func (s *store) materials(q Row) []material {
	rs, _ := s.DB.All("SELECT * FROM sources WHERE workspace_id=? AND old=0 AND (inquiry_id=? OR shelf_id IN (SELECT value FROM json_each(?))) ORDER BY id", q.I("workspace_id"), q.I("id"), q.S("shelves"))
	out := []material{}
	for _, r := range rs {
		out = append(out, material{r, from[[]read.Block](r.S("blocks"))})
	}
	return out
}

func (r *run) passages(ms []material) []find.Passage {
	out := []find.Passage{}
	for i, m := range ms {
		r.mu.Lock()
		ps, ok := r.cache[m.I("id")]
		r.mu.Unlock()
		if !ok {
			ps = find.Passages(0, m.S("text"), m.blocks)
			r.mu.Lock()
			r.cache[m.I("id")] = ps
			r.mu.Unlock()
		}
		for _, p := range ps {
			p.Source = i
			out = append(out, p)
		}
	}
	return out
}

// answer reads the passages that fit best, one at a time, and keeps what has a genuine quotation.
func (r *run) answer(x context.Context, q, b Row) error {
	ask := b.S("ask")
	words := []string{}
	if _, err := r.job(x, q, b, "words", "words", form.Words(ask), "", func(s string) (err error) {
		words, err = form.ReadWords(s)
		return err
	}); err != nil {
		if ends(x, err) {
			return err
		}
		r.rather(b, "Search words chosen", err)
	}
	query := append(find.Terms(ask), find.Terms(strings.Join(words, " "))...)
	if q.I("web") == 1 {
		if err := r.gather(x, q, b, query); err != nil {
			return err
		}
	}
	ms := r.materials(q)
	ps := find.Rank(r.passages(ms), query)
	ps = ps[:min(len(ps), int(q.I("max_reads")))]
	_, _ = r.DB.Run("UPDATE branches SET words=? WHERE id=?", strings.Join(slices.Compact(slices.Sorted(slices.Values(query))), " "), b.I("id"))
	type weak struct {
		m    material
		a, z int
		got  form.Picked
	}
	later := []weak{} // what rules chose is compared at the end: much weaker fits are left out
	for i, p := range ps {
		if err := x.Err(); err != nil {
			return err
		}
		m := ms[p.Source]
		text := m.S("text")
		var got form.Picked
		var partly error
		piece := text[p.From:p.To]
		by, err := r.job(x, q, b, "pick", fmt.Sprintf("pick:%d:%d", m.I("id"), p.From), form.Pick(ask, piece, p.Under), m.S("text_sha"), func(s string) error {
			var err error
			got, err = form.ReadPick(s, ask, piece, p.Under)
			if err != nil && got.To > 0 {
				partly = err
			}
			return err
		})
		if err != nil {
			if ends(x, err) {
				return err
			}
			if partly != nil && got.To > 0 { // the quotation is genuine, only the statement was not: the quotation speaks for itself
				if e, ok := r.engines(r.ws)["pick"]; ok {
					by = e.m.Name
				}
			} else {
				if i == 0 || !errors.Is(err, errPlain) {
					r.rather(b, "Read", err)
				}
				got, by = form.RulePick(ask, text, m.blocks, p), byRules
			}
		}
		if got.Nothing || got.To <= got.From {
			continue
		}
		if by == byRules {
			later = append(later, weak{m, p.From + got.From, p.From + got.To, got})
			continue
		}
		if _, err := r.keepQuote(b, "working", m, p.From+got.From, p.From+got.To, got.Says, got.Doubt, by, 0); err != nil {
			return err
		}
		r.tell(q)
	}
	best := 0
	for _, w := range later {
		best = max(best, w.got.Fit)
	}
	for _, w := range later {
		if w.got.Fit*100 >= best*85 {
			if _, err := r.keepQuote(b, "working", w.m, w.a, w.z, w.got.Says, "", byRules, 0); err != nil {
				return err
			}
		}
	}
	missing := ""
	total := r.DB.Int("SELECT COUNT(*) FROM findings WHERE branch_id=? AND state='open'", b.I("id"))
	switch {
	case len(ms) == 0:
		missing = "There was no source to read."
	case total == 0 && len(ps) == 0:
		missing = fmt.Sprintf("None of the words of the question stands in %s.", plural(int64(len(ms)), "source", "sources"))
	case total == 0:
		missing = fmt.Sprintf("Read %s in %s. None of them answers this.", plural(int64(len(ps)), "passage", "passages"), plural(int64(len(ms)), "source", "sources"))
	case r.DB.Int("SELECT COUNT(DISTINCT source_id) FROM findings WHERE branch_id=? AND state='open' AND kind='quote'", b.I("id")) == 1:
		missing = "Only one source says something about this."
	}
	_, _ = r.DB.Run("UPDATE branches SET missing=? WHERE id=? AND gen=?", missing, b.I("id"), b.I("gen"))
	if total == 0 {
		n, _ := r.DB.Changed("UPDATE branches SET state='empty',ended_at=? WHERE id=? AND gen=? AND state='working'", platform.Now(), b.I("id"), b.I("gen"))
		if n > 0 {
			_, _ = r.DB.Run("UPDATE asks SET reply='' WHERE branch_id=? AND state='done'", b.I("id"))
			r.write(r.id, b.S("path"), 0, "Nothing found.")
		}
		return nil
	}
	if err := r.weigh(x, q, b); err != nil {
		return err
	}
	return r.sum(x, q, b)
}

// keepQuote writes a finding whose words are cut from the source itself.
func (s *store) keepQuote(b Row, states string, m material, a, z int, says, doubt, by string, user int64) (int64, error) {
	text := m.S("text")
	f := newFinding{kind: "quote", says: says, quote: text[a:z], source: m.I("id"), a: a, z: z, place: read.Place(text, m.blocks, a, z), under: read.Under(text, m.blocks, a), doubt: doubt, by: by, user: user}
	f.figure = num.Best(num.Figures(f.quote))
	add := func(d string) {
		if f.doubt == "" {
			f.doubt = d
		} else if !strings.Contains(f.doubt, d) {
			f.doubt += " " + d
		}
	}
	if w := hedge(f.quote); w != "" {
		add("The source is not sure itself: “" + w + "”.")
	}
	if f.figure != nil && f.figure.Unsure != "" {
		add("The figure is not clear: " + f.figure.Unsure + ".")
	}
	id, err := s.record(b.I("inquiry_id"), b.I("id"), b.I("gen"), states, f)
	if err == nil && id > 0 {
		s.write(b.I("inquiry_id"), b.S("path"), m.I("id"), "Found at %s (%s).", f.place, by)
	}
	return id, err
}

var hedges = []string{"probably", "possibly", "allegedly", "reportedly", "rumour", "rumor", "estimated", "estimate", "expected to", "planned", "may be", "might", "unconfirmed", "preliminary", "vermutlich", "voraussichtlich", "geschätzt", "angeblich", "environ", "probablement"}

func hedge(s string) string {
	low := " " + strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return strings.ContainsRune(" \t\n.,;:!?()“”\"", r) }), " ") + " "
	for _, h := range hedges {
		if strings.Contains(low, " "+h+" ") {
			return h
		}
	}
	return ""
}

// weigh looks for findings that cannot both be true: figures by rules, statements by a model.
func (r *run) weigh(x context.Context, q, b Row) error {
	mine, _ := r.DB.All("SELECT * FROM findings WHERE branch_id=? AND state='open' AND kind<>'note' ORDER BY n", b.I("id"))
	all, _ := r.DB.All("SELECT f.* FROM findings f JOIN branches b ON b.id=f.branch_id WHERE f.inquiry_id=? AND f.state='open' AND f.kind<>'note' AND b.state<>'cut' ORDER BY f.n", r.id)
	asked := 0
	for _, f := range mine {
		for _, o := range all {
			if o.I("id") == f.I("id") || o.I("branch_id") == b.I("id") && o.I("n") > f.I("n") {
				continue
			}
			if why := contradiction(o, f); why != "" {
				r.clash(q, o, f, "figure", why, byRules)
				continue
			}
			if o.I("branch_id") != b.I("id") || o.I("source_id") == f.I("source_id") || asked >= 3 || o.S("quote") == f.S("quote") {
				continue
			}
			kind, why := "", ""
			asked++
			by, err := r.job(x, q, b, "weigh", fmt.Sprintf("weigh:%d:%d", o.I("n"), f.I("n")), form.Weigh(b.S("ask"), o.S("says"), f.S("says")), "", func(s string) (err error) {
				kind, why, err = form.ReadWeigh(s)
				return err
			})
			if err != nil {
				if ends(x, err) {
					return err
				}
				if errors.Is(err, errPlain) {
					asked = 3
				}
				continue
			}
			if kind == "differ" {
				if why == "" {
					why = "The model says that both cannot be true."
				}
				r.clash(q, o, f, "statement", why, by)
			}
		}
	}
	return nil
}

// contradiction compares the figures of two findings. Different years, different things and rounding are no contradiction.
func contradiction(a, b Row) string {
	if a.S("figure") == "" || b.S("figure") == "" {
		return ""
	}
	x, y := from[num.Figure](a.S("figure")), from[num.Figure](b.S("figure"))
	if !num.Differ(x, y) {
		return ""
	}
	years := func(f Row) []string {
		out := []string{}
		for _, g := range num.Figures(f.S("quote") + " " + f.S("under")) {
			if g.Year {
				out = append(out, g.Raw)
			}
		}
		return out
	}
	if p, q := years(a), years(b); len(p) > 0 && len(q) > 0 && !slices.ContainsFunc(p, func(v string) bool { return slices.Contains(q, v) }) {
		return ""
	}
	words := func(f Row) []string {
		ts := slices.Compact(slices.Sorted(slices.Values(find.Terms(f.S("says")))))
		return slices.DeleteFunc(ts, func(w string) bool { return w[0] >= '0' && w[0] <= '9' || find.Weight(w) == 1 })
	}
	p, q := words(a), words(b)
	both := 0
	for _, w := range p {
		if slices.Contains(q, w) {
			both++
		}
	}
	least, need := min(len(p), len(q)), 5 // in tenths: half of the words that say something
	if a.I("branch_id") > 0 && a.I("branch_id") == b.I("branch_id") {
		need = 4 // both answer the same question
	}
	if both == 0 || both*10 < least*need {
		return ""
	}
	return x.Raw + " and " + y.Raw + " cannot both be right."
}

func (s *store) clash(q, a, b Row, kind, why, by string) {
	n, _ := s.DB.Changed("INSERT OR IGNORE INTO clashes(workspace_id,inquiry_id,a_id,b_id,kind,why,by,created_at) SELECT ?,?,?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM findings WHERE id=? AND state='open') AND EXISTS(SELECT 1 FROM findings WHERE id=? AND state='open')", q.I("workspace_id"), q.I("id"), a.I("id"), b.I("id"), kind, why, by, platform.Now(), a.I("id"), b.I("id"))
	if n > 0 {
		s.write(q.I("id"), "", 0, "F%d and F%d contradict each other.", a.I("n"), b.I("n"))
		s.event(q.I("workspace_id"), "contradiction", q)
	}
}

// facts chooses the findings for an answer: those of the branch, then the ones on which the answers below rest, evenly from every branch.
func (s *store) facts(b Row, most int) []form.Fact {
	bs := s.branches(b.I("inquiry_id"))
	fs, _ := s.DB.All("SELECT f.* FROM findings f WHERE f.inquiry_id=? AND f.state='open' ORDER BY f.kind='calc' DESC, f.n", b.I("inquiry_id"))
	groups := [][]Row{{}}
	pick := func(ids []int64) []Row {
		out := []Row{}
		for _, f := range fs {
			if slices.Contains(ids, f.I("branch_id")) {
				out = append(out, f)
			}
		}
		return out
	}
	groups[0] = pick([]int64{b.I("id")})
	for _, c := range children(bs, b.I("id")) {
		if c.S("state") == "cut" {
			continue
		}
		used, ids := []int64{}, []int64{}
		as, _ := s.DB.All("SELECT refs FROM answers WHERE branch_id=? ORDER BY seq", c.I("id"))
		for _, a := range as {
			used = append(used, from[[]int64](a.S("refs"))...)
		}
		for _, d := range below(bs, c.I("id")) {
			if d.S("state") != "cut" {
				ids = append(ids, d.I("id"))
			}
		}
		g := pick(ids)
		slices.SortStableFunc(g, func(x, y Row) int {
			ix, iy := slices.Index(used, x.I("n")), slices.Index(used, y.I("n"))
			if ix < 0 {
				ix = 1 << 20
			}
			if iy < 0 {
				iy = 1 << 20
			}
			return ix - iy
		})
		groups = append(groups, g)
	}
	take, n := make([]int, len(groups)), 0 // every branch has its turn, and the order stays that of the tree
	for more := true; more && n < most; {
		more = false
		for i, g := range groups {
			if take[i] < len(g) && n < most {
				take[i], n, more = take[i]+1, n+1, true
			}
		}
	}
	out := []form.Fact{}
	for i, g := range groups {
		for _, f := range g[:take[i]] {
			out = append(out, form.Fact{N: int(f.I("n")), Says: f.S("says"), Have: f.S("quote") + " " + f.S("under")})
		}
	}
	return out
}

// sum writes the answer of a branch from the findings below it. Every line names its findings.
func (r *run) sum(x context.Context, q, b Row) error {
	kids := r.DB.Int("SELECT COUNT(*) FROM branches WHERE parent_id=?", b.I("id"))
	fs := r.facts(b, 12)
	if len(fs) == 0 {
		return r.finish(b, "empty", "Nothing below brought a finding.", nil, byRules)
	}
	var lines []form.Line
	by := byRules
	if len(fs) > 1 {
		who, err := r.job(x, q, b, "sum", "sum:"+platform.Hash(js(fs))[:12], form.Sum(b.S("ask"), fs), "", func(s string) (err error) {
			lines, err = form.ReadSum(s, fs)
			return err
		})
		if err != nil {
			if ends(x, err) {
				return err
			}
			r.rather(b, "Summed up", err)
			lines = nil
		} else {
			by = who
		}
	}
	if lines == nil {
		if kids == 0 {
			fs = fs[:min(len(fs), 3)]
		}
		lines = form.RuleSum(fs)
	}
	return r.finish(b, "done", "", lines, by)
}

func (r *run) finish(b Row, state, missing string, lines []form.Line, by string) error {
	err := r.inTx(func(tx *sql.Tx) error {
		res, err := tx.Exec("UPDATE branches SET state=?,stale=0,missing=CASE WHEN ?='' AND NOT EXISTS(SELECT 1 FROM branches c WHERE c.parent_id=branches.id) THEN missing ELSE ? END,ended_at=? WHERE id=? AND gen=? AND state='working'", state, missing, missing, platform.Now(), b.I("id"), b.I("gen"))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errMoved
		}
		if _, err := tx.Exec("DELETE FROM answers WHERE branch_id=?", b.I("id")); err != nil {
			return err
		}
		for i, l := range lines {
			// a finding may have been dropped or deleted while the answer was written
			var gone int
			if err := tx.QueryRow("SELECT COUNT(*) FROM findings WHERE inquiry_id=? AND state<>'open' AND n IN (SELECT value FROM json_each(?))", b.I("inquiry_id"), js(l.Refs)).Scan(&gone); err != nil {
				return err
			}
			if gone > 0 {
				continue
			}
			if _, err := tx.Exec("INSERT INTO answers(branch_id,seq,text,refs,by) VALUES(?,?,?,?,?)", b.I("id"), i, l.Text, js(l.Refs), by); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		_, _ = r.DB.Run("UPDATE asks SET reply='' WHERE branch_id=? AND state='done'", b.I("id")) // read and no longer needed
	}
	if err == nil && state == "done" {
		r.write(r.id, b.S("path"), 0, "Answered (%s).", by)
	}
	return err
}

// reckon does a calculation. Its result is a finding that names the findings it was made from.
func (r *run) reckon(b Row) error {
	refs := []int64{}
	v, unit, steps, err := num.Calc(b.S("formula"), r.lookup(r.id, &refs))
	if err != nil {
		return userErr("Not calculated: %s.", strings.TrimSuffix(err.Error(), "."))
	}
	fig := num.Figure{Raw: strings.TrimSpace(num.Show(v) + " " + unit), Value: v.RatString(), Unit: unit, Half: "0"}
	says := strings.TrimRight(b.S("ask"), " ?.:") + ": " + fig.Raw
	if _, err := r.DB.Run("DELETE FROM findings WHERE branch_id=? AND kind='calc'", b.I("id")); err != nil {
		return err
	}
	if _, err := r.record(r.id, b.I("id"), b.I("gen"), "working", newFinding{kind: "calc", says: says, figure: &fig, steps: steps, refs: refs, by: byRules}); err != nil {
		return err
	}
	n := r.DB.Int("SELECT n FROM findings WHERE branch_id=? AND kind='calc'", b.I("id"))
	return r.finish(b, "done", "", []form.Line{{Text: says, Refs: []int{int(n)}}}, byRules)
}
