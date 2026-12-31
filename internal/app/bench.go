package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/ailice-alternative-source-code/internal/agent"
	"github.com/imranbru99/ailice-alternative-source-code/internal/find"
	"github.com/imranbru99/ailice-alternative-source-code/internal/form"
	"github.com/imranbru99/ailice-alternative-source-code/internal/num"
	"github.com/imranbru99/ailice-alternative-source-code/internal/platform"
	"github.com/imranbru99/ailice-alternative-source-code/internal/read"
)

// arm is one way of doing a job in a measurement: a model, or the rules (id -1).
type arm struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type task struct{ Job, Question, Passage, Expect string }

// expects reads what a right answer contains: ";" means and, "|" means or, "!" means not, NOTHING means that there is no answer.
func expects(s, answer string) bool {
	fold := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	if fold(s) == "nothing" {
		return answer == ""
	}
	have := fold(answer)
	for part := range strings.SplitSeq(s, ";") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		not, hit := strings.HasPrefix(part, "!"), false
		for alt := range strings.SplitSeq(strings.TrimPrefix(part, "!"), "|") {
			if a := fold(alt); a != "" && strings.Contains(have, a) {
				hit = true
			}
		}
		if hit == not {
			return false
		}
	}
	return true
}

func statements(s string) []string {
	out := []string{}
	for l := range strings.SplitSeq(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func checkTask(t task) error {
	if len([]rune(t.Question)) > 400 || len([]rune(t.Passage)) > 4000 || len([]rune(t.Expect)) > 400 {
		return userErr("A question has at most 400 letters, a passage 4,000, and the right answer 400.")
	}
	if strings.Trim(t.Expect, " ;|!") == "" {
		return userErr("Write what a right answer contains.")
	}
	n := len(statements(t.Passage))
	switch t.Job {
	case "pick":
		if n == 0 {
			return userErr("The job Read needs a passage.")
		}
	case "weigh":
		if n != 2 {
			return userErr("The job Compare needs exactly two statements, each on its own line.")
		}
		if !slices.Contains([]string{"agree", "differ", "unrelated"}, strings.ToLower(strings.TrimSpace(t.Expect))) {
			return userErr("The right answer of the job Compare is agree, differ or unrelated.")
		}
	case "sum":
		if n < 2 || n > 12 {
			return userErr("The job Sum up needs 2 to 12 findings, each on its own line.")
		}
	}
	return nil
}

func facts(ls []string) []form.Fact {
	out := []form.Fact{}
	for i, l := range ls {
		out = append(out, form.Fact{N: i + 1, Says: l, Have: l})
	}
	return out
}

func joined(ls []form.Line) string {
	out := []string{}
	for _, l := range ls {
		out = append(out, l.Text)
	}
	return strings.Join(out, "\n")
}

// request returns the request of a task and the function that reads its answer into text that can be compared.
func (t task) request() (form.Ask, func(string) (string, error)) {
	ls := statements(t.Passage)
	switch t.Job {
	case "divide":
		return form.Divide(t.Question, nil, nil, 5), func(s string) (string, error) {
			qs, err := form.ReadDivide(s, t.Question, 5)
			return strings.Join(qs, "\n"), err
		}
	case "words":
		return form.Words(t.Question), func(s string) (string, error) {
			ws, err := form.ReadWords(s)
			return strings.Join(ws, ", "), err
		}
	case "weigh":
		return form.Weigh(t.Question, ls[0], ls[1]), func(s string) (string, error) {
			k, _, err := form.ReadWeigh(s)
			return k, err
		}
	case "sum":
		fs := facts(ls)
		return form.Sum(t.Question, fs), func(s string) (string, error) {
			out, err := form.ReadSum(s, fs)
			return joined(out), err
		}
	}
	return form.Pick(t.Question, t.Passage, ""), func(s string) (string, error) {
		p, err := form.ReadPick(s, t.Question, t.Passage, "")
		if err != nil || p.Nothing {
			return "", err
		}
		return t.Passage[p.From:p.To] + "\n" + p.Says, nil
	}
}

// rules does a task without a model, exactly as the program does it when no model is connected.
func (t task) rules() string {
	ls := statements(t.Passage)
	switch t.Job {
	case "divide":
		return strings.Join(form.RuleDivide(t.Question, 5), "\n")
	case "words":
		return strings.Join(find.Terms(t.Question), ", ")
	case "weigh":
		row := func(s string) Row {
			r := Row{"branch_id": int64(1), "says": s, "quote": s, "under": "", "figure": ""}
			if f := num.Best(num.Figures(s)); f != nil {
				r["figure"] = js(f)
			}
			return r
		}
		if contradiction(row(ls[0]), row(ls[1])) != "" {
			return "differ"
		}
		return "agree"
	case "sum":
		return joined(form.RuleSum(facts(ls)))
	}
	d, err := read.Any("", "text/plain; charset=utf-8", []byte(t.Passage))
	if err != nil {
		return ""
	}
	for _, p := range find.Rank(find.Passages(0, d.Text, d.Blocks), find.Terms(t.Question)) {
		if g := form.RulePick(t.Question, d.Text, d.Blocks, p); !g.Nothing {
			return d.Text[p.From+g.From:p.From+g.To] + "\n" + g.Says
		}
	}
	return ""
}

func (s *store) startTrial(ws, user int64, arms []arm, cs []Row, limit int64) (int64, error) {
	if len(arms) == 0 || len(arms) > 6 {
		return 0, userErr("Choose 1 to 6 ways of doing the jobs.")
	}
	ts, ids := []task{}, []int64{}
	for _, c := range cs {
		t := task{c.S("job"), c.S("question"), strings.ReplaceAll(c.S("passage"), "\r", ""), c.S("expect")}
		if checkTask(t) == nil {
			ts, ids = append(ts, t), append(ids, c.I("id"))
		}
	}
	if len(ts) == 0 {
		return 0, userErr("There are no test tasks for this choice yet.")
	}
	if len(ts) > 300 {
		return 0, userErr("At most 300 tasks fit into one measurement.")
	}
	s.begins.Lock()
	defer s.begins.Unlock()
	if s.DB.Int("SELECT COUNT(*) FROM trials WHERE workspace_id=? AND status='running'", ws) > 0 {
		return 0, userErr("A measurement is running already.")
	}
	models := 0
	for _, a := range arms {
		if a.ID >= 0 {
			models++
		}
	}
	if models > 0 {
		if err := s.Spend(ws, "tries", int64(models*len(ts))); err != nil {
			return 0, err
		}
	}
	var id int64
	if err := s.inTx(func(tx *sql.Tx) error {
		res, err := tx.Exec("INSERT INTO trials(workspace_id,arms,cap,user_id,created_at) VALUES(?,?,?,?,?)", ws, js(arms), limit, user, platform.Now())
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		for k, t := range ts {
			if _, err := tx.Exec("INSERT INTO tasks(trial_id,k,case_id,job,question,passage,expect) VALUES(?,?,?,?,?,?,?)", id, k, ids[k], t.Job, t.Question, t.Passage, t.Expect); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return 0, err
	}
	x, cancel := context.WithCancel(s.base)
	s.mu.Lock()
	s.trials[id] = cancel
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		status, why := s.measure(x, ws, id, arms, ts, limit)
		if s.base.Err() == nil {
			_, _ = s.DB.Run("UPDATE trials SET status=?,why=?,ended_at=? WHERE id=? AND status='running'", status, why, platform.Now(), id)
			if models > 0 {
				s.Notify(user, "The measurement has ended", fmt.Sprintf("/app/bench/%d", id))
			}
		}
		s.mu.Lock()
		delete(s.trials, id)
		s.mu.Unlock()
		s.Hub.Publish(fmt.Sprintf("ws:%d", ws), "trial", Row{"id": id})
	}()
	return id, nil
}

func (s *store) measure(x context.Context, ws, id int64, arms []arm, ts []task, limit int64) (status, why string) {
	w, _ := s.DB.One("SELECT * FROM workspaces WHERE id=?", ws)
	d := s.desk(ws)
	q := Row{"workspace_id": ws, "trial": id, "cap": limit}
	broken := map[int]string{}
	for k, t := range ts {
		for i, a := range arms {
			if x.Err() != nil {
				return "stopped", "Somebody stopped it."
			}
			put := func(form, good bool, tries, tokens, cost, ms int64, answer, why string) {
				// the task may have been deleted in the meantime; then its words are not written down again
				_, _ = s.DB.Run("INSERT OR IGNORE INTO tries(trial_id,arm,k,form,good,tries,tokens,cost,ms,answer,why) SELECT ?,?,?,?,?,?,?,?,?,CASE WHEN question='' THEN '' ELSE ? END,CASE WHEN question='' THEN '' ELSE ? END FROM tasks WHERE trial_id=? AND k=?", id, i, k, flag(form), flag(good), tries, tokens, cost, ms, platform.Trunc(600, answer), platform.Trunc(200, why), id, k)
			}
			if a.ID < 0 {
				out := t.rules()
				put(true, expects(t.Expect, out), 0, 0, 0, 0, out, "")
				continue
			}
			e, ok := s.engine(w, d, a.ID)
			if !ok && broken[i] == "" {
				broken[i] = "this model is not connected any more"
			}
			if broken[i] != "" {
				put(false, false, 0, 0, 0, 0, "", broken[i])
				continue
			}
			ask, take := t.request()
			var tokens, cost, ms, tries int64
			answer, bad, busy := "", "", 0
			for try := 1; try <= 2; try++ {
				reply, aid, wait, err := s.once(x, q, nil, t.Job, fmt.Sprintf("t%d:%d:%d:%d:%d", id, i, k, try, busy), e, ask)
				if limit, ok := errors.AsType[limitErr](err); ok {
					return "stopped", string(limit)
				}
				if x.Err() != nil {
					return "stopped", "Somebody stopped it."
				}
				if r, _ := s.DB.One("SELECT "+burnt+" AS tokens,"+paid+" AS cost,ms FROM asks WHERE id=?", aid); r != nil {
					tokens, cost, ms = tokens+r.I("tokens"), cost+r.I("cost"), ms+r.I("ms")
				}
				tries++
				if wait && busy < 2 { // the service was busy and nothing was done
					busy++
					try--
					select {
					case <-time.After(time.Duration(busy*2) * time.Second):
					case <-x.Done():
					}
					continue
				}
				if err != nil {
					bad = err.Error()
					if f, ok := errors.AsType[*agent.Failure](err); ok && !f.Passing() {
						broken[i] = bad
					}
					break
				}
				var wrong error
				if answer, wrong = take(reply); wrong == nil {
					bad = ""
					_, _ = s.DB.Run("UPDATE asks SET form='ok' WHERE id=?", aid)
					break
				}
				answer, bad = "", wrong.Error()
				_, _ = s.DB.Run("UPDATE asks SET form='refused' WHERE id=?", aid)
				ask = ask.Again(wrong)
			}
			put(bad == "", bad == "" && expects(t.Expect, answer), tries, tokens, cost, ms, answer, bad)
		}
		s.Hub.Publish(fmt.Sprintf("ws:%d", ws), "trial", Row{"id": id})
	}
	return "done", ""
}

type result struct {
	Job, JobName, Arm string
	ID                int64
	N, Form, Good     int64
	Tokens, Ms        int64
	Cost              string
	Best              bool
}

func (s *store) results(t Row) []result {
	arms := from[[]arm](t.S("arms"))
	rs, _ := s.DB.All("SELECT t.job,r.arm,COUNT(*) AS n,SUM(r.form) AS form,SUM(r.good) AS good,SUM(r.tokens) AS tokens,SUM(r.ms) AS ms,SUM(r.cost) AS cost FROM tries r JOIN tasks t ON t.trial_id=r.trial_id AND t.k=r.k WHERE r.trial_id=? GROUP BY t.job,r.arm ORDER BY r.arm", t.I("id"))
	out := []result{}
	for _, j := range form.Jobs {
		first, best := len(out), int64(0)
		for _, r := range rs {
			if r.S("job") != j.Key {
				continue
			}
			n, a := r.I("n"), arms[r.I("arm")]
			out = append(out, result{Job: j.Key, JobName: j.Name, Arm: a.Name, ID: a.ID, N: n, Form: r.I("form"), Good: r.I("good"), Tokens: r.I("tokens") / n, Ms: r.I("ms") / n, Cost: usd(r.I("cost") / n)})
			best = max(best, r.I("good"))
		}
		for i := first; i < len(out); i++ {
			out[i].Best = out[i].Good == best && best > 0
		}
	}
	return out
}

func (s *store) modelList(ws int64) []arm {
	out := []arm{{-1, "Rules, without a model"}}
	w, _ := s.DB.One("SELECT * FROM workspaces WHERE id=?", ws)
	if e, ok := s.engine(w, s.desk(ws), 0); ok {
		out = append(out, arm{0, e.m.Name + " (settings)"})
	}
	rs, _ := s.DB.All("SELECT id,name FROM models WHERE workspace_id=? ORDER BY name", ws)
	for _, r := range rs {
		out = append(out, arm{r.I("id"), r.S("name")})
	}
	return out
}

func jobName(key string) string {
	for _, j := range form.Jobs {
		if j.Key == key {
			return j.Name
		}
	}
	return key
}

func (s *store) trial(c *ctx) (Row, error) {
	t, err := s.DB.One("SELECT * FROM trials WHERE id=? AND workspace_id=?", c.ID("id"), c.WSID())
	if err == nil && t == nil {
		err = platform.ErrNotFound
	}
	return t, err
}

func (s *store) benchRoutes() {
	s.Member("GET /app/bench", "viewer", func(c *ctx) error {
		picks, ms := from[map[string]int64](s.desk(c.WSID()).S("jobs")), s.modelList(c.WSID())
		jobs := []Row{}
		for _, j := range form.Jobs {
			id := picks[j.Key]
			if !slices.ContainsFunc(ms, func(a arm) bool { return a.ID == id }) {
				id = -1
			}
			jobs = append(jobs, Row{"Key": j.Key, "Name": j.Name, "Text": j.Text, "Pick": id, "Tasks": s.DB.Int("SELECT COUNT(*) FROM cases WHERE workspace_id=? AND job=?", c.WSID(), j.Key)})
		}
		real, _ := s.DB.All("SELECT job,model,COUNT(*) AS n,SUM(form='ok') AS ok,SUM(ms)/COUNT(*) AS ms,SUM(tokens)/COUNT(*) AS tokens,SUM(cost) AS cost FROM asks WHERE workspace_id=? AND trial_id=0 AND state='done' AND form<>'' GROUP BY job,model ORDER BY n DESC", c.WSID())
		for _, r := range real {
			r["usd"], r["name"] = usd(r.I("cost")), jobName(r.S("job"))
		}
		ts, err := s.DB.All("SELECT t.id,t.status,t.arms,t.created_at,(SELECT COUNT(*) FROM tasks x WHERE x.trial_id=t.id) AS n FROM trials t WHERE t.workspace_id=? ORDER BY t.id DESC LIMIT 30", c.WSID())
		if err != nil {
			return err
		}
		for _, t := range ts {
			names := []string{}
			for _, a := range from[[]arm](t.S("arms")) {
				names = append(names, a.Name)
			}
			t["names"] = strings.Join(names, ", ")
		}
		return c.Render("bench", Row{"Title": "Bench", "Jobs": jobs, "Models": ms, "Trials": ts, "Real": real, "Write": c.Can("editor"), "Manage": c.Can("manager"), "Tasks": s.DB.Int("SELECT COUNT(*) FROM cases WHERE workspace_id=?", c.WSID())})
	})
	s.Member("POST /app/bench", "editor", func(c *ctx) error {
		limit, err := dollars(c.F("cap"))
		if err != nil {
			return err
		}
		arms, all := []arm{}, s.modelList(c.WSID())
		for _, v := range c.R.Form["arm"] {
			n, err := strconv.ParseInt(v, 10, 64)
			if i := slices.IndexFunc(all, func(a arm) bool { return a.ID == n }); err == nil && i >= 0 && !slices.Contains(arms, all[i]) {
				arms = append(arms, all[i])
			}
		}
		where, args := "workspace_id=?", []any{c.WSID()}
		if j := c.F("job"); form.Known(j) {
			where += " AND job=?"
			args = append(args, j)
		}
		cs, err := s.DB.All("SELECT * FROM cases WHERE "+where+" ORDER BY id LIMIT 301", args...)
		if err != nil {
			return err
		}
		id, err := s.startTrial(c.WSID(), c.UID(), arms, cs, limit)
		if err != nil {
			return err
		}
		c.Audit("bench.start", fmt.Sprintf("#%d", id))
		return c.Go(fmt.Sprintf("/app/bench/%d", id), "")
	})
	s.Member("GET /app/bench/{id}", "viewer", func(c *ctx) error {
		t, err := s.trial(c)
		if err != nil {
			return err
		}
		arms := from[[]arm](t.S("arms"))
		ts, _ := s.DB.All("SELECT * FROM tasks WHERE trial_id=? ORDER BY k", t.I("id"))
		tries, _ := s.DB.All("SELECT * FROM tries WHERE trial_id=? ORDER BY k,arm", t.I("id"))
		type line struct {
			Task  Row
			Tries []Row
		}
		lines := []*line{}
		for _, x := range ts {
			x["name"] = jobName(x.S("job"))
			lines = append(lines, &line{Task: x})
		}
		for _, x := range tries {
			x["name"] = arms[x.I("arm")].Name
			lines[x.I("k")].Tries = append(lines[x.I("k")].Tries, x)
		}
		return c.Render("bench_one", Row{"Title": "Measurement", "T": t, "Results": s.results(t), "Lines": lines, "Done": len(tries), "Of": len(ts) * len(arms), "Cap": usd(t.I("cap")), "Manage": c.Can("manager"), "Write": c.Can("editor")})
	})
	s.Member("POST /app/bench/{id}/stop", "editor", func(c *ctx) error {
		t, err := s.trial(c)
		if err != nil {
			return err
		}
		s.mu.Lock()
		if cancel := s.trials[t.I("id")]; cancel != nil {
			cancel()
		}
		s.mu.Unlock()
		return c.Go(fmt.Sprintf("/app/bench/%d", t.I("id")), "It stops now.")
	})
	s.Member("POST /app/bench/{id}/delete", "manager", func(c *ctx) error {
		t, err := s.trial(c)
		if err != nil {
			return err
		}
		if n, err := s.DB.Changed("DELETE FROM trials WHERE id=? AND status<>'running'", t.I("id")); err != nil || n == 0 {
			return errors.Join(err, userErr("Stop it first."))
		}
		return c.Go("/app/bench", "Deleted.")
	})
	s.Member("POST /app/bench/jobs", "manager", func(c *ctx) error {
		picks, ms := from[map[string]int64](s.desk(c.WSID()).S("jobs")), s.modelList(c.WSID())
		if picks == nil {
			picks = map[string]int64{}
		}
		for _, j := range form.Jobs {
			v := c.F(j.Key)
			if v == "" {
				continue
			}
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || !slices.ContainsFunc(ms, func(a arm) bool { return a.ID == n }) {
				return userErr("This model does not exist.")
			}
			picks[j.Key] = n
		}
		if _, err := s.DB.Run("UPDATE desks SET jobs=? WHERE workspace_id=?", js(picks), c.WSID()); err != nil {
			return err
		}
		c.Audit("bench.jobs", js(picks))
		return c.Go("/app/bench", "Saved. New requests go to these models.")
	})
}
