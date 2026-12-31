package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/ailice-alternative-source-code/internal/platform"
	"github.com/imranbru99/ailice-alternative-source-code/internal/quote"
	"github.com/imranbru99/ailice-alternative-source-code/internal/read"
)

func input(c *ctx, v any) error {
	d := json.NewDecoder(c.R.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return userErr("Send one JSON object with the fields from the documentation.")
	}
	return nil
}

func (s *store) brief(q Row) Row {
	return Row{"id": q.I("id"), "question": q.S("title"), "status": q.S("status"), "why": q.S("why"), "edition": q.I("edition"), "first_edition": q.I("root_id"), "created_at": q.I("created_at"), "ended_at": q.I("ended_at"), "url": fmt.Sprintf("%s/app/inquiries/%d", s.Cfg.BaseURL, q.I("id"))}
}

// upto reads a limit in dollars from JSON.
func upto(v *float64) (int64, error) {
	if v == nil {
		return 500000, nil
	}
	if !(*v >= 0 && *v <= 1000) {
		return 0, userErr("“max_cost_usd” is from 0 to 1,000.")
	}
	return int64(*v*1e6 + .5), nil
}

func (s *store) apiRoutes() {
	one := func(h func(*ctx, Row) error) platform.Handler {
		return func(c *ctx) error {
			q, err := s.inquiry(c, c.ID("id"))
			if err != nil {
				return err
			}
			return h(c, q)
		}
	}
	s.API("GET /api/v1/inquiries", "viewer", func(c *ctx) error {
		where, args := mine(c, "q")
		if v := c.F("status"); v != "" {
			where += " AND q.status=?"
			args = append(args, v)
		}
		n := s.DB.Int("SELECT COUNT(*) FROM inquiries q WHERE "+where, args...)
		pg := min(max(1, Row{"n": c.F("page")}.I("n")), 1e6)
		rs, err := s.DB.All("SELECT * FROM inquiries q WHERE "+where+" ORDER BY q.id DESC LIMIT 50 OFFSET ?", append(args, (pg-1)*50)...)
		if err != nil {
			return err
		}
		out := []Row{}
		for _, r := range rs {
			out = append(out, s.brief(r))
		}
		return c.JSON(200, Row{"data": out, "total": n})
	})
	s.API("POST /api/v1/inquiries", "editor", func(c *ctx) error {
		var in struct {
			Question, Text, Tree, Every string
			Links                       []string
			Collections                 []int64
			Outline                     int64
			Values                      map[string]string
			Model, Web                  bool
			Limits                      map[string]int64
			MaxCost                     *float64 `json:"max_cost_usd"`
			Wait                        int
		}
		if err := input(c, &in); err != nil {
			return err
		}
		o := order{title: in.Question, text: in.Text, links: in.Links, shelves: in.Collections, models: in.Model, web: in.Web, every: in.Every, limits: map[string]int64{}}
		for k, v := range in.Limits {
			if !slices.ContainsFunc(bounds, func(b bound) bool { return b.Key == "max_"+k }) {
				return userErr("There is no limit “%s”.", k)
			}
			o.limits["max_"+k] = v
		}
		var err error
		if o.cost, err = upto(in.MaxCost); err != nil {
			return err
		}
		if in.Outline > 0 {
			r, err := s.Record("outlines", c.WSID(), in.Outline)
			if err != nil {
				return err
			}
			if o.title, in.Tree, err = filled(r, func(_ int, h string) string { return in.Values[h] }); err != nil {
				return err
			}
		}
		if o.tree, err = parseOutline(in.Tree); err != nil {
			return err
		}
		id, err := s.begin(c, o)
		if err != nil {
			return err
		}
		return s.waited(c, id, in.Wait, 201)
	})
	s.API("GET /api/v1/inquiries/{id}", "viewer", one(func(c *ctx, q Row) error { return c.JSON(200, s.report(q).data()) }))
	s.API("GET /api/v1/inquiries/{id}/{file}", "viewer", one(func(c *ctx, q Row) error { return s.export(c, q, c.R.PathValue("file")) }))
	s.API("POST /api/v1/inquiries/{id}/do", "editor", one(func(c *ctx, q Row) error {
		var in struct {
			Do, Branch, Question, Formula, Quote, Says, Doubt string
			Source                                            int64
			Wait                                              int
			Limits                                            map[string]int64
			MaxCost                                           *float64 `json:"max_cost_usd"`
		}
		if err := input(c, &in); err != nil {
			return err
		}
		if in.Do == "take" || in.Do == "back" || in.Do == "finish" {
			return userErr("Only a person in the panel can take over a branch.")
		}
		get := func(k string) string {
			switch k {
			case "ask":
				return in.Question
			case "formula":
				return in.Formula
			case "quote":
				return in.Quote
			case "says":
				return in.Says
			case "doubt":
				return in.Doubt
			case "source":
				return strconv.FormatInt(in.Source, 10)
			case "max_cost":
				if in.MaxCost != nil {
					return strconv.FormatFloat(*in.MaxCost, 'f', -1, 64)
				}
				return ""
			}
			if name, ok := strings.CutPrefix(k, "max_"); ok {
				if v, ok := in.Limits[name]; ok {
					return strconv.FormatInt(v, 10)
				}
			}
			return ""
		}
		if _, err := s.act(c, q, in.Do, in.Branch, get); err != nil {
			return err
		}
		return s.waited(c, q.I("id"), in.Wait, 200)
	}))
	s.API("POST /api/v1/inquiries/{id}/repeat", "editor", one(func(c *ctx, q Row) error {
		id, err := s.repeat(q, c.UID())
		if err != nil {
			return err
		}
		return s.waited(c, id, 0, 201)
	}))
	s.API("GET /api/v1/inquiries/{id}/changes", "viewer", one(func(c *ctx, q Row) error {
		d := s.compare(q)
		out := []Row{}
		side := func(f *reportFinding) any {
			if f == nil {
				return nil
			}
			return Row{"n": f.I("n"), "says": f.S("says"), "quote": f.S("quote")}
		}
		for _, r := range d.Rows {
			for _, g := range []struct {
				kind string
				ps   []pair
			}{{"changed", r.Moved}, {"new", r.New}, {"gone", r.Gone}} {
				for _, p := range g.ps {
					out = append(out, Row{"branch": r.Path, "question": r.Ask, "kind": g.kind, "before": side(p.Old), "now": side(p.New)})
				}
			}
		}
		return c.JSON(200, Row{"compared_with": d.Prev.I("id"), "changed": d.Changed, "changes": out})
	}))
	s.API("POST /api/v1/inquiries/{id}/sources", "editor", one(func(c *ctx, q Row) error {
		k, again, err := s.takeJSON(c)
		if err != nil {
			return err
		}
		n, err := s.supply(c, q, k, again)
		if err != nil {
			return err
		}
		return c.JSON(201, Row{"asked_again": n})
	}))
	s.API("DELETE /api/v1/inquiries/{id}", "editor", one(func(c *ctx, q Row) error {
		if q.I("user_id") != c.UID() {
			return platform.ErrForbidden
		}
		if err := s.eraseInquiry(q); err != nil {
			return err
		}
		c.W.WriteHeader(204)
		return nil
	}))
	s.API("GET /api/v1/collections", "viewer", func(c *ctx) error {
		rs, err := s.DB.All("SELECT s.id,s.name,s.note,(SELECT COUNT(*) FROM sources x WHERE x.shelf_id=s.id AND x.old=0) AS sources FROM shelves s WHERE s.workspace_id=? ORDER BY s.id", c.WSID())
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"data": rs})
	})
	s.API("POST /api/v1/collections", "editor", func(c *ctx) error {
		var in struct{ Name, Note string }
		if err := input(c, &in); err != nil {
			return err
		}
		id, err := s.newShelf(c, in.Name, in.Note)
		if err != nil {
			return err
		}
		return c.JSON(201, Row{"id": id})
	})
	s.API("GET /api/v1/collections/{id}/sources", "viewer", func(c *ctx) error {
		sh, err := s.shelf(c, c.ID("id"))
		if err != nil {
			return err
		}
		rs, err := s.DB.All("SELECT id,title,url,kind,form,sha AS sha256,size,created_at AS read_at FROM sources WHERE shelf_id=? AND old=0 ORDER BY id LIMIT 5000", sh.I("id"))
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"data": rs})
	})
	put := func(c *ctx, k keeping) error {
		id, err := s.keep(k)
		if err != nil {
			return err
		}
		if id == 0 {
			return userErr("This text is in the collection already.")
		}
		return c.JSON(201, Row{"id": id})
	}
	s.API("POST /api/v1/collections/{id}/sources", "editor", func(c *ctx) error {
		sh, err := s.shelf(c, c.ID("id"))
		if err != nil {
			return err
		}
		k, _, err := s.takeJSON(c)
		if err != nil {
			return err
		}
		k.shelf = sh.I("id")
		return put(c, k)
	})
	s.API("PUT /api/v1/collections/{id}/files/{name}", "editor", func(c *ctx) error {
		sh, err := s.shelf(c, c.ID("id"))
		if err != nil {
			return err
		}
		raw, err := io.ReadAll(io.LimitReader(c.R.Body, read.MaxRaw+1))
		if err != nil {
			return userErr("The file did not arrive completely. The limit is 5 MB.")
		}
		if len(raw) == 0 {
			return userErr("The file is empty.")
		}
		k, err := s.take(c, "", "", "", func() (string, string, []byte, error) { return c.R.PathValue("name"), "", raw, nil })
		if err != nil {
			return err
		}
		k.shelf = sh.I("id")
		return put(c, k)
	})
	s.API("GET /api/v1/sources/{id}", "viewer", func(c *ctx) error {
		r, err := s.source(c, c.ID("id"))
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"id": r.I("id"), "title": r.S("title"), "url": r.S("url"), "kind": r.S("kind"), "form": r.S("form"), "sha256": r.S("sha"), "size": r.I("size"), "read_at": r.I("created_at"), "text": r.S("text")})
	})
	s.API("DELETE /api/v1/sources/{id}", "editor", func(c *ctx) error {
		r, err := s.source(c, c.ID("id"))
		if err != nil {
			return err
		}
		if r.I("user_id") != c.UID() {
			return platform.ErrForbidden
		}
		ids, _ := s.copies(c, r)
		n := s.count(ids)
		if err := s.erase(ids); err != nil {
			return err
		}
		return c.JSON(200, Row{"findings_emptied": n.Findings, "inquiries_changed": n.Inquiries})
	})
	s.API("POST /api/v1/sources/{id}/verify", "viewer", func(c *ctx) error {
		r, err := s.source(c, c.ID("id"))
		if err != nil {
			return err
		}
		var in struct{ Quote string }
		if err := input(c, &in); err != nil {
			return err
		}
		text, bs, out := r.S("text"), from[[]read.Block](r.S("blocks")), []Row{}
		if quote.Letters(in.Quote) >= 2 {
			for _, p := range quote.Find(text, in.Quote) {
				if len(out) < 20 {
					out = append(out, Row{"from": p.From, "to": p.To, "text": text[p.From:p.To], "place": read.Place(text, bs, p.From, p.To)})
				}
			}
		}
		return c.JSON(200, Row{"found": len(out) > 0, "places": out})
	})
}

func (s *store) takeJSON(c *ctx) (keeping, bool, error) {
	var in struct {
		URL, Title, Text string
		Again            bool `json:"ask_again"`
	}
	if err := input(c, &in); err != nil {
		return keeping{}, false, err
	}
	k, err := s.take(c, in.URL, in.Title, in.Text, noFile)
	return k, in.Again, err
}

// waited answers when an inquiry has come to rest, or after some seconds.
func (s *store) waited(c *ctx, id int64, secs, code int) error {
	end := time.Now().Add(time.Duration(max(0, min(secs, 60))) * time.Second)
	for {
		q, err := s.DB.One("SELECT * FROM inquiries WHERE id=?", id)
		if err != nil {
			return err
		}
		if q == nil {
			return platform.ErrNotFound
		}
		rest := q.S("status") != "running"
		if rest && secs > 0 {
			return c.JSON(code, s.report(q).data())
		}
		if rest || !time.Now().Before(end) {
			return c.JSON(code, s.brief(q))
		}
		select {
		case <-c.R.Context().Done():
			return errors.New("the caller has left")
		case <-time.After(100 * time.Millisecond):
		}
	}
}
