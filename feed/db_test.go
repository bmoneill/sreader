package feed

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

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
