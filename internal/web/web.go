// Package web reads single pages politely: it asks robots.txt first, waits between two pages of one site,
// checks every redirect again, and never reaches private addresses unless the operator allows them.
package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/ailice-alternative-source-code/internal/agent"
	"github.com/imranbru99/ailice-alternative-source-code/internal/read"
	"github.com/imranbru99/ailice-alternative-source-code/internal/robots"
)

const (
	agentName = "Headwater/1.0"
	patience  = 45 * time.Second // the longest wait for one page
	remember  = time.Hour        // how long a robots.txt counts
)

// Page is a page as it arrived.
type Page struct {
	URL  string // after redirects
	Doc  *read.Doc
	Sha  string // of the bytes
	Size int
}

type site struct {
	mu    sync.Mutex
	next  time.Time
	rules *robots.File
	at    time.Time
	open  string // "http://host" of the rules
}

// Reader keeps the pauses for all workspaces of a server together, so that a site is spared whoever asks.
type Reader struct {
	client *http.Client
	mu     sync.Mutex
	sites  map[string]*site
}

// New returns a reader.
func New(private bool) *Reader {
	c := agent.Client(private, 40*time.Second)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Reader{client: c, sites: map[string]*site{}}
}

// Clean checks an address and brings it into one form.
func Clean(s string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || len(s) > 2000 {
		return "", read.Refusal("“" + short(s) + "” is not a web address. It must start with http:// or https://.")
	}
	if u.User != nil {
		return "", read.Refusal("Addresses with a user name or password are not opened.")
	}
	u.Fragment, u.RawFragment = "", ""
	u.Host = strings.ToLower(u.Host)
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), nil
}

func short(s string) string {
	if r := []rune(s); len(r) > 80 {
		return string(r[:80]) + "…"
	}
	return s
}

func (r *Reader) site(host string) *site {
	r.mu.Lock()
	defer r.mu.Unlock()
	x := r.sites[host]
	if x == nil {
		if len(r.sites) > 5000 {
			for k, v := range r.sites {
				if time.Since(v.next) > remember && time.Since(v.at) > remember {
					delete(r.sites, k)
				}
			}
		}
		x = &site{}
		r.sites[host] = x
	}
	return x
}

// turn waits until the site may be asked again. Several readers get their turns one after another.
func (x *site) turn(ctx context.Context, gap time.Duration) error {
	x.mu.Lock()
	now := time.Now()
	at := x.next
	if at.Before(now) {
		at = now
	}
	if at.Sub(now) > patience {
		x.mu.Unlock()
		return read.Refusal("This site asks for long pauses between two pages. Try it again later.")
	}
	x.next = at.Add(gap)
	x.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(at.Sub(now)):
		return nil
	}
}

func (r *Reader) get(ctx context.Context, u string) (*http.Response, error) {
	q, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, read.Refusal("This address cannot be opened.")
	}
	q.Header.Set("User-Agent", agentName)
	q.Header.Set("Accept", "text/html,application/pdf,text/plain,text/csv;q=0.9,*/*;q=0.5")
	a, err := r.client.Do(q)
	if err != nil {
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case strings.Contains(err.Error(), "private and local addresses"):
			return nil, read.Refusal("This address belongs to a private network and is not opened.")
		}
		return nil, read.Refusal("The site did not answer.")
	}
	return a, nil
}

// rules reads robots.txt of a site: missing means everything is allowed, a broken server means nothing is.
func (r *Reader) rules(ctx context.Context, u *url.URL, x *site) (*robots.File, error) {
	origin := u.Scheme + "://" + u.Host
	x.mu.Lock()
	if x.rules != nil && x.open == origin && time.Since(x.at) < remember {
		defer x.mu.Unlock()
		return x.rules, nil
	}
	x.mu.Unlock()
	f, at := robots.Closed(), origin+"/robots.txt"
	for range 4 {
		a, err := r.get(ctx, at)
		if err != nil {
			return nil, err
		}
		b, _ := io.ReadAll(io.LimitReader(a.Body, 500<<10))
		_ = a.Body.Close()
		if a.StatusCode/100 == 3 {
			next, err := a.Location()
			if err != nil {
				f = robots.None()
				break
			}
			at = next.String()
			continue
		}
		switch {
		case a.StatusCode/100 == 2:
			f = robots.Parse(string(b))
		case a.StatusCode/100 == 4 && a.StatusCode != 429:
			f = robots.None()
		}
		break
	}
	x.mu.Lock()
	x.rules, x.at, x.open = f, time.Now(), origin
	x.mu.Unlock()
	return f, nil
}

