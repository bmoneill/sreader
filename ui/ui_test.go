package ui

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bmoneill/sreader/config"
	"github.com/bmoneill/sreader/feed"
	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

// Runs the tests with a temporary database
func runTests(m *testing.M) int {
	dir, err := os.MkdirTemp("", "sreader-ui")
	if err != nil {
		log.Fatalln("Failed to create temporary directory:", err.Error())
	}
	defer os.RemoveAll(dir)

	log.SetOutput(io.Discard)
	config.Config.DBFile = filepath.Join(dir, "sreader.db")
	if err := feed.InitDB(); err != nil {
		log.Fatalln("Failed to load database:", err.Error())
	}
	defer feed.CloseDB()

	return m.Run()
}

// Restores the configuration when the test is done
func saveConfig(t *testing.T) {
	saved := *config.Config
	t.Cleanup(func() { *config.Config = saved })
}

// Creates feeds named feedNN with entries named entryNN-NN
func makeFeeds(nFeeds, nEntries int) []*feed.Feed {
	var feeds []*feed.Feed
	for i := 1; i <= nFeeds; i++ {
		f := &feed.Feed{
			ID:          int64(i),
			URL:         fmt.Sprintf("https://example.com/feed%02d", i),
			Title:       fmt.Sprintf("feed%02d", i),
			Description: "A feed",
		}
		for j := 1; j <= nEntries; j++ {
			f.Entries = append(f.Entries, &feed.Entry{
				ID:            int64(i*1000 + j),
				URL:           fmt.Sprintf("https://example.com/%02d/%02d", i, j),
				Title:         fmt.Sprintf("entry%02d-%02d", i, j),
				Description:   "<p>First line</p><p>Second line</p>",
				Content:       strings.Repeat("<p>Some content</p>", 50),
				DatePublished: "02 Jan 26 15:04 UTC",
			})
		}
		feeds = append(feeds, f)
	}
	return feeds
}

func newTestModel(feeds []*feed.Feed, width, height int) model {
	m := initModel(feeds)

	// Blinking would make every filter key take half a second
	m.feedList.FilterInput.Cursor.SetMode(cursor.CursorStatic)
	m.entryList.FilterInput.Cursor.SetMode(cursor.CursorStatic)
	return send(m, tea.WindowSizeMsg{Width: width, Height: height})
}

// Passes a message to the model, along with any filter matches it results in
func send(m model, msg tea.Msg) model {
	newModel, cmd := m.Update(msg)
	m = newModel.(model)
	if m.feedList.SettingFilter() || m.entryList.SettingFilter() {
		for _, result := range runCmd(cmd) {
			if matches, ok := result.(list.FilterMatchesMsg); ok {
				newModel, _ = m.Update(matches)
				m = newModel.(model)
			}
		}
	}
	return m
}

// Runs a command and returns the resulting messages
func runCmd(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		return []tea.Msg{msg}
	}
	var msgs []tea.Msg
	for _, c := range batch {
		msgs = append(msgs, runCmd(c)...)
	}
	return msgs
}

