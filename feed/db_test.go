package feed

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/bmoneill/sreader/config"
	"github.com/mmcdole/gofeed"
)

const testURL = "http://example.com/feed.xml"

// Schema used before GUIDs and validators were stored
const oldSchema = `CREATE TABLE feeds (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		url TEXT,
		title TEXT,
		description TEXT,
		last_updated DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE entries (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		feed_id INTEGER,
		url TEXT,
		title TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL DEFAULT '',
		date_published TEXT NOT NULL DEFAULT '',
		read INTEGER DEFAULT 0,
		FOREIGN KEY(feed_id) REFERENCES feeds(id)
	);`

// Open an empty database in a temporary directory and configure urls
func setup(t *testing.T, urls ...string) {
	t.Helper()
	dir := t.TempDir()
	oldConfig := *config.Config
	config.Config.DBFile = filepath.Join(dir, "sreader.db")
	config.Config.URLs = nil
	for i := range urls {
		config.Config.URLs = append(config.Config.URLs, &urls[i])
	}
	if err := InitDB(); err != nil {
		t.Fatal("InitDB:", err)
	}
	t.Cleanup(func() {
		CloseDB()
		*config.Config = oldConfig
	})
}

// Parse items as the contents of an RSS channel and store them
func addItems(t *testing.T, items string) {
	t.Helper()
	f := parse(t, items)
	if err := AddFeed(f, "", ""); err != nil {
		t.Fatal("AddFeed:", err)
	}
}

// Get the entries of the feed at testURL, failing if there are not n
func entries(t *testing.T, n int) []*Entry {
	t.Helper()
	f := GetFeedByURL(testURL)
	if f == nil {
		t.Fatal("feed not in database")
	}
	if len(f.Entries) != n {
		for _, e := range f.Entries {
			t.Logf("%+v", *e)
		}
		t.Fatalf("got %d entries, want %d", len(f.Entries), n)
	}
	return f.Entries
}

func TestSameMinute(t *testing.T) {
	setup(t)
	items := `
		<item><title>first</title><link>http://example.com/1</link><pubDate>Tue, 29 Dec 2026 05:56:10 GMT</pubDate></item>
		<item><title>second</title><link>http://example.com/2</link><pubDate>Tue, 29 Dec 2026 05:56:39 GMT</pubDate></item>`
	addItems(t, items)
	addItems(t, items)

	e := entries(t, 2)
	if e[0].Title != "second" || e[1].Title != "first" {
		t.Errorf("wrong order: %q, %q", e[0].Title, e[1].Title)
	}
	if e[0].DatePublished != "29 Dec 26 05:56 UTC" {
		t.Errorf("DatePublished = %q", e[0].DatePublished)
	}
}

func TestUndatedItems(t *testing.T) {
	setup(t)
	items := `
		<item><title>a</title><guid>1</guid></item>
		<item><title>b</title><pubDate>not a date</pubDate></item>
		<item><description>c</description></item>`
	addItems(t, items)
	if _, err := conn.Exec("UPDATE entries SET date_published = '2020-01-02T03:04:05Z'"); err != nil {
		t.Fatal(err)
	}
	addItems(t, items)

	for i, want := range []string{"a", "b", "c"} {
		e := entries(t, 3)[i]
		if e.Title+e.Description != want {
			t.Errorf("entry %d is %q, want %q", i, e.Title+e.Description, want)
		}
		if e.DatePublished != "02 Jan 20 03:04 UTC" {
			t.Errorf("%q was re-dated to %q", want, e.DatePublished)
		}
	}
}

func TestUpdateKeepsReadState(t *testing.T) {
	setup(t)
	addItems(t, `<item><title>old</title><guid>1</guid><link>http://example.com/old</link></item>`)
	id := entries(t, 1)[0].ID
	if err := MarkRead(int(id)); err != nil {
		t.Fatal(err)
	}
	addItems(t, `<item><title>new</title><guid>1</guid><link>http://example.com/new</link></item>`)

	e := entries(t, 1)[0]
	if e.ID != id || !e.Read || e.Title != "new" || e.URL != "http://example.com/new" {
		t.Errorf("got %+v", *e)
	}
}