// Get reads one page. pause is the shortest time between two pages of a site.
func (r *Reader) Get(ctx context.Context, address string, pause time.Duration) (*Page, error) {
	at, err := Clean(address)
	if err != nil {
		return nil, err
	}
	for range 6 {
		u, err := url.Parse(at)
		if err != nil {
			return nil, read.Refusal("This address cannot be opened.")
		}
		x := r.site(u.Host)
		f, err := r.rules(ctx, u, x)
		if err != nil {
			return nil, err
		}
		if !f.Allowed(u.RequestURI()) {
			return nil, read.Refusal("The site does not want programs to read this page (robots.txt).")
		}
		if err := x.turn(ctx, max(pause, f.Delay)); err != nil {
			return nil, err
		}
		a, err := r.get(ctx, at)
		if err != nil {
			return nil, err
		}
		if a.StatusCode/100 == 3 {
			next, err := a.Location()
			_ = a.Body.Close()
			if err != nil {
				return nil, read.Refusal("The page sends to nowhere.")
			}
			if at, err = Clean(next.String()); err != nil {
				return nil, read.Refusal("The page sends to an address that is not opened.")
			}
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(a.Body, read.MaxRaw+1))
		_ = a.Body.Close()
		switch c := a.StatusCode; {
		case c == 404 || c == 410:
			return nil, read.Refusal("The page does not exist (any more).")
		case c == 401 || c == 403:
			return nil, read.Refusal("The site does not show this page without signing in.")
		case c == 429 || c == 503:
			n, _ := strconv.Atoi(a.Header.Get("Retry-After"))
			x.mu.Lock()
			x.next = time.Now().Add(time.Duration(min(max(n, 60), 3600)) * time.Second)
			x.mu.Unlock()
			return nil, read.Refusal("The site asks to come back later.")
		case c != 200:
			return nil, read.Refusal(fmt.Sprintf("The site answered with the error %d.", c))
		}
		if err != nil {
			return nil, read.Refusal("The page broke off while it was read.")
		}
		d, err := read.Any(u.Path, a.Header.Get("Content-Type"), raw)
		if err != nil {
			return nil, err
		}
		h := sha256.Sum256(raw)
		for i := range d.Links {
			d.Links[i].Href = absolute(u, d.Links[i].Href)
		}
		return &Page{URL: at, Doc: d, Sha: hex.EncodeToString(h[:]), Size: len(raw)}, nil
	}
	return nil, read.Refusal("The page sends in circles.")
}

func absolute(u *url.URL, href string) string {
	v, err := u.Parse(href)
	if err != nil {
		return ""
	}
	s, err := Clean(v.String())
	if err != nil {
		return ""
	}
	return s
}

// Hit is a result of a search service.
type Hit struct{ Title, URL string }

// Search asks a search service that answers in the JSON form of SearXNG. The results are addresses only: their texts are not used.
func (r *Reader) Search(ctx context.Context, base, words string, n int) ([]Hit, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return nil, read.Refusal("The address of the search service cannot be used.")
	}
	v := u.Query()
	v.Set("q", words)
	v.Set("format", "json")
	u.RawQuery = v.Encode()
	if u.Path == "" || u.Path == "/" {
		u.Path = "/search"
	}
	a, err := r.get(ctx, u.String())
	if err != nil {
		var no read.Refusal
		if errors.As(err, &no) {
			return nil, read.Refusal("The search service could not be reached.")
		}
		return nil, err
	}
	defer a.Body.Close()
	var out struct {
		Results []struct{ Title, URL string }
	}
	if a.StatusCode != 200 || json.NewDecoder(io.LimitReader(a.Body, 4<<20)).Decode(&out) != nil {
		return nil, read.Refusal("The search service did not answer in the expected form.")
	}
	hits := []Hit{}
	for _, x := range out.Results {
		if s, err := Clean(x.URL); err == nil && len(hits) < n {
			hits = append(hits, Hit{short(x.Title), s})
		}
	}
	return hits, nil
}
