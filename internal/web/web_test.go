package web

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPolite(t *testing.T) {
	var asked, pages atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			asked.Add(1)
			fmt.Fprint(w, "User-agent: *\nDisallow: /secret\n")
		case "/moved":
			http.Redirect(w, r, "/secret/plan", 302)
		case "/round":
			http.Redirect(w, r, "/round", 302)
		case "/file":
			http.Redirect(w, r, "file:///etc/passwd", 302)
		case "/busy":
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(429)
		case "/gone":
			w.WriteHeader(410)
		case "/huge":
			w.Header().Set("Content-Type", "text/plain")
			for range 100 {
				_, _ = w.Write(make([]byte, 100<<10))
			}
		default:
			pages.Add(1)
			fmt.Fprintf(w, "<html><title>%s</title><p>Hello <a href='../x#y'>on</a>", r.URL.Path)
		}
	}))
	defer s.Close()
	r, x := New(true), context.Background()
	at := time.Now()
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			if _, err := r.Get(x, fmt.Sprintf("%s/p%d", s.URL, i), 200*time.Millisecond); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if d := time.Since(at); d < 600*time.Millisecond {
		t.Error("four pages of one site in", d)
	}
	if pages.Load() != 4 || asked.Load() == 0 {
		t.Error(pages.Load(), asked.Load())
	}
	p, err := r.Get(x, s.URL+"/a/b", 0)
	if err != nil || p.Doc.Title != "/a/b" || p.Doc.Links[0].Href != s.URL+"/x" || len(p.Sha) != 64 {
		t.Errorf("%+v %v", p, err)
	}
	for path, want := range map[string]string{"/secret": "robots.txt", "/moved": "robots.txt", "/round": "circles", "/file": "not opened", "/gone": "does not exist", "/huge": "5 MB"} {
		if _, err := r.Get(x, s.URL+path, 0); err == nil || !strings.Contains(err.Error(), want) {
			t.Error(path, err)
		}
	}
	if _, err := r.Get(x, s.URL+"/busy", 0); err == nil || !strings.Contains(err.Error(), "later") {
		t.Error(err)
	}
	if _, err := r.Get(x, s.URL+"/a", 0); err == nil || !strings.Contains(err.Error(), "long pauses") {
		t.Error("a site that asked to come back later was asked again:", err)
	}
}

func TestRobotsBroken(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer s.Close()
	if _, err := New(true).Get(context.Background(), s.URL+"/a", 0); err == nil || !strings.Contains(err.Error(), "robots.txt") {
		t.Error(err)
	}
}

func TestPrivate(t *testing.T) {
	var hits atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer s.Close()
	_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
	r := New(false)
	// names are looked up when the connection is made, so a name that changes its address meets the same check
	for _, h := range []string{"127.0.0.1", "localhost", "[::1]", "[::ffff:127.0.0.1]", "2130706433", "0x7f.1", "0.0.0.0", "169.254.169.254", "10.0.0.1", "192.168.1.1", "[fd00::1]", "100.64.0.1"} {
		x, stop := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := r.Get(x, "http://"+h+":"+port+"/", 0)
		stop()
		if err == nil {
			t.Error(h, "was opened")
		} else if h != "2130706433" && h != "0x7f.1" && !strings.Contains(err.Error(), "private network") {
			t.Error(h, err)
		}
	}
	if hits.Load() != 0 {
		t.Error("the private server was reached")
	}
	for _, u := range []string{"file:///etc/passwd", "ftp://a.b/c", "http://user:pass@example.com/", "javascript:alert(1)", "http://", "//x"} {
		if _, err := Clean(u); err == nil {
			t.Error(u)
		}
	}
}

func TestSearch(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" || r.URL.Query().Get("format") != "json" || r.URL.Query().Get("q") != "ferry & pier" {
			t.Error(r.URL)
		}
		fmt.Fprint(w, `{"results":[{"title":"A","url":"https://a.example/x"},{"title":"B","url":"javascript:alert(1)"},{"title":"C","url":"https://c.example/"}]}`)
	}))
	defer s.Close()
	hs, err := New(true).Search(context.Background(), s.URL, "ferry & pier", 5)
	if err != nil || len(hs) != 2 || hs[1].URL != "https://c.example/" {
		t.Error(hs, err)
	}
}