// Entries without a date are listed in feed order, and newer ones first
func TestUndatedOrder(t *testing.T) {
	setup(t)
	items := `<item><title>b</title><guid>b</guid></item><item><title>c</title><guid>c</guid></item>`
	addItems(t, items)
	time.Sleep(10 * time.Millisecond)
	addItems(t, `<item><title>a</title><guid>a</guid></item>`+items)

	for i, want := range []string{"a", "b", "c"} {
		if got := entries(t, 3)[i].Title; got != want {
			t.Errorf("entry %d is %q, want %q", i, got, want)
		}
	}
}

// Items without a GUID that all link to the same page are different entries
func TestSharedLink(t *testing.T) {
	setup(t)
	item := `<item><title>v%d</title><link>http://example.com/</link><pubDate>Tue, 0%d Dec 2026 00:00:00 GMT</pubDate></item>`
	items := fmt.Sprintf(item, 2, 2) + fmt.Sprintf(item, 1, 1)
	addItems(t, items)
	addItems(t, fmt.Sprintf(item, 3, 3)+items)

	for i, want := range []string{"v3", "v2", "v1"} {
		if got := entries(t, 3)[i].Title; got != want {
			t.Errorf("entry %d is %q, want %q", i, got, want)
		}
	}
}

// The same GUID can be used by different feeds
func TestGUIDScope(t *testing.T) {
	setup(t)
	for _, url := range []string{"http://a.example.com/", "http://b.example.com/"} {
		f := &gofeed.Feed{Link: url, Items: []*gofeed.Item{{GUID: "1", Title: url}}}
		if err := AddFeed(f, "", ""); err != nil {
			t.Fatal(err)
		}
		if e := GetFeedByURL(url).Entries; len(e) != 1 || e[0].Title != url {
			t.Errorf("wrong entries for %s", url)
		}
	}
}

