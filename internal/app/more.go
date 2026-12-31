package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/ailice-alternative-source-code/internal/agent"
	"github.com/imranbru99/ailice-alternative-source-code/internal/find"
	"github.com/imranbru99/ailice-alternative-source-code/internal/form"
	"github.com/imranbru99/ailice-alternative-source-code/internal/platform"
)

func (s *store) modules() error {
	for _, r := range []*platform.Resource{
		{Key: "outlines", Title: "Outlines", Singular: "outline", Icon: "list", Write: "editor", Limit: "outlines", Desc: "Questions that are asked again and again in the same way. Places in braces, such as {product}, are filled in at the start.", Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "question", Label: "Main question", Type: "text", Required: true, List: true, Help: "For example: Is {supplier} a good choice for {product}?"},
			{Name: "tree", Label: "Smaller questions", Type: "textarea", Help: "One on each line. Indent a line to put it below the one above. “Five years in all = B1 + B2 * 5” is a calculation with the figures of branches 1 and 2."},
		}, Actions: []platform.Action{{Name: "ask", Label: "Ask with this outline", Min: "editor", Do: func(_ *ctx, r Row) (string, error) {
			return "/app/inquiries/new?outline=" + r.S("id"), nil
		}}}, Check: func(_ *ctx, r Row) error {
			ns, err := parseOutline(r.S("tree"))
			if err != nil {
				return err
			}
			if deep, wide, all := measure(ns); deep > 5 || wide > 12 || all > 199 {
				return userErr("The outline is too large: at most 199 lines, 12 next to each other, and 5 levels.")
			}
			if len(find.Terms(hole.ReplaceAllString(r.S("question"), "place"))) == 0 || len([]rune(r.S("question"))) > 400 {
				return userErr("The main question needs a word that can be searched for, and at most 400 letters.")
			}
			if len(holes(r.S("question")+"\n"+r.S("tree"))) > 12 {
				return userErr("An outline has at most 12 places to fill in.")
			}
			return nil
		}},
		{Key: "cases", Title: "Test tasks", Singular: "test task", Icon: "check", Write: "editor", Desc: "Small tasks with a known answer. The bench gives them to several models and counts who is right.", Fields: []platform.Field{
			{Name: "question", Label: "Question", Type: "text", Required: true, List: true},
			{Name: "job", Label: "Job", Type: "select", Options: jobKeys, Required: true, List: true, Default: "pick", Help: "pick: read a passage. weigh: compare two statements. sum: write an answer from findings. words: name search words. divide: split a question."},
			{Name: "passage", Label: "Passage", Type: "textarea", Help: "For pick: the text. For weigh: two statements, each on its own line. For sum: findings, each on its own line. For the other jobs it stays empty."},
			{Name: "expect", Label: "A right answer contains", Type: "text", Required: true, List: true, Help: "“;” means and, “|” means or, “!” means not. NOTHING: the passage has no answer. For weigh: agree, differ or unrelated."},
		}, Check: func(_ *ctx, r Row) error {
			return checkTask(task{r.S("job"), r.S("question"), strings.ReplaceAll(r.S("passage"), "\r", ""), r.S("expect")})
		}},
		{Key: "models", Title: "Models", Singular: "model", Icon: "cpu", Write: "manager", Desc: "Language models with an OpenAI-compatible address, for example on your own computer. The bench shows which of them does which job best.", Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "base", Label: "Address", Type: "url", Required: true, List: true, Min: "manager", Help: "For example https://models.example.com/v1. Private addresses need ALLOW_PRIVATE_NETWORK=true on the server."},
			{Name: "model", Label: "Model name", Type: "text", Required: true, List: true, Help: "As the service calls it."},
			{Name: "secret", Label: "Key", Type: "secret", Help: "Stays empty when the service needs none."},
			{Name: "price_in", Label: "Cents for a million tokens sent", Type: "number", Help: "0 for a model of your own."},
			{Name: "price_out", Label: "Cents for a million tokens received", Type: "number"},
		}, Check: func(_ *ctx, r Row) error {
			if r.I("price_in") < 0 || r.I("price_out") < 0 || r.I("price_in") > 1e6 || r.I("price_out") > 1e6 {
				return userErr("A price is from 0 to 1,000,000 cents.")
			}
			return nil
		}},
		{Key: "hooks", Title: "Notices", Singular: "notice", Icon: "bolt", Write: "manager", Desc: "Tells another program that an inquiry is finished, paused or has changed. A notice carries numbers only, never questions or findings.", Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "url", Label: "Address", Type: "url", Required: true, List: true, Min: "manager", Help: "Public addresses only. Redirects are not followed."},
			{Name: "event", Label: "When", Type: "select", Options: []string{"all", "finished", "paused", "changed", "contradiction"}, Required: true, List: true, Default: "all"},
			{Name: "secret", Label: "Secret for the signature", Type: "secret", Required: true, Help: "Each notice is signed with HMAC-SHA256 in the header X-Headwater-Signature."},
			{Name: "active", Label: "Send", Type: "bool", List: true, Default: "1"},
		}, Actions: []platform.Action{{Name: "test", Label: "Send a test", Min: "manager", Do: func(c *ctx, r Row) (string, error) {
			s.enqueue(c.WSID(), r.I("id"), "test", Row{})
			return "/app/sendings", nil
		}}}},
	} {
		if err := s.AddResource(r); err != nil {
			return err
		}
	}
	return nil
}

