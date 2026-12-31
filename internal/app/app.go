// Package app contains the product: inquiries that grow as a tree of questions, findings with verified quotations,
// kept sources, contradictions, reports, repeats, and the measuring of models for each small job.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/ailice-alternative-source-code/internal/agent"
	"github.com/imranbru99/ailice-alternative-source-code/internal/platform"
	"github.com/imranbru99/ailice-alternative-source-code/internal/web"
)

type (
	// Row is a database record.
	Row = platform.Row
	ctx = platform.Ctx
)

func userErr(f string, a ...any) error { return platform.UserError(fmt.Sprintf(f, a...)) }

const schema = `
CREATE TABLE IF NOT EXISTS desks(workspace_id INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE, price_in INTEGER NOT NULL DEFAULT 3000000, price_out INTEGER NOT NULL DEFAULT 15000000, ceiling INTEGER NOT NULL DEFAULT 5000000, keep_days INTEGER NOT NULL DEFAULT 0, pause INTEGER NOT NULL DEFAULT 2, search TEXT NOT NULL DEFAULT '', jobs TEXT NOT NULL DEFAULT '{}');
CREATE TABLE IF NOT EXISTS shelves(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, name TEXT NOT NULL, note TEXT NOT NULL DEFAULT '', user_id INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_shelves ON shelves(workspace_id);
CREATE TABLE IF NOT EXISTS inquiries(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, user_id INTEGER NOT NULL, title TEXT NOT NULL, seen TEXT NOT NULL DEFAULT 'team' CHECK(seen IN ('team','me')), status TEXT NOT NULL DEFAULT 'running' CHECK(status IN ('running','paused','done','stopped')), why TEXT NOT NULL DEFAULT '', models INTEGER NOT NULL DEFAULT 0, web INTEGER NOT NULL DEFAULT 0, shelves TEXT NOT NULL DEFAULT '[]', links TEXT NOT NULL DEFAULT '[]', begun INTEGER NOT NULL DEFAULT 0,
 max_depth INTEGER NOT NULL, max_width INTEGER NOT NULL, max_branches INTEGER NOT NULL, max_reads INTEGER NOT NULL, max_pages INTEGER NOT NULL, max_tokens INTEGER NOT NULL, max_cost INTEGER NOT NULL, max_minutes INTEGER NOT NULL, pages INTEGER NOT NULL DEFAULT 0, ran INTEGER NOT NULL DEFAULT 0, run_at INTEGER NOT NULL DEFAULT 0, last_n INTEGER NOT NULL DEFAULT 0, saved INTEGER NOT NULL DEFAULT 0,
 root_id INTEGER NOT NULL DEFAULT 0, edition INTEGER NOT NULL DEFAULT 1, every TEXT NOT NULL DEFAULT '' CHECK(every IN ('','week','month')), next_at INTEGER NOT NULL DEFAULT 0, share TEXT NOT NULL DEFAULT '', sig TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, ended_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_inquiries ON inquiries(workspace_id,id);
CREATE INDEX IF NOT EXISTS ix_inquiries_root ON inquiries(root_id);
CREATE UNIQUE INDEX IF NOT EXISTS ux_inquiries_share ON inquiries(share) WHERE share<>'';
CREATE TABLE IF NOT EXISTS sources(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, shelf_id INTEGER REFERENCES shelves(id) ON DELETE CASCADE, inquiry_id INTEGER REFERENCES inquiries(id) ON DELETE CASCADE, chain INTEGER NOT NULL DEFAULT 0, old INTEGER NOT NULL DEFAULT 0, kind TEXT NOT NULL CHECK(kind IN ('web','file','text')), url TEXT NOT NULL DEFAULT '', name TEXT NOT NULL DEFAULT '', title TEXT NOT NULL, form TEXT NOT NULL, charset TEXT NOT NULL DEFAULT '', dated TEXT NOT NULL DEFAULT '', size INTEGER NOT NULL, sha TEXT NOT NULL, text_sha TEXT NOT NULL, text TEXT NOT NULL, blocks TEXT NOT NULL, links TEXT NOT NULL DEFAULT '[]', part INTEGER NOT NULL DEFAULT 0, checked_at INTEGER NOT NULL DEFAULT 0, user_id INTEGER NOT NULL, created_at INTEGER NOT NULL, CHECK((shelf_id IS NULL)<>(inquiry_id IS NULL)));
CREATE INDEX IF NOT EXISTS ix_sources_shelf ON sources(shelf_id,old);
CREATE INDEX IF NOT EXISTS ix_sources_inquiry ON sources(inquiry_id);
CREATE INDEX IF NOT EXISTS ix_sources_ws ON sources(workspace_id,url);
CREATE TABLE IF NOT EXISTS branches(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, inquiry_id INTEGER NOT NULL REFERENCES inquiries(id) ON DELETE CASCADE, parent_id INTEGER REFERENCES branches(id) ON DELETE CASCADE, origin_id INTEGER NOT NULL DEFAULT 0, depth INTEGER NOT NULL, pos INTEGER NOT NULL, path TEXT NOT NULL, kind TEXT NOT NULL DEFAULT 'ask' CHECK(kind IN ('ask','calc')), ask TEXT NOT NULL, k TEXT NOT NULL, formula TEXT NOT NULL DEFAULT '', by TEXT NOT NULL DEFAULT 'person', state TEXT NOT NULL DEFAULT 'waiting' CHECK(state IN ('waiting','working','split','hand','done','empty','cut','failed')), fixed INTEGER NOT NULL DEFAULT 0, gen INTEGER NOT NULL DEFAULT 1, stale INTEGER NOT NULL DEFAULT 0, taker INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '', missing TEXT NOT NULL DEFAULT '', open TEXT NOT NULL DEFAULT '[]', words TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, ended_at INTEGER NOT NULL DEFAULT 0, UNIQUE(inquiry_id,path));
CREATE INDEX IF NOT EXISTS ix_branches ON branches(parent_id);
CREATE TABLE IF NOT EXISTS findings(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, inquiry_id INTEGER NOT NULL REFERENCES inquiries(id) ON DELETE CASCADE, branch_id INTEGER NOT NULL REFERENCES branches(id) ON DELETE CASCADE, n INTEGER NOT NULL, kind TEXT NOT NULL DEFAULT 'quote' CHECK(kind IN ('quote','calc','note')), state TEXT NOT NULL DEFAULT 'open' CHECK(state IN ('open','dropped','gone')), says TEXT NOT NULL, quote TEXT NOT NULL DEFAULT '', source_id INTEGER REFERENCES sources(id) ON DELETE SET NULL, a INTEGER NOT NULL DEFAULT 0, z INTEGER NOT NULL DEFAULT 0, place TEXT NOT NULL DEFAULT '', under TEXT NOT NULL DEFAULT '', doubt TEXT NOT NULL DEFAULT '', figure TEXT NOT NULL DEFAULT '', steps TEXT NOT NULL DEFAULT '[]', refs TEXT NOT NULL DEFAULT '[]', by TEXT NOT NULL, note TEXT NOT NULL DEFAULT '', user_id INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, UNIQUE(inquiry_id,n));
CREATE INDEX IF NOT EXISTS ix_findings ON findings(branch_id);
CREATE INDEX IF NOT EXISTS ix_findings_source ON findings(source_id);
CREATE UNIQUE INDEX IF NOT EXISTS ux_findings_place ON findings(branch_id,source_id,a,z) WHERE kind='quote' AND state<>'gone';
CREATE TABLE IF NOT EXISTS clashes(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, inquiry_id INTEGER NOT NULL REFERENCES inquiries(id) ON DELETE CASCADE, a_id INTEGER NOT NULL REFERENCES findings(id) ON DELETE CASCADE, b_id INTEGER NOT NULL REFERENCES findings(id) ON DELETE CASCADE, kind TEXT NOT NULL, why TEXT NOT NULL, by TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'open' CHECK(state IN ('open','settled')), verdict TEXT NOT NULL DEFAULT '', user_id INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, UNIQUE(a_id,b_id));
CREATE INDEX IF NOT EXISTS ix_clashes ON clashes(inquiry_id);
CREATE TABLE IF NOT EXISTS answers(branch_id INTEGER NOT NULL REFERENCES branches(id) ON DELETE CASCADE, seq INTEGER NOT NULL, text TEXT NOT NULL, refs TEXT NOT NULL, by TEXT NOT NULL, PRIMARY KEY(branch_id,seq));
CREATE TABLE IF NOT EXISTS asks(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, k TEXT NOT NULL UNIQUE, inquiry_id INTEGER NOT NULL DEFAULT 0, branch_id INTEGER NOT NULL DEFAULT 0, trial_id INTEGER NOT NULL DEFAULT 0, job TEXT NOT NULL, model TEXT NOT NULL, month TEXT NOT NULL, state TEXT NOT NULL CHECK(state IN ('out','done','failed','unknown')), form TEXT NOT NULL DEFAULT '', hold_tokens INTEGER NOT NULL, hold INTEGER NOT NULL, tokens INTEGER NOT NULL DEFAULT 0, cost INTEGER NOT NULL DEFAULT 0, ms INTEGER NOT NULL DEFAULT 0, reply TEXT NOT NULL DEFAULT '', wipe INTEGER NOT NULL DEFAULT 0, why TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_asks ON asks(workspace_id,month,state);
CREATE INDEX IF NOT EXISTS ix_asks_inquiry ON asks(inquiry_id);
CREATE INDEX IF NOT EXISTS ix_asks_trial ON asks(trial_id);
CREATE TABLE IF NOT EXISTS memos(workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, root_id INTEGER NOT NULL REFERENCES inquiries(id) ON DELETE CASCADE, k TEXT NOT NULL, text_sha TEXT NOT NULL, reply TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(root_id,k));
CREATE INDEX IF NOT EXISTS ix_memos ON memos(workspace_id,text_sha);
CREATE TABLE IF NOT EXISTS diary(id INTEGER PRIMARY KEY AUTOINCREMENT, inquiry_id INTEGER NOT NULL REFERENCES inquiries(id) ON DELETE CASCADE, path TEXT NOT NULL DEFAULT '', source_id INTEGER REFERENCES sources(id) ON DELETE SET NULL, text TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_diary ON diary(inquiry_id,id);
CREATE TABLE IF NOT EXISTS trials(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, status TEXT NOT NULL DEFAULT 'running' CHECK(status IN ('running','done','stopped')), why TEXT NOT NULL DEFAULT '', arms TEXT NOT NULL, cap INTEGER NOT NULL, user_id INTEGER NOT NULL, created_at INTEGER NOT NULL, ended_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS tasks(trial_id INTEGER NOT NULL REFERENCES trials(id) ON DELETE CASCADE, k INTEGER NOT NULL, case_id INTEGER NOT NULL, job TEXT NOT NULL, question TEXT NOT NULL, passage TEXT NOT NULL, expect TEXT NOT NULL, PRIMARY KEY(trial_id,k));
CREATE INDEX IF NOT EXISTS ix_tasks_case ON tasks(case_id);
CREATE TABLE IF NOT EXISTS tries(trial_id INTEGER NOT NULL REFERENCES trials(id) ON DELETE CASCADE, arm INTEGER NOT NULL, k INTEGER NOT NULL, form INTEGER NOT NULL, good INTEGER NOT NULL, tries INTEGER NOT NULL, tokens INTEGER NOT NULL, cost INTEGER NOT NULL, ms INTEGER NOT NULL, answer TEXT NOT NULL, why TEXT NOT NULL, PRIMARY KEY(trial_id,arm,k));
CREATE TABLE IF NOT EXISTS sendings(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, hook_id INTEGER NOT NULL REFERENCES hooks(id) ON DELETE CASCADE, event TEXT NOT NULL, body TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'waiting', tries INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL, said TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
CREATE TRIGGER IF NOT EXISTS tr_case_gone AFTER DELETE ON cases BEGIN
 UPDATE tries SET answer='',why='' WHERE EXISTS(SELECT 1 FROM tasks t WHERE t.trial_id=tries.trial_id AND t.k=tries.k AND t.case_id=OLD.id);
 UPDATE tasks SET question='',passage='',expect='' WHERE case_id=OLD.id;
END;
`