func keyMsg(key string) tea.KeyMsg {
	switch key {
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
}

func press(m model, keys ...string) model {
	for _, key := range keys {
		m = send(m, keyMsg(key))
	}
	return m
}

func pressTimes(m model, key string, n int) model {
	for i := 0; i < n; i++ {
		m = press(m, key)
	}
	return m
}

// Reports whether pressing a key quits
func quits(m model, key string) bool {
	_, cmd := m.Update(keyMsg(key))
	for _, msg := range runCmd(cmd) {
		if _, ok := msg.(tea.QuitMsg); ok {
			return true
		}
	}
	return false
}

func selectedTitle(l list.Model) string {
	item, ok := l.SelectedItem().(list.DefaultItem)
	if !ok {
		return ""
	}
	return strings.TrimLeft(item.Title(), "* ")
}

func expectSelected(t *testing.T, l list.Model, want string) {
	t.Helper()
	if got := selectedTitle(l); got != want {
		t.Errorf("selected %q, want %q", got, want)
	}
}

func expectView(t *testing.T, m model, want string) {
	t.Helper()
	if !strings.Contains(trimView(m), want) {
		t.Errorf("%q not in view:\n%s", want, trimView(m))
	}
}

// Returns the view without the padding on the right
func trimView(m model) string {
	lines := strings.Split(m.View(), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	return strings.Join(lines, "\n")
}

func TestNoFeeds(t *testing.T) {
	m := newTestModel(nil, 80, 24)
	m = press(m, "l", "l", "o", "v", "j", "k", "g", "G", "l")
	if m.view != feedListView {
		t.Errorf("view is %d, want the feed list", m.view)
	}
}

func TestFeedWithoutEntries(t *testing.T) {
	m := newTestModel(makeFeeds(1, 0), 80, 24)
	m = press(m, "l", "l", "o", "v", "j", "k", "g", "G", "l")
	if m.view != entryListView {
		t.Errorf("view is %d, want the entry list", m.view)
	}
	m = press(m, "h")
	expectSelected(t, m.feedList, "feed01")
}

func TestFilterMatchesNothing(t *testing.T) {
	feeds := makeFeeds(2, 3)
	m := newTestModel(feeds, 80, 24)
	m = press(m, "l", "/", "entry01-02", "enter")

	// The matching entry is gone after a sync
	synced := makeFeeds(2, 1)
	m = send(m, syncDoneMsg{feeds: synced})
	if n := len(m.entryList.VisibleItems()); n != 0 {
		t.Fatalf("%d entries match, want 0", n)
	}
	m = press(m, "l", "o", "v")
	if m.view != entryListView {
		t.Errorf("view is %d, want the entry list", m.view)
	}
}

func TestOpenOnLaterPage(t *testing.T) {
	m := newTestModel(makeFeeds(30, 30), 80, 24)
	m = pressTimes(m, "j", 21)
	expectSelected(t, m.feedList, "feed22")
	m = press(m, "l")
	expectSelected(t, m.entryList, "entry22-01")
	m = pressTimes(m, "j", 17)
	expectSelected(t, m.entryList, "entry22-18")
	m = press(m, "l")
	expectView(t, m, "Link: https://example.com/22/18")
}

func TestOpenFiltered(t *testing.T) {
	m := newTestModel(makeFeeds(30, 30), 80, 24)
	m = press(m, "/", "feed22", "enter", "l")
	expectSelected(t, m.entryList, "entry22-01")
	m = press(m, "/", "entry22-18", "enter", "l")
	expectView(t, m, "Link: https://example.com/22/18")

	// Both filters are kept when going back
	m = press(m, "h")
	expectSelected(t, m.entryList, "entry22-18")
	m = press(m, "h")
	expectSelected(t, m.feedList, "feed22")

	// Another feed does not use the filter of the previous one
	m = press(m, "esc", "g", "l")
	expectSelected(t, m.entryList, "entry01-01")
	if n := len(m.entryList.VisibleItems()); n != 30 {
		t.Errorf("%d entries visible, want 30", n)
	}
}

// Creates a script which writes its first argument to a file
func stubProgram(t *testing.T, dir, name string) (string, string) {
	t.Helper()
	script, out := filepath.Join(dir, name), filepath.Join(dir, name+".out")
	contents := "#!/bin/sh\necho \"$1\" > '" + out + ".tmp'\nmv '" + out + ".tmp' '" + out + "'\n"
	if err := os.WriteFile(script, []byte(contents), 0700); err != nil {
		t.Fatal(err)
	}
	return script, out
}

func expectOpened(t *testing.T, out, want string) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if got, err := os.ReadFile(out); err == nil {
			os.Remove(out)
			if strings.TrimSpace(string(got)) != want {
				t.Errorf("opened %q, want %q", strings.TrimSpace(string(got)), want)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("%q was not opened", want)
}

func TestOpenLinks(t *testing.T) {
	saveConfig(t)
	dir := t.TempDir()
	browser, browserOut := stubProgram(t, dir, "browser")
	player, playerOut := stubProgram(t, dir, "player")
	config.Config.Browser = browser
	config.Config.Player = player

	// The player is run as "setsid nohup player url", and setsid is Linux only
	setsid := "#!/bin/sh\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "setsid"), []byte(setsid), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	expectLinks := func(m model, want string) {
		t.Helper()
		for key, out := range map[string]string{"o": browserOut, "v": playerOut} {
			_, cmd := m.Update(keyMsg(key))
			if msgs := runCmd(cmd); len(msgs) != 1 || msgs[0] != nil {
				t.Errorf("%s: unexpected messages %v", key, msgs)
			}
			expectOpened(t, out, want)
		}
	}

	m := newTestModel(makeFeeds(30, 30), 80, 24)
	m = press(pressTimes(m, "j", 21), "l")
	m = pressTimes(m, "j", 17)
	expectLinks(m, "https://example.com/22/18")
	expectLinks(press(m, "l"), "https://example.com/22/18")

	m = press(m, "/", "entry22-07", "enter")
	expectLinks(m, "https://example.com/22/07")
	expectLinks(press(m, "l"), "https://example.com/22/07")
}

func TestSelectionKeptWhenGoingBack(t *testing.T) {
	m := newTestModel(makeFeeds(30, 30), 80, 24)
	m = press(pressTimes(m, "j", 21), "l")
	m = press(pressTimes(m, "j", 17), "l", "h")
	expectSelected(t, m.entryList, "entry22-18")
	m = press(m, "h")
	expectSelected(t, m.feedList, "feed22")
}

// Returns feeds in reverse order, with a new feed and new entries on top
func reorderedFeeds(nFeeds, nEntries int) []*feed.Feed {
	feeds := []*feed.Feed{{ID: 99, Title: "new feed"}}
	old := makeFeeds(nFeeds, nEntries)
	for i := len(old) - 1; i >= 0; i-- {
		f := old[i]
		entries := []*feed.Entry{{ID: f.ID*1000 + 999, Title: "new entry"}}
		for j := len(f.Entries) - 1; j >= 0; j-- {
			entries = append(entries, f.Entries[j])
		}
		f.Entries = entries
		feeds = append(feeds, f)
	}
	return feeds
}

func TestSelectionKeptOnSync(t *testing.T) {
	m := newTestModel(makeFeeds(30, 30), 80, 24)
	m = pressTimes(m, "j", 21)
	expectSelected(t, send(m, syncDoneMsg{feeds: reorderedFeeds(30, 30)}).feedList, "feed22")

	// Entry list
	m = pressTimes(press(m, "l"), "j", 17)
	synced := send(m, syncDoneMsg{feeds: reorderedFeeds(30, 30)})
	expectSelected(t, synced.entryList, "entry22-18")
	expectView(t, synced, "entry22-18")
	expectView(t, press(synced, "l"), "Link: https://example.com/22/18")
	expectSelected(t, press(synced, "h").feedList, "feed22")

	// Entry view
	m = pressTimes(press(m, "l"), "j", 3)
	before := trimView(m)
	synced = send(m, syncDoneMsg{feeds: reorderedFeeds(30, 30)})
	after := trimView(synced)
	if body(before) != body(after) {
		t.Errorf("entry view changed from:\n%s\nto:\n%s", before, after)
	}
	synced = press(synced, "h")
	expectSelected(t, synced.entryList, "entry22-18")
	expectSelected(t, press(synced, "h").feedList, "feed22")
}

// Returns a view without its first line, which has the sync status
func body(view string) string {
	_, rest, _ := strings.Cut(view, "\n")
	return rest
}

func TestSelectionKeptOnSyncWithFilter(t *testing.T) {
	m := newTestModel(makeFeeds(30, 30), 80, 24)
	m = press(m, "/", "feed2", "enter")
	m = pressTimes(m, "j", 8)
	selected := selectedTitle(m.feedList)
	m = send(m, syncDoneMsg{feeds: reorderedFeeds(30, 30)})
	expectSelected(t, m.feedList, selected)
	expectView(t, m, selected)

	m = press(m, "l", "/", "-2", "enter")
	m = pressTimes(m, "j", 8)
	selected = selectedTitle(m.entryList)
	visible := len(m.entryList.VisibleItems())
	m = send(m, syncDoneMsg{feeds: makeFeeds(30, 30)})
	expectSelected(t, m.entryList, selected)
	expectView(t, m, selected)
	if n := len(m.entryList.VisibleItems()); n != visible {
		t.Errorf("%d entries match after sync, want %d", n, visible)
	}

	// All pages can still be reached
	m = press(m, "G")
	items := m.entryList.VisibleItems()
	expectSelected(t, m.entryList, strings.TrimLeft(items[len(items)-1].(list.DefaultItem).Title(), "* "))
}

func TestSyncWhileFiltering(t *testing.T) {
	m := newTestModel(makeFeeds(30, 3), 80, 24)
	m = press(m, "/", "feed22")
	m = send(m, syncDoneMsg{feeds: reorderedFeeds(30, 3)})
	m = press(m, "enter")
	expectSelected(t, m.feedList, "feed22")
}

func TestSyncRemovesSelected(t *testing.T) {
	// The open entry is removed
	m := newTestModel(makeFeeds(3, 3), 80, 24)
	m = press(m, "j", "l", "j", "j", "l")
	m = send(m, syncDoneMsg{feeds: makeFeeds(3, 2)})
	expectView(t, m, "Link: https://example.com/02/03")
	m = press(m, "h")
	expectSelected(t, m.entryList, "entry02-02")

	// The open feed is removed
	removed := makeFeeds(3, 3)
	removed = append(removed[:1], removed[2])
	m = send(m, syncDoneMsg{feeds: removed})
	expectSelected(t, m.entryList, "entry02-02")
	m = press(m, "l")
	expectView(t, m, "Link: https://example.com/02/02")
	m = press(m, "h", "h")
	expectSelected(t, m.feedList, "feed03")

	// Everything is removed
	m = send(m, syncDoneMsg{})
	m = press(m, "l", "l", "o", "v")
	if m.view != feedListView {
		t.Errorf("view is %d, want the feed list", m.view)
	}
}

func TestViewHeight(t *testing.T) {
	failed := syncDoneMsg{feeds: makeFeeds(10, 10), err: errors.New(strings.Repeat("some error ", 60))}
	multiline := makeFeeds(10, 10)
	for _, f := range multiline {
		f.Title += "\nsecond\nthird"
		for _, e := range f.Entries {
			e.Title += "\nsecond\nthird"
		}
	}

	models := map[string]func(w, h int) model{
		"no feeds":       func(w, h int) model { return newTestModel(nil, w, h) },
		"one feed":       func(w, h int) model { return newTestModel(makeFeeds(1, 1), w, h) },
		"feed list":      func(w, h int) model { return newTestModel(makeFeeds(10, 10), w, h) },
		"many feeds":     func(w, h int) model { return newTestModel(makeFeeds(300, 1), w, h) },
		"entry list":     func(w, h int) model { return press(newTestModel(makeFeeds(10, 10), w, h), "l") },
		"no entries":     func(w, h int) model { return press(newTestModel(makeFeeds(1, 0), w, h), "l") },
		"entry view":     func(w, h int) model { return press(newTestModel(makeFeeds(10, 10), w, h), "l", "l") },
		"filtering":      func(w, h int) model { return press(newTestModel(makeFeeds(10, 10), w, h), "/") },
		"sync failed":    func(w, h int) model { return send(newTestModel(makeFeeds(10, 10), w, h), failed) },
		"multiline":      func(w, h int) model { return newTestModel(multiline, w, h) },
		"multiline list": func(w, h int) model { return press(newTestModel(multiline, w, h), "l") },
		"resized": func(w, h int) model {
			m := press(newTestModel(makeFeeds(10, 10), 200, 60), "l")
			return send(m, tea.WindowSizeMsg{Width: w, Height: h})
		},
	}

	for name, newModel := range models {
		for _, width := range []int{1, 20, 40, 80, 120, 700} {
			for _, height := range []int{1, 3, 5, 10, 24, 50} {
				view := newModel(width, height).View()
				if n := lipgloss.Height(view); n > height {
					t.Errorf("%s: %d lines in a %dx%d window", name, n, width, height)
				}
				// The background covers the full width
				for _, line := range strings.Split(view, "\n") {
					if w := lipgloss.Width(line); w != 500 {
						t.Errorf("%s: line is %d wide in a %dx%d window", name, w, width, height)
						break
					}
				}
			}
		}
	}
}

func TestViewContents(t *testing.T) {
	for _, width := range []int{40, 80, 120} {
		m := newTestModel(makeFeeds(30, 30), width, 24)
		for _, key := range []string{"", "l", "l"} {
			if key != "" {
				m = press(m, key)
			}
			lines := strings.Split(trimView(m), "\n")
			if !strings.HasPrefix(lines[0], strings.TrimSpace(titlestr)) {
				t.Errorf("first line is %q at width %d", lines[0], width)
			}
			if last := lines[len(lines)-1]; !strings.HasSuffix(last, "play") {
				t.Errorf("last line is %q at width %d", last, width)
			}
			for _, line := range lines {
				if lipgloss.Width(line) > width {
					t.Errorf("line %q is wider than %d", line, width)
				}
			}
		}
	}
}

func TestSelectedIsVisible(t *testing.T) {
	m := newTestModel(makeFeeds(30, 30), 40, 24)
	for i := 1; i <= 30; i++ {
		expectView(t, m, fmt.Sprintf("feed%02d", i))
		m = press(m, "j")
	}
}

func TestFilteredTitlesOnOneLine(t *testing.T) {
	m := press(newTestModel(makeFeeds(30, 30), 80, 24), "/", "ee2")
	expectView(t, m, "\nfeed21\nA feed\n")
	m = press(m, "enter")
	expectView(t, m, "\nfeed21\nA feed\n")
}

func TestQuitKeys(t *testing.T) {
	saveConfig(t)
	m := newTestModel(makeFeeds(3, 3), 80, 24)
	models := map[string]model{
		"feed list":        m,
		"entry list":       press(m, "l"),
		"entry view":       press(m, "l", "l"),
		"filtering feeds":  press(m, "/", "feed"),
		"filtered feeds":   press(m, "/", "feed", "enter"),
		"filtering entry":  press(m, "l", "/", "entry"),
		"filtered entries": press(m, "l", "/", "entry", "enter"),
	}

	for name, m := range models {
		filtering := strings.HasPrefix(name, "filtering")
		config.Config.QuitKey = "q"
		if !quits(m, "ctrl+c") {
			t.Errorf("ctrl+c does not quit from %s", name)
		}
		if quits(m, "q") == filtering {
			t.Errorf("q: wrong behaviour in %s", name)
		}

		config.Config.QuitKey = "x"
		for _, key := range []string{"q", "esc"} {
			if quits(m, key) {
				t.Errorf("%s quits from %s when rebound", key, name)
			}
		}
		if quits(m, "x") == filtering {
			t.Errorf("x: wrong behaviour in %s", name)
		}
		if !quits(m, "ctrl+c") {
			t.Errorf("ctrl+c does not quit from %s when q is rebound", name)
		}
	}
}

func TestEscClearsFilter(t *testing.T) {
	saveConfig(t)
	for _, quitKey := range []string{"q", "x", "esc"} {
		config.Config.QuitKey = quitKey
		for _, keys := range [][]string{{"/", "feed02"}, {"/", "feed02", "enter"}} {
			m := press(newTestModel(makeFeeds(3, 3), 80, 24), keys...)
			if quits(m, "esc") {
				t.Errorf("esc quits after %q with QuitKey %s", keys, quitKey)
			}
			m = press(m, "esc")
			if m.feedList.FilterState() != list.Unfiltered || len(m.feedList.VisibleItems()) != 3 {
				t.Errorf("esc does not clear the filter after %q with QuitKey %s", keys, quitKey)
			}
			if quits(m, "esc") != (quitKey == "esc") {
				t.Errorf("esc: wrong behaviour without a filter with QuitKey %s", quitKey)
			}
		}
	}
}

func TestEscAsLeftKey(t *testing.T) {
	saveConfig(t)
	config.Config.LeftKey = "esc"
	m := press(newTestModel(makeFeeds(3, 3), 80, 24), "l", "/", "02", "enter", "l", "esc")
	if m.view != entryListView || !m.entryList.IsFiltered() {
		t.Error("esc does not go back to the filtered entry list")
	}
	m = press(m, "esc")
	if m.view != entryListView || m.entryList.IsFiltered() {
		t.Error("esc does not clear the filter")
	}
	m = press(m, "esc")
	if m.view != feedListView {
		t.Error("esc does not go back to the feed list")
	}
}

// Opens a separate connection to the database
func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", config.Config.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// Adds a feed with one entry to the database
func addTestFeed(t *testing.T) {
	t.Helper()
	db := openDB(t)
	url := "https://example.com/stored"
	res, err := db.Exec("INSERT INTO feeds (url, title, description) VALUES (?, 'stored feed', '')", url)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	_, err = db.Exec("INSERT INTO entries (feed_id, url, title, date_published) VALUES (?, ?, 'stored entry', '02 Jan 26 15:04 UTC')", id, url+"/1")
	if err != nil {
		t.Fatal(err)
	}
	config.Config.URLs = []*string{&url}
}

func TestReadState(t *testing.T) {
	saveConfig(t)
	addTestFeed(t)

	m := newTestModel(feed.GetFeeds(), 80, 24)
	m = press(m, "l")
	expectView(t, m, "* stored entry")
	stale := feed.GetFeeds()

	m = press(m, "l")
	if !feed.GetFeeds()[0].Entries[0].Read {
		t.Error("entry is not marked as read in the database")
	}
	m = press(m, "h")
	expectView(t, m, "stored entry")
	if strings.Contains(m.View(), "* stored entry") {
		t.Error("entry is still shown as unread")
	}

	// The entry was opened after the sync read it from the database
	m = send(m, syncDoneMsg{feeds: stale})
	if strings.Contains(m.View(), "* stored entry") {
		t.Error("entry is shown as unread after a sync")
	}
}

func TestMarkReadFails(t *testing.T) {
	m := newTestModel(makeFeeds(1, 1), 80, 24)
	db := openDB(t)
	if _, err := db.Exec("ALTER TABLE entries RENAME TO renamed"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("ALTER TABLE renamed RENAME TO entries")

	var logged strings.Builder
	log.SetOutput(&logged)
	defer log.SetOutput(io.Discard)

	m = press(m, "l", "l")
	expectView(t, m, "Link: https://example.com/01/01")
	if logged.Len() == 0 {
		t.Error("the error was not logged")
	}
}

func TestFilterIgnoresUnreadMark(t *testing.T) {
	feeds := makeFeeds(1, 3)
	feeds[0].Entries[1].Read = true
	m := press(newTestModel(feeds, 80, 24), "l", "/", "entry")
	if n := len(m.entryList.VisibleItems()); n != 3 {
		t.Errorf("%d entries match, want 3", n)
	}

	// The matched characters are those of the title
	matches := m.entryList.MatchesForItem(0)
	title := m.entryList.VisibleItems()[0].(list.DefaultItem).Title()
	if len(matches) != 5 || title[matches[0]:matches[4]+1] != "entry" {
		t.Errorf("matched %v in %q, want \"entry\"", matches, title)
	}

	m = press(m, "esc", "/", "*")
	if n := len(m.entryList.VisibleItems()); n != 0 {
		t.Errorf("%d entries match the unread mark, want 0", n)
	}
}

func TestSyncStatus(t *testing.T) {
	m := newTestModel(makeFeeds(3, 3), 80, 24)

	newModel, cmd := m.Update(keyMsg("r"))
	if cmd == nil {
		t.Fatal("sync was not started")
	}
	m = newModel.(model)
	expectView(t, m, "sreader: syncing feeds...")

	// Ignored until the sync is done, in every view
	for _, m := range []model{m, press(m, "l"), press(m, "l", "l")} {
		expectView(t, m, "sreader: syncing feeds...")
		if _, cmd := m.Update(keyMsg("r")); cmd != nil {
			t.Error("a second sync was started")
		}
	}

	done := send(m, syncDoneMsg{feeds: makeFeeds(3, 3)})
	expectView(t, done, "sreader: sync completed")
	if _, cmd := done.Update(keyMsg("r")); cmd == nil {
		t.Error("sync was not started again")
	}

	m = send(m, syncDoneMsg{feeds: makeFeeds(3, 3), err: errors.New("1 of 3 feeds failed")})
	expectView(t, m, "sreader: sync failed: 1 of 3 feeds failed")
	if _, cmd := m.Update(keyMsg("r")); cmd == nil {
		t.Error("sync was not started again after a failure")
	}
}

func TestSyncStatusIsOneLine(t *testing.T) {
	err := errors.New("bad\x1b]0;PWNED\x07 feed\r\nhttps://ex\u00e4mple.com/\u009b31m\tx " + strings.Repeat("y", 100))
	for _, width := range []int{1, 5, 12, 40, 80} {
		m := send(newTestModel(makeFeeds(3, 3), width, 24), syncDoneMsg{feeds: makeFeeds(3, 3), err: err})
		line, _, _ := strings.Cut(trimView(m), "\n")
		if len(line) > width {
			t.Errorf("status %q is wider than %d", line, width)
		}
		for _, r := range line {
			if r < ' ' || r > '~' {
				t.Errorf("status %q contains %q", line, r)
			}
		}
		if width == 80 && !strings.HasPrefix(line, "sreader: sync failed: bad]0;PWNED feed https://ex?mple.com/31m x y") {
			t.Errorf("unexpected status %q", line)
		}
	}
}

func TestOpenFails(t *testing.T) {
	saveConfig(t)
	config.Config.Browser = filepath.Join(t.TempDir(), "browser")
	if err := os.WriteFile(config.Config.Browser, []byte("#!/bin/sh\nexit 3\n"), 0700); err != nil {
		t.Fatal(err)
	}

	m := press(newTestModel(makeFeeds(1, 1), 80, 24), "l")
	_, cmd := m.Update(keyMsg("o"))
	msgs := runCmd(cmd)
	if len(msgs) != 1 {
		t.Fatalf("got messages %v", msgs)
	}
	m = send(m, msgs[0])
	expectView(t, m, "sreader: failed to open: browser: exit status 3")
}

func TestFilterKey(t *testing.T) {
	saveConfig(t)
	for _, key := range []string{"/", "f"} {
		config.Config.FilterKey = key
		m := press(newTestModel(makeFeeds(30, 3), 80, 24), key)
		if !m.filtering() {
			t.Fatalf("%s does not open the filter", key)
		}

		// All items are shown until something is typed
		expectView(t, m, "feed01")

		// The filter can start with the filter key
		for _, c := range key + "eed22" {
			m = press(m, string(c))
		}
		if got := m.feedList.FilterValue(); got != key+"eed22" || !m.filtering() {
			t.Errorf("filter is %q, want %q", got, key+"eed22")
		}
	}

	// The default key does nothing when rebound, neither does an empty one
	for _, key := range []string{"f", ""} {
		config.Config.FilterKey = key
		m := newTestModel(makeFeeds(30, 3), 80, 24)
		if m = press(m, "/"); m.filtering() {
			t.Errorf("/ opens the filter when FilterKey is %q", key)
		}
		press(m, "l", "l", key, "/")
	}
}

func TestSelectionKeptWhenClearingFilter(t *testing.T) {
	m := press(newTestModel(makeFeeds(30, 30), 80, 24), "/", "feed2", "enter")
	m = pressTimes(m, "j", 3)
	selected := selectedTitle(m.feedList)
	expectSelected(t, press(m, "esc").feedList, selected)

	m = pressTimes(press(m, "l"), "j", 17)
	expectSelected(t, press(m, "/", "esc").entryList, selectedTitle(m.entryList))
	expectView(t, press(m, "/"), selectedTitle(m.entryList))

	// Typing goes to the first match
	m = press(m, "/", "-2")
	expectView(t, m, selectedTitle(m.entryList))
	if m.entryList.Index() != 0 {
		t.Errorf("match %d is selected, want the first", m.entryList.Index())
	}
}

func TestKeysInOneMessage(t *testing.T) {
	m := newTestModel(makeFeeds(30, 30), 80, 24)
	m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("jjjljj")})
	expectSelected(t, m.feedList, "feed04")
	expectSelected(t, m.entryList, "entry04-03")

	m = press(send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("h/feed22")}), "enter")
	expectSelected(t, m.feedList, "feed22")

	// Pasted text is not a series of keys
	m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("lq"), Paste: true})
	if m.view != feedListView {
		t.Error("pasted text was handled as keys")
	}
}