// event writes a notice for every address that wants it. Nobody outside hears of private inquiries.
func (s *store) event(ws int64, name string, q Row) {
	if q.S("seen") == "me" {
		return
	}
	hs, _ := s.DB.All("SELECT id FROM hooks WHERE workspace_id=? AND active=1 AND event IN ('all',?)", ws, name)
	for _, h := range hs {
		s.enqueue(ws, h.I("id"), name, Row{"inquiry": q.I("id"), "edition": q.I("edition")})
	}
}

func (s *store) enqueue(ws, hook int64, name string, data Row) {
	body := js(Row{"event": name, "workspace": ws, "data": data, "at": platform.Now()})
	_, _ = s.DB.Insert("sendings", Row{"workspace_id": ws, "hook_id": hook, "event": name, "body": body, "next_at": platform.Now(), "created_at": platform.Now()})
	select {
	case s.soon <- struct{}{}:
	default:
	}
}

// post sends waiting notices, and tries again after one, five and thirty minutes.
func (s *store) post() {
	for {
		select {
		case <-s.base.Done():
			return
		case <-s.soon:
		case <-time.After(20 * time.Second):
		}
		rs, _ := s.DB.All("SELECT s.*,h.url,h.secret FROM sendings s JOIN hooks h ON h.id=s.hook_id WHERE s.status='waiting' AND s.next_at<=? ORDER BY s.id LIMIT 50", platform.Now())
		for _, r := range rs {
			said, ok := s.send(r)
			n := r.I("tries") + 1
			status, next := "sent", platform.Now()
			if !ok {
				status = "waiting"
				if n >= 4 {
					status = "failed"
				} else {
					next += []int64{60, 300, 1800}[n-1]
				}
			}
			_, _ = s.DB.Run("UPDATE sendings SET status=?,tries=?,next_at=?,said=? WHERE id=?", status, n, next, said, r.I("id"))
		}
	}
}

func sign(secret, body string, at int64) string {
	m := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(m, "%d.%s", at, body)
	return fmt.Sprintf("t=%d,v1=%s", at, hex.EncodeToString(m.Sum(nil)))
}

func (s *store) send(r Row) (string, bool) {
	x, cancel := context.WithTimeout(s.base, 12*time.Second)
	defer cancel()
	q, err := http.NewRequestWithContext(x, "POST", r.S("url"), bytes.NewReader([]byte(r.S("body"))))
	if err != nil {
		return "the address cannot be used", false
	}
	q.Header.Set("Content-Type", "application/json")
	q.Header.Set("User-Agent", "Headwater")
	q.Header.Set("X-Headwater-Event", r.S("event"))
	q.Header.Set("X-Headwater-Id", r.S("id"))
	q.Header.Set("X-Headwater-Signature", sign(s.Open(r.S("secret")), r.S("body"), platform.Now()))
	a, err := agent.ModelClient(s.Cfg.AllowPrivateNet, 10*time.Second).Do(q)
	if err != nil {
		if strings.Contains(err.Error(), "private") {
			return "private addresses are blocked", false
		}
		return "not reachable", false
	}
	defer a.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(a.Body, 64<<10))
	return fmt.Sprintf("answered %d", a.StatusCode), a.StatusCode/100 == 2
}