// store is the product on top of the platform.
type store struct {
	*platform.App
	base   context.Context
	mu     sync.Mutex
	runs   map[int64]*run
	trials map[int64]context.CancelFunc
	wg     sync.WaitGroup
	begins sync.Mutex // one start after the other, so that a double click starts one thing
	soon   chan struct{}
	seats  chan struct{} // how many model requests the server sends at the same time
	pages  *web.Reader
}

var current *store // used by the demo data, which gets only the platform

// Setup registers the product on a platform.
func Setup(base context.Context, a *platform.App) error {
	s := &store{App: a, base: base, runs: map[int64]*run{}, trials: map[int64]context.CancelFunc{}, soon: make(chan struct{}, 1), seats: make(chan struct{}, 12), pages: web.New(a.Cfg.AllowPrivateNet)}
	current = s
	if err := s.modules(); err != nil {
		return err
	}
	if _, err := a.DB.Exec(schema); err != nil {
		return err
	}
	s.inquiryRoutes()
	s.sourceRoutes()
	s.reportRoutes()
	s.benchRoutes()
	s.moreRoutes()
	s.apiRoutes()
	a.Dashboard = s.dashboard
	a.Starter = s.starter
	if err := s.pickUp(); err != nil {
		return err
	}
	go s.post()
	a.Every(base, 5*time.Minute, func(context.Context) { s.sweep() })
	return nil
}

