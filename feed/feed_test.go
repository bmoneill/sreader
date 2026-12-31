package feed

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mmcdole/gofeed"
)

// Wrap items in an RSS document
func rss(items string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
		<rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/">
		<channel><title>Title</title><description>Description</description>` + items + `</channel></rss>`
}

func parse(t *testing.T, items string) *gofeed.Feed {
	t.Helper()
	f, err := loadRSSFeed(testURL, strings.NewReader(rss(items)))
	if err != nil {
		t.Fatal("loadRSSFeed:", err)
	}
	return f
}

func TestFormatHTMLString(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Café Übermut 日本語 🎉", "Café Übermut 日本語 🎉"},
		{"a &amp; b &eacute;", "a & b é"},
		{"line\r\n\tline&#10;line", "line\n\tline\nline"},
		{"\x1b]0;PWNED\x07", "]0;PWNED"},
		{"&#27;]0;PWNED&#x7;", "]0;PWNED"},
		{"\u009b31m\u007f&#x9d;", "31m"},
		{"&amp;#27;[31m", " [31m"},
		{"&amp;#x1b[31m", " [31m"},
		{"&amp;&#27;#27;[31m", " [31m"},
		{"&amp;&amp;#27;#27;[31m", "& #27;[31m"},
		{"&amp;#8364;&amp;#10;", "&#8364;&#10;"},
		{"&amp;#7", " "},
		{"a &amp;#8 b &amp;#x7", "a   b  "},
		{"&amp;#7x", " x"},
	}
	for _, test := range tests {
		got := formatHTMLString(test.in)
		if got != test.want {
			t.Errorf("formatHTMLString(%q) = %q, want %q", test.in, got, test.want)
		}
		// The UI unescapes entries once more, possibly with text following them
		if ui := html.UnescapeString(got + " text"); removeControl(ui) != ui {
			t.Errorf("formatHTMLString(%q) unescapes to %q", test.in, ui)
		}
		if ui := html.UnescapeString(got); removeControl(ui) != ui {
			t.Errorf("formatHTMLString(%q) unescapes to %q", test.in, ui)
		}
	}
}

func TestLoadRSSFeedStripsAllFields(t *testing.T) {
	esc := "&amp;#27;]0;x&amp;#7;"
	body := "<rss><channel><title>" + esc + "</title><description>" + esc + "</description><item><title>" + esc +
		"</title><description>" + esc + "</description><link>http://example.com/&#x9b;31m</link></item></channel></rss>"
	f, err := loadRSSFeed(testURL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	item := f.Items[0]
	for _, s := range []string{f.Title, f.Description, item.Title, item.Description, item.Link} {
		if s == "" || removeControl(s) != s {
			t.Errorf("not stripped: %q", s)
		}
	}
}

// gofeed panics on this
func TestLoadRSSFeedPanic(t *testing.T) {
	body := `{"version":"https://jsonfeed.org/version/1.1","title":"x","items":[null]}`
	if f, err := loadRSSFeed(testURL, strings.NewReader(body)); err == nil || f != nil {
		t.Errorf("got %v, %v", f, err)
	}
}

func TestSync(t *testing.T) {
	item := `<item><title>Café</title><guid>1</guid><description>summary</description>
		<content:encoded><![CDATA[<p>full</p>]]></content:encoded></item>`
	release := make(chan bool)
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, rss(item)) })
	mux.HandleFunc("/malformed", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "<rss><channel><item>") })
	mux.HandleFunc("/stalled", func(w http.ResponseWriter, r *http.Request) { <-release })
	mux.HandleFunc("/stalledbody", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<rss><channel>")
		w.(http.Flusher).Flush()
		<-release
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	defer close(release)
	refused := httptest.NewServer(nil)
	refused.Close()

	oldTimeout := client.Timeout
	client.Timeout = 500 * time.Millisecond
	defer func() { client.Timeout = oldTimeout }()

	setup(t, refused.URL, server.URL+"/404", server.URL+"/malformed", server.URL+"/stalled",
		server.URL+"/stalledbody", "://bad", " ", server.URL+"/ok")
	err := Sync()
	if err == nil || !strings.HasPrefix(err.Error(), "6 of 7 feeds failed") {
		t.Errorf("Sync() = %v", err)
	}

	feeds := GetFeeds()
	if len(feeds) != 1 || len(feeds[0].Entries) != 1 {
		t.Fatalf("got %d feeds", len(feeds))
	}
	e := feeds[0].Entries[0]
	if e.Title != "Café" || e.Description != "summary" || e.Content != "<p>full</p>" {
		t.Errorf("got %+v", *e)
	}
}

func TestConditionalGet(t *testing.T) {
	const etag, lastModified = `W/"1"`, "Tue, 29 Dec 2026 05:56:52 GMT"
	var requests []http.Header
	body := "<rss><channel><item>"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Header)
		if r.Header.Get("If-None-Match") == etag && r.Header.Get("If-Modified-Since") == lastModified {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		w.Header().Set("Last-Modified", lastModified)
		fmt.Fprint(w, body)
	}))
	defer server.Close()
	setup(t, server.URL)

	// A feed that fails to parse must be fetched in full the next time
	if err := Sync(); err == nil {
		t.Error("expected an error")
	}
	body = rss(`<item><title>a</title></item>`)
	for i := 0; i < 2; i++ {
		if err := Sync(); err != nil {
			t.Error(err)
		}
		if f := GetFeedByURL(server.URL); f == nil || len(f.Entries) != 1 {
			t.Fatalf("wrong feed after sync %d", i)
		}
	}

	if len(requests) != 3 {
		t.Fatalf("got %d requests", len(requests))
	}
	for i, want := range []string{"", "", etag} {
		if got := requests[i].Get("If-None-Match"); got != want {
			t.Errorf("request %d: If-None-Match = %q, want %q", i, got, want)
		}
	}
}

func TestSyncCancelled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		syscall.Kill(os.Getpid(), syscall.SIGINT)
		<-r.Context().Done()
	}))
	defer server.Close()
	setup(t, server.URL)

	start := time.Now()
	if err := Sync(); err == nil || err.Error() != "sync cancelled" {
		t.Errorf("Sync() = %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("cancelling took too long")
	}
}

func TestOpenURL(t *testing.T) {
	// Stub programs, setsid does not exist on every system
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	for name, script := range map[string]string{
		"setsid": "exec \"$@\"",
		"nohup":  "exec \"$@\"",
		"stub":   "echo \"$@\" > " + out + ".tmp && mv " + out + ".tmp " + out,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	for name, open := range map[string]func(string, string) error{"browser": OpenInBrowser, "player": OpenInPlayer} {
		for _, url := range []string{"", "--help", "-x http://example.com/", "file:///etc/passwd", "javascript:alert(1)",
			"http://", "http://:80/", "example.com", "http://example.com/\x1b"} {
			if err := open(url, "stub"); err == nil {
				t.Errorf("%s: %q was accepted", name, url)
			}
		}
		for _, program := range []string{"sreader-no-such-program", "false"} {
			if err := open("http://example.com/", program); err == nil {
				t.Errorf("%s: no error for %s", name, program)
			}
		}
		if _, err := os.Stat(out); err == nil {
			t.Fatalf("%s: program was run", name)
		}

		url := "https://example.com/?a=1&b=2"
		if err := open(url, "stub"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		got, _ := os.ReadFile(out)
		if strings.TrimSpace(string(got)) != url {
			t.Errorf("%s: program was run with %q", name, got)
		}
		os.Remove(out)
	}
}

func TestFeedSizeLimit(t *testing.T) {
	body := rss(`<item><title>a</title></item>`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
	defer server.Close()
	setup(t, server.URL)

	oldSize := maxFeedSize
	defer func() { maxFeedSize = oldSize }()
	maxFeedSize = int64(len(body)) - 1
	if err := Sync(); err == nil || len(GetFeeds()) != 0 {
		t.Errorf("feed over the limit was stored: %v", err)
	}
	maxFeedSize++
	if err := Sync(); err != nil || len(GetFeeds()) != 1 {
		t.Errorf("feed at the limit was not stored: %v", err)
	}
}

func TestConcurrentRequestLimit(t *testing.T) {
	var active, most atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := most.Load(); n > old && !most.CompareAndSwap(old, n); old = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		fmt.Fprint(w, rss(""))
	}))
	defer server.Close()

	var urls []string
	for i := 0; i < 3*maxConcurrentRequests; i++ {
		urls = append(urls, fmt.Sprintf("%s/%d", server.URL, i))
	}
	setup(t, urls...)
	if err := Sync(); err != nil {
		t.Error(err)
	}
	if n := most.Load(); n > maxConcurrentRequests || n < 2 {
		t.Errorf("%d concurrent requests, want at most %d", n, maxConcurrentRequests)
	}
}

// Descriptions and content are HTML, which the UI unescapes
func TestEscapedMarkupIsKept(t *testing.T) {
	const text = "<code>&lt;div&gt;</code>"
	f := parse(t, `<item><title>a &amp;amp; b</title><description><![CDATA[`+text+`]]></description>
		<content:encoded><![CDATA[`+text+`]]></content:encoded></item>`)
	if item := f.Items[0]; item.Title != "a & b" || item.Description != text || item.Content != text {
		t.Errorf("got %q, %q, %q", item.Title, item.Description, item.Content)
	}
}