func (s *store) moreRoutes() {
	s.Public("GET /{$}", func(c *ctx) error {
		r := example()
		return c.Render("home", Row{"Title": "", "R": r, "Jobs": form.Jobs, "Map": draw(r.streams(), false), "Small": draw(r.streams(), true)})
	})
	s.Public("GET /example", func(c *ctx) error {
		r := example()
		return c.Render("example", Row{"Title": "Example report", "Q": r.Q, "R": r, "Map": draw(r.streams(), false), "Small": draw(r.streams(), true), "Public": true, "Example": true})
	})
	s.Public("GET /example/{n}", func(c *ctx) error {
		r, bs, err := exampleSource(c.ID("n"))
		if err != nil {
			return err
		}
		return c.Render("example_source", Row{"Title": r.S("title"), "R": r, "Blocks": bs})
	})
	s.Member("GET /app/sendings", "manager", func(c *ctx) error {
		rs, err := s.DB.All("SELECT s.*,h.name FROM sendings s JOIN hooks h ON h.id=s.hook_id WHERE s.workspace_id=? ORDER BY s.id DESC LIMIT 200", c.WSID())
		if err != nil {
			return err
		}
		return c.Render("sendings", Row{"Title": "Sent notices", "Rows": rs})
	})
	s.Member("GET /app/limits", "manager", func(c *ctx) error {
		d := s.desk(c.WSID())
		cost := "COALESCE(SUM(" + paid + "),0)"
		by := func(col string) []Row {
			rs, _ := s.DB.All("SELECT "+col+" AS name,COUNT(*) AS n,COALESCE(SUM("+burnt+"),0) AS tokens,"+cost+" AS cost FROM asks WHERE workspace_id=? AND month=? GROUP BY "+col+" ORDER BY cost DESC,n DESC", c.WSID(), month())
			for _, r := range rs {
				r["usd"] = usd(r.I("cost"))
			}
			return rs
		}
		jobs := by("job")
		for _, r := range jobs {
			r["name"] = jobName(r.S("name"))
		}
		un, _ := s.DB.All("SELECT a.id,a.job,a.model,a.why,a.hold,a.created_at,a.inquiry_id,CASE WHEN q.seen='team' OR q.user_id=? THEN q.title ELSE '' END AS title FROM asks a LEFT JOIN inquiries q ON q.id=a.inquiry_id WHERE a.workspace_id=? AND a.state='unknown' ORDER BY a.id DESC LIMIT 50", c.UID(), c.WSID())
		for _, r := range un {
			r["usd"], r["name"] = usd(r.I("hold")), jobName(r.S("job"))
		}
		used := s.DB.Int("SELECT "+cost+" FROM asks WHERE workspace_id=? AND month=?", c.WSID(), month())
		return c.Render("limits", Row{"Title": "Limits and costs", "D": d, "In": plainUSD(d.I("price_in")), "Out": plainUSD(d.I("price_out")), "Ceiling": plainUSD(d.I("ceiling")), "Used": usd(used), "UsedN": used, "Jobs": jobs, "Models": by("model"), "Unknown": un, "Month": time.Now().UTC().Format("January 2006")})
	})
	s.Member("POST /app/limits", "manager", func(c *ctx) error {
		vals := []int64{}
		for _, f := range [][2]string{{"in", "The price for a million tokens sent"}, {"out", "The price for a million tokens received"}, {"ceiling", "The limit for a month"}} {
			v, err := dollars(c.F(f[0]))
			if err != nil {
				return userErr("%s is a number from 0 to 1,000.", f[1])
			}
			vals = append(vals, v)
		}
		days, e1 := strconv.Atoi(c.F("keep_days"))
		pause, e2 := strconv.Atoi(c.F("pause"))
		if e1 != nil || e2 != nil || days < 0 || days > 3650 || pause < 1 || pause > 60 {
			return userErr("Days are from 0 to 3,650, and the pause between two pages of a site is from 1 to 60 seconds.")
		}
		search := strings.TrimRight(c.F("search"), "/")
		if search != "" {
			if u, err := url.Parse(search); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || len(search) > 300 {
				return userErr("The address of the search service looks like https://search.example.com.")
			}
		}
		s.desk(c.WSID())
		if _, err := s.DB.Run("UPDATE desks SET price_in=?,price_out=?,ceiling=?,keep_days=?,pause=?,search=? WHERE workspace_id=?", vals[0], vals[1], vals[2], days, pause, search, c.WSID()); err != nil {
			return err
		}
		c.Audit("limits.settings", fmt.Sprintf("in $%s, out $%s, month $%s, keep %d days, pause %d s", plainUSD(vals[0]), plainUSD(vals[1]), plainUSD(vals[2]), days, pause))
		return c.Go("/app/limits", "Saved. It counts from the next request on.")
	})
}
