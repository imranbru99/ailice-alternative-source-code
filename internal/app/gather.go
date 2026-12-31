package app

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/ailice-alternative-source-code/internal/find"
	"github.com/imranbru99/ailice-alternative-source-code/internal/platform"
	"github.com/imranbru99/ailice-alternative-source-code/internal/read"
)

var beginning sync.Map // inquiry → *sync.Mutex, so that the first pages are read once although several branches start together

// begin reads the pages that people named when they asked.
func (r *run) begin(x context.Context, q Row) error {
	v, _ := beginning.LoadOrStore(r.id, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	if r.DB.Int("SELECT begun FROM inquiries WHERE id=?", r.id) == 1 {
		return nil
	}
	for _, l := range from[[]string](q.S("links")) {
		if err := r.fetch(x, q, "", l); err != nil {
			return err
		}
	}
	_, _ = r.DB.Run("UPDATE inquiries SET begun=1 WHERE id=?", r.id)
	beginning.Delete(r.id)
	return nil
}

// fetch reads one page for an inquiry. A page that cannot be read is written down and is no error; only a stop or a full source list ends the work.
func (r *run) fetch(x context.Context, q Row, path, address string) error {
	r.mu.Lock()
	seen := r.urls[address]
	r.urls[address] = true
	r.mu.Unlock()
	if seen || r.DB.Int("SELECT COUNT(*) FROM sources WHERE inquiry_id=? AND url=?", r.id, address) > 0 {
		return nil
	}
	if n, _ := r.DB.Changed("UPDATE inquiries SET pages=pages+1 WHERE id=? AND pages<max_pages AND status='running'", r.id); n == 0 {
		r.write(r.id, path, 0, "Not opened, because the limit of %s is reached: %s", plural(q.I("max_pages"), "page", "pages"), clipText(address, 300))
		return nil
	}
	p, err := r.pages.Get(x, address, time.Duration(r.desk(r.ws).I("pause"))*time.Second)
	if x.Err() != nil {
		r.mu.Lock()
		delete(r.urls, address)
		r.mu.Unlock()
		return x.Err()
	}
	if err != nil {
		r.write(r.id, path, 0, "Not read: %s %s", clipText(address, 300), err.Error())
		return nil
	}
	id, err := r.keep(keeping{ws: r.ws, user: q.I("user_id"), inquiry: r.id, kind: "web", url: p.URL, asked: address, doc: p.Doc, sha: p.Sha, size: p.Size})
	var ue platform.UserError
	if errors.As(err, &ue) {
		r.write(r.id, path, 0, "Not kept: %s", ue.Error())
		return nil
	}
	if err != nil {
		return err
	}
	if id > 0 {
		r.write(r.id, path, id, "Read a page.")
		r.tell(q)
	}
	return nil
}

// gather looks for pages that may answer a question: results of the search service, and links on pages that were read already.
func (r *run) gather(x context.Context, q, b Row, query []string) error {
	found := []string{}
	if base := r.desk(r.ws).S("search"); base != "" && q.I("begun") >= 0 {
		hits, err := r.pages.Search(x, base, b.S("ask"), 3)
		if x.Err() != nil {
			return x.Err()
		}
		if err != nil {
			r.write(r.id, b.S("path"), 0, "%s", err.Error())
		}
		for _, h := range hits {
			found = append(found, h.URL)
		}
	}
	type step struct {
		url string
		n   int
	}
	next := []step{}
	pages, _ := r.DB.All("SELECT url,links FROM sources WHERE inquiry_id=? AND kind='web' ORDER BY id", r.id)
	have := map[string]bool{}
	for _, p := range pages {
		have[p.S("url")] = true
	}
	for _, p := range pages {
		home, _ := url.Parse(p.S("url"))
		for _, l := range from[[]read.Link](p.S("links")) {
			u, err := url.Parse(l.Href)
			if err != nil || home == nil || u.Host != home.Host || have[l.Href] || slices.ContainsFunc(next, func(s step) bool { return s.url == l.Href }) {
				continue
			}
			n := 0
			ts := find.Terms(l.Text + " " + strings.NewReplacer("/", " ", "-", " ", "_", " ").Replace(u.Path))
			for _, w := range slices.Compact(slices.Sorted(slices.Values(query))) {
				if slices.Contains(ts, w) {
					n++
				}
			}
			if n > 0 {
				next = append(next, step{l.Href, n})
			}
		}
	}
	slices.SortStableFunc(next, func(a, b step) int { return b.n - a.n })
	for _, s := range next[:min(len(next), 2)] {
		found = append(found, s.url)
	}
	for _, u := range found {
		if err := r.fetch(x, q, b.S("path"), u); err != nil {
			return err
		}
	}
	return nil
}