func js(v any) string { b, _ := json.Marshal(v); return string(b) }

func from[T any](s string) T {
	var v T
	_ = json.Unmarshal([]byte(s), &v)
	return v
}

func month() string { return time.Now().UTC().Format("2006-01") }

func byKey(c *ctx) bool { return strings.HasPrefix(c.R.URL.Path, "/api/") }

// desk returns the settings of a workspace.
func (s *store) desk(ws int64) Row {
	_, _ = s.DB.Run("INSERT OR IGNORE INTO desks(workspace_id) VALUES(?)", ws)
	r, _ := s.DB.One("SELECT * FROM desks WHERE workspace_id=?", ws)
	return r
}

// engine is a model with its prices.
type engine struct {
	id      int64 // 0: the model of the workspace settings
	m       agent.Model
	in, out int64 // millionths of a dollar for a million tokens
}

func (e engine) cost(in, out int64) int64 { return (in*e.in + out*e.out + 999_999) / 1_000_000 }

// engines returns the model for each job. A job without an entry is done by rules.
func (s *store) engines(ws int64) map[string]engine {
	out := map[string]engine{}
	w, _ := s.DB.One("SELECT * FROM workspaces WHERE id=?", ws)
	d := s.desk(ws)
	picks := from[map[string]int64](d.S("jobs"))
	for _, j := range jobKeys {
		id := picks[j]
		if id < 0 {
			continue
		}
		if e, ok := s.engine(w, d, id); ok {
			out[j] = e
		}
	}
	return out
}