func TestFeedMetadataRefreshed(t *testing.T) {
	setup(t)
	f := &gofeed.Feed{Link: testURL, Title: "old", Description: "old"}
	if err := AddFeed(f, "", ""); err != nil {
		t.Fatal(err)
	}
	f.Title, f.Description = "new", "newer"
	if err := AddFeed(f, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := GetFeedByURL(testURL); got.Title != "new" || got.Description != "newer" {
		t.Errorf("got %q, %q", got.Title, got.Description)
	}
}

// If an entry cannot be stored, the validators must not be either
func TestValidatorsNotStoredOnFailure(t *testing.T) {
	setup(t)
	if err := AddFeed(&gofeed.Feed{Link: testURL}, `"1"`, "then"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec("CREATE TRIGGER fail BEFORE INSERT ON entries BEGIN SELECT RAISE(ABORT, 'fail'); END"); err != nil {
		t.Fatal(err)
	}
	if err := AddFeed(&gofeed.Feed{Link: testURL, Items: []*gofeed.Item{{GUID: "1"}}}, `"2"`, "now"); err == nil {
		t.Fatal("expected an error")
	}
	if etag, lastModified := getValidators(testURL); etag != `"1"` || lastModified != "then" {
		t.Errorf("got %q, %q", etag, lastModified)
	}
}

func TestMigration(t *testing.T) {
	dir := t.TempDir()
	oldConfig := *config.Config
	defer func() { *config.Config = oldConfig }()
	config.Config.DBFile = filepath.Join(dir, "sreader.db")

	db, err := sql.Open("sqlite3", config.Config.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(oldSchema+`
		INSERT INTO feeds (url, title, description) VALUES (?, 'T Caf ', '');
		INSERT INTO entries (feed_id, url, title, date_published, read) VALUES
			(1, 'http://example.com/gone', 'gone' || char(27) || ']0;x' || char(7), '31 Dec 25 23:59 UTC', 0),
			(1, 'http://example.com/a', 'Caf ', '29 Dec 26 05:56 UTC', 1),
			(1, 'http://example.com/', 'v1', '01 Nov 26 00:00 UTC', 1),
			(1, 'http://example.com/', 'v2', '02 Nov 26 00:00 UTC', 0),
			(1, '', 'no link', '01 Oct 26 00:00 UTC', 1)`, testURL)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	// Must be idempotent
	for i := 0; i < 2; i++ {
		CloseDB()
		if err := InitDB(); err != nil {
			t.Fatal("InitDB:", err)
		}
	}
	defer CloseDB()

	if etag, lastModified := getValidators(testURL); etag != "" || lastModified != "" {
		t.Error("upgraded database has validators")
	}
	old := entries(t, 5)
	if old[0].Title != "Caf " || old[0].DatePublished != "29 Dec 26 05:56 UTC" || old[4].Title != "gone]0;x" {
		t.Errorf("old entries wrong: %+v, %+v", *old[0], *old[4])
	}

	for i := 0; i < 2; i++ {
		addItems(t, `
			<item><title>v3</title><link>http://example.com/</link><pubDate>Tue, 03 Nov 2026 00:00:30 GMT</pubDate></item>
			<item><title>Café</title><link>http://example.com/a</link><guid>a</guid><pubDate>Tue, 29 Dec 2026 05:56:10 GMT</pubDate><content:encoded>full</content:encoded></item>
			<item><title>dropped</title><link>http://example.com/b</link><guid>b</guid><pubDate>Tue, 29 Dec 2026 05:56:39 GMT</pubDate></item>
			<item><title>v2</title><link>http://example.com/</link><pubDate>Mon, 02 Nov 2026 00:00:20 GMT</pubDate></item>
			<item><title>v1</title><link>http://example.com/</link><pubDate>Sun, 01 Nov 2026 00:00:10 GMT</pubDate></item>
			<item><title>no link</title><pubDate>Thu, 01 Oct 2026 00:00:05 GMT</pubDate></item>`)

		want := []struct {
			title string
			read  bool
		}{{"dropped", false}, {"Café", true}, {"v3", false}, {"v2", false}, {"v1", true}, {"no link", true}, {"gone]0;x", false}}
		got := entries(t, len(want))
		for i, w := range want {
			if got[i].Title != w.title || got[i].Read != w.read {
				t.Errorf("entry %d is %+v, want %+v", i, *got[i], w)
			}
		}
		if got[1].Content != "full" {
			t.Errorf("content not filled in: %+v", *got[1])
		}
	}
}

func TestGetFeedsOrder(t *testing.T) {
	urls := []string{"http://c/", "http://a/", "http://b/"}
	setup(t, urls...)
	for _, i := range []int{1, 2, 0} {
		if err := AddFeed(&gofeed.Feed{Link: urls[i]}, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.Exec("UPDATE feeds SET last_updated = '2030-01-01 00:00:00' WHERE url = 'http://b/'"); err != nil {
		t.Fatal(err)
	}
	for i, f := range GetFeeds() {
		if f.URL != urls[i] {
			t.Errorf("feed %d is %s, want %s", i, f.URL, urls[i])
		}
	}
}

// Entries keep their identity when the feed starts using GUIDs
func TestGUIDsAdded(t *testing.T) {
	setup(t)
	item := `<item>%s<title>%s</title><link>%s</link></item>`
	addItems(t, fmt.Sprintf(item, "", "a", "http://example.com/a")+
		fmt.Sprintf(item, "", "b", "http://example.com/")+fmt.Sprintf(item, "", "c", "http://example.com/"))
	for _, e := range entries(t, 3) {
		if err := MarkRead(int(e.ID)); err != nil {
			t.Fatal(err)
		}
	}

	for i := 0; i < 2; i++ {
		addItems(t, fmt.Sprintf(item, "<guid>1</guid>", "a", "http://example.com/a")+
			fmt.Sprintf(item, "<guid>2</guid>", "b", "http://example.com/")+
			fmt.Sprintf(item, "<guid>3</guid>", "c", "http://example.com/"))
		for _, e := range entries(t, 3) {
			if !e.Read {
				t.Errorf("%q is not read", e.Title)
			}
		}
	}
}

func TestInitDBFails(t *testing.T) {
	oldConfig := *config.Config
	defer func() { *config.Config = oldConfig }()
	config.Config.DBFile = t.TempDir() // A directory
	if err := InitDB(); err == nil {
		t.Error("expected an error")
	}
	CloseDB()
}

// A link is not mistaken for a GUID
func TestLinkEqualsGUID(t *testing.T) {
	const a = `<item><title>a</title><guid>http://example.com/a</guid><link>http://example.com/other</link></item>`
	for name, b := range map[string]string{
		"with GUID":    `<item><title>b</title><guid>b</guid><link>http://example.com/a</link></item>`,
		"without GUID": `<item><title>b</title><link>http://example.com/a</link></item>`,
	} {
		// The item with the GUID may still be in the feed, or not
		for _, second := range []string{a + b, b} {
			t.Run(name, func(t *testing.T) {
				setup(t)
				addItems(t, a)
				if err := MarkRead(int(entries(t, 1)[0].ID)); err != nil {
					t.Fatal(err)
				}
				for i := 0; i < 2; i++ {
					addItems(t, second)
					for _, e := range entries(t, 2) {
						if e.Read != (e.Title == "a") {
							t.Errorf("wrong entry: %+v", *e)
						}
					}
				}
			})
		}
	}
}

// Items without a GUID are kept apart when the number of items sharing their link changes
func TestLinkCountChanges(t *testing.T) {
	item := func(title string) string {
		return "<item><title>" + title + "</title><link>http://example.com/</link></item>"
	}
	setup(t)
	for i, step := range []struct {
		items string
		want  int
	}{
		{item("v1"), 1},
		{item("v2") + item("v1"), 2},
		{item("v2"), 2},
		{item("v3"), 3},
		{item("v4") + item("v3"), 4},
	} {
		addItems(t, step.items)
		titles := map[string]bool{}
		for _, e := range entries(t, step.want) {
			titles[e.Title] = true
		}
		if len(titles) != step.want {
			t.Errorf("step %d: titles are %v", i, titles)
		}
	}
}

// An item with a link of its own stays the same entry when it changes
func TestRetitled(t *testing.T) {
	setup(t)
	addItems(t, `<item><title>old</title><link>http://example.com/a</link></item>`)
	id := entries(t, 1)[0].ID
	addItems(t, `<item><title>new</title><link>http://example.com/a</link></item>`)
	if e := entries(t, 1)[0]; e.ID != id || e.Title != "new" {
		t.Errorf("got %+v", *e)
	}
}

// Older versions stored the link or a hash as the GUID of items without one
func TestUpgradeFromLinkGUIDs(t *testing.T) {
	const link = "http://example.com/a"
	item := func(title string) string {
		return "<item><title>" + title + "</title><link>" + link + "</link></item>"
	}
	hash := func(title string) string {
		return getHash(&gofeed.Item{Title: title, Link: link})
	}
	for name, test := range map[string]struct {
		guids  map[string]string // title to stored GUID
		items  string
		unread []string
	}{
		"unchanged":     {map[string]string{"v1": link}, item("v1"), nil},
		"retitled":      {map[string]string{"v1": link}, item("v2"), nil},
		"now shared":    {map[string]string{"v1": link}, item("v2") + item("v1"), []string{"v2"}},
		"now unique":    {map[string]string{"v1": hash("v1"), "v2": hash("v2")}, item("v2"), nil},
		"other is left": {map[string]string{"v1": hash("v1"), "v2": hash("v2")}, item("v3"), []string{"v3"}},
	} {
		t.Run(name, func(t *testing.T) {
			setup(t)
			addItems(t, "")
			for title, guid := range test.guids {
				_, err := conn.Exec("INSERT INTO entries (feed_id, guid, url, title, date_published, read) VALUES (1, ?, ?, ?, '2026-01-01T00:00:00Z', 1)",
					guid, link, title)
				if err != nil {
					t.Fatal(err)
				}
			}
			addItems(t, test.items)

			want := len(test.guids) + len(test.unread)
			var unread []string
			for _, e := range entries(t, want) {
				if !e.Read {
					unread = append(unread, e.Title)
				}
			}
			if fmt.Sprint(unread) != fmt.Sprint(test.unread) {
				t.Errorf("unread entries are %v, want %v", unread, test.unread)
			}
		})
	}
}

// Another connection writing delays a sync rather than failing it
func TestSyncWhileWriting(t *testing.T) {
	setup(t)
	addItems(t, `<item><title>a</title><guid>1</guid></item>`)

	other, err := sql.Open("sqlite3", config.Config.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	tx, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec("UPDATE entries SET read = 1"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error)
	go func() {
		time.Sleep(200 * time.Millisecond)
		done <- tx.Commit()
	}()

	addItems(t, `<item><title>b</title><guid>2</guid></item>`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	entries(t, 2)
}

func TestRelativeAndPermalinks(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/feed", http.RedirectHandler("/blog/atom.xml", http.StatusMovedPermanently))
	mux.HandleFunc("/blog/atom.xml", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<feed xmlns="http://www.w3.org/2005/Atom"><title>t</title>
			<entry><title>relative</title><id>1</id><link href="posts/1"/></entry>
			<entry><title>rooted</title><id>2</id><link href="/posts/2"/></entry></feed>`)
	})
	mux.HandleFunc("/rss", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, rss(`<item><title>permalink</title><guid>http://example.com/p</guid></item>
			<item><title>explicit</title><guid isPermaLink="true">https://example.com/q</guid></item>
			<item><title>not a permalink</title><guid isPermaLink="false">http://example.com/id</guid></item>
			<item><title>not a URL</title><guid>123</guid></item>
			<item><title>both</title><guid>http://example.com/g</guid><link>http://example.com/l</link></item>`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	setup(t, server.URL+"/feed", server.URL+"/rss")
	if err := Sync(); err != nil {
		t.Fatal(err)
	}

	got := map[string]string{}
	for _, f := range GetFeeds() {
		for _, e := range f.Entries {
			got[e.Title] = e.URL
		}
	}
	for title, want := range map[string]string{
		"relative":        server.URL + "/blog/posts/1",
		"rooted":          server.URL + "/posts/2",
		"permalink":       "http://example.com/p",
		"explicit":        "https://example.com/q",
		"not a permalink": "",
		"not a URL":       "",
		"both":            "http://example.com/l",
	} {
		if got[title] != want {
			t.Errorf("URL of %q is %q, want %q", title, got[title], want)
		}
	}
}

// Resolving a link does not make an entry stored by an older version a new one
func TestUpgradeRelativeLink(t *testing.T) {
	setup(t)
	addItems(t, "")
	_, err := conn.Exec("INSERT INTO entries (feed_id, guid, url, title, date_published) VALUES (1, '/a', '/a', 'a', '')")
	if err != nil {
		t.Fatal(err)
	}
	addItems(t, `<item><title>a</title><link>/a</link></item>`)
	if e := entries(t, 1)[0]; e.URL != "http://example.com/a" {
		t.Errorf("URL = %q", e.URL)
	}
}

// Upgrading makes the next sync fetch feeds in full, once
func TestUpgradeClearsValidators(t *testing.T) {
	setup(t)
	if err := AddFeed(&gofeed.Feed{Link: testURL}, `"1"`, "then"); err != nil {
		t.Fatal(err)
	}
	reopen := func(want string) {
		CloseDB()
		if err := InitDB(); err != nil {
			t.Fatal("InitDB:", err)
		}
		if etag, _ := getValidators(testURL); etag != want {
			t.Errorf("ETag = %q, want %q", etag, want)
		}
	}
	reopen(`"1"`)
	// As in the previous version
	if _, err := conn.Exec("DROP INDEX entries_hash; ALTER TABLE entries DROP COLUMN hash"); err != nil {
		t.Fatal(err)
	}
	reopen("")
}