func TestTextWrappedOnResize(t *testing.T) {
	feeds := makeFeeds(1, 1)
	feeds[0].Entries[0].Content = strings.Repeat("word ", 100) + "end"
	m := press(newTestModel(feeds, 120, 40), "l", "l")
	m = send(m, tea.WindowSizeMsg{Width: 40, Height: 40})
	expectView(t, m, "end")
	if n := strings.Count(m.View(), "word"); n != 100 {
		t.Errorf("%d words visible, want 100", n)
	}
}

// Markup in the text of an entry, such as in a code sample, is not HTML
func TestEscapedMarkup(t *testing.T) {
	for in, want := range map[string]string{
		"<p>Use <code>&lt;div&gt;</code> or &lt;b&gt; &amp;amp; a &lt; b</p>": "Use `<div>` or <b> &amp; a < b",
		"<code>&amp;lt;</code> is &lt;":                                       "`&lt;` is <",
		"snake_case &amp; *x*":                                                "snake_case & *x*",
		"&amp;#27;[31m":                                                       "&#27;[31m",
	} {
		if got := htmlTruncate(in, 80); got != want {
			t.Errorf("htmlTruncate(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWrap(t *testing.T) {
	for name, text := range map[string]string{
		"words":    strings.Repeat("word ", 50),
		"Japanese": strings.Repeat("日本語の文章です。", 20),
		"Chinese":  "see " + strings.Repeat("中文", 50),
		"URL":      "https://example.com/" + strings.Repeat("path/", 40),
		"emoji":    strings.Repeat("👩‍👩‍👧é", 40),
		"tabs":     "<pre>" + strings.Repeat("a\tb\t", 30) + "</pre>",
	} {
		for _, width := range []int{2, 7, 40, 41} {
			got := htmlTruncate(text, width)
			for _, line := range strings.Split(got, "\n") {
				if lipgloss.Width(line) > width {
					t.Errorf("%s: line is wider than %d: %q", name, width, line)
				}
			}
			// Nothing is lost but space
			all := htmlTruncate(text, 1<<20)
			squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
			if squash(got) != squash(all) {
				t.Errorf("%s: text changed at width %d: %q", name, width, got)
			}
		}
	}
}

// A long string without spaces, such as an inline image, must not freeze the UI
func TestWrapLongString(t *testing.T) {
	image := `<img src="data:image/png;base64,` + strings.Repeat("A", 200<<10) + `">`
	start := time.Now()
	htmlTruncate(image, 80)
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("wrapping took %v", d)
	}
}