func (s *store) engine(w, d Row, id int64) (engine, bool) {
	zero := 0.0
	if id > 0 {
		r, _ := s.DB.One("SELECT * FROM models WHERE id=? AND workspace_id=?", id, w.I("id"))
		if r == nil {
			return engine{}, false
		}
		return engine{id, agent.Model{Base: r.S("base"), Name: r.S("model"), Key: s.Open(r.S("secret")), AllowPrivate: s.Cfg.AllowPrivateNet, Temperature: &zero}, r.I("price_in") * 10000, r.I("price_out") * 10000}, true
	}
	if w.S("llm_base") != "" && w.S("llm_model") != "" {
		return engine{0, agent.Model{Base: w.S("llm_base"), Name: w.S("llm_model"), Key: s.Open(w.S("llm_key")), AllowPrivate: s.Cfg.AllowPrivateNet}, d.I("price_in"), d.I("price_out")}, true
	}
	m := agent.Model{Base: s.Cfg.LLMBase, Name: s.Cfg.LLMModel, Key: s.Cfg.LLMKey, AllowPrivate: true} // the operator chose this address
	return engine{0, m, d.I("price_in"), d.I("price_out")}, m.Ready()
}

const paid = "CASE WHEN state IN ('done','failed') THEN cost ELSE hold END"
const burnt = "CASE WHEN state IN ('done','failed') THEN tokens ELSE hold_tokens END"

// limitErr says that a request or a page was not paid for, because a limit is reached.
type limitErr string

func (l limitErr) Error() string { return string(l) }

var (
	errMoved = errors.New("the branch was changed by somebody")
	errLost  = errors.New("the answer of a paid request was lost")
	errPlain = errors.New("no model does this job")
)

// usd writes millionths of a dollar.
func usd(n int64) string {
	switch {
	case n == 0:
		return "$0"
	case n < 10000:
		return strings.TrimRight(fmt.Sprintf("$%.5f", float64(n)/1e6), "0")
	}
	return fmt.Sprintf("$%.2f", float64(n)/1e6)
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return platform.Big(n) + " " + many
}

// topic is where changes of an inquiry are announced. Private ones reach their owner only.
func topic(q Row) string {
	if q.S("seen") == "me" {
		return "user:" + q.S("user_id")
	}
	return "ws:" + q.S("workspace_id")
}

func (s *store) tell(q Row) { s.Hub.Publish(topic(q), "inquiry", Row{"id": q.I("id")}) }

func (s *store) write(inquiry int64, path string, source int64, f string, a ...any) {
	var src any
	if source > 0 {
		src = source
	}
	_, _ = s.DB.Run("INSERT INTO diary(inquiry_id,path,source_id,text,created_at) VALUES(?,?,?,?,?)", inquiry, path, src, fmt.Sprintf(f, a...), platform.Now())
}

// inquiry finds an inquiry that the person or key may see. A key is nobody in particular: it never reads what its maker keeps private.
func (s *store) inquiry(c *ctx, id int64) (Row, error) {
	q, err := s.DB.One("SELECT * FROM inquiries WHERE id=? AND workspace_id=?", id, c.WSID())
	if err != nil {
		return nil, err
	}
	if q == nil || q.S("seen") == "me" && (byKey(c) || q.I("user_id") != c.UID()) {
		return nil, platform.ErrNotFound
	}
	return q, nil
}

// mine is the condition for lists of inquiries that a person or key may see.
func mine(c *ctx, t string) (string, []any) {
	if byKey(c) {
		return t + ".workspace_id=? AND " + t + ".seen='team'", []any{c.WSID()}
	}
	return t + ".workspace_id=? AND (" + t + ".seen='team' OR " + t + ".user_id=?)", []any{c.WSID(), c.UID()}
}
