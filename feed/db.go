package feed

import (
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"net/url"
	"sort"
	"time"

	"github.com/bmoneill/sreader/config"
	_ "github.com/mattn/go-sqlite3"
	"github.com/mmcdole/gofeed"
)

type Entry struct {
	ID            int64
	URL           string
	Title         string
	Description   string
	Content       string
	DatePublished string
	Read          bool
}

type Feed struct {
	ID          int64
	URL         string
	Title       string
	Description string
	Entries     []*Entry
}

var conn *sql.DB

// Adds an entry to the database, or updates it if it already exists.
// hash is the value returned by getHash. url is the link to store, which can differ from the
// link in the item, as that can be relative or missing. uniqueLink is whether no other item in
// the feed has the same link. guids are the GUIDs of all items in the feed. now is the date
// given to new entries without one.
func AddEntry(tx *sql.Tx, feedID int64, item *gofeed.Item, hash, url string, uniqueLink bool, guids map[string]bool, now time.Time) error {
	published := item.PublishedParsed
	if published == nil {
		published = item.UpdatedParsed
	}
	date, oldDate := "", ""
	if published != nil {
		date = published.UTC().Format(time.RFC3339Nano)
		oldDate = published.Format(time.RFC822)
	}

	id, err := findEntry(tx, feedID, item, hash, url, date, oldDate, uniqueLink, guids)
	if err == sql.ErrNoRows {
		// Entries without a date are dated by when they were first seen
		if date == "" {
			date = now.UTC().Format(time.RFC3339Nano)
		}
		_, err = tx.Exec("INSERT INTO entries (feed_id, guid, hash, url, title, description, content, date_published) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
			feedID, item.GUID, hash, url, item.Title, item.Description, item.Content, date)
		return err
	}
	if err != nil {
		return err
	}

	// Keep the stored date if the item has none
	_, err = tx.Exec(`UPDATE entries SET guid = ?, hash = ?, url = ?, title = ?, description = ?, content = ?,
		date_published = COALESCE(NULLIF(?, ''), date_published) WHERE id = ?`,
		item.GUID, hash, url, item.Title, item.Description, item.Content, date, id)
	return err
}

// Called by AddEntry. Find the stored entry for an item, or return sql.ErrNoRows if it is new.
// GUIDs and hashes are stored separately, so that a link cannot be mistaken for a GUID.
// Entries stored by older versions have no hash. Their guid column is empty, or holds the
// GUID, or for items without one their link or hash.
func findEntry(tx *sql.Tx, feedID int64, item *gofeed.Item, hash, url, date, oldDate string, uniqueLink bool, guids map[string]bool) (id int64, err error) {
	if item.GUID != "" {
		err = tx.QueryRow("SELECT id FROM entries WHERE feed_id = ? AND guid = ? AND guid != ''",
			feedID, item.GUID).Scan(&id)
		if err != sql.ErrNoRows {
			return id, err
		}
	}

	// Get the IDs of the matching entries which do not belong to another item by GUID
	find := func(condition string, args ...any) (ids []int64, err error) {
		rows, err := tx.Query("SELECT id, guid FROM entries WHERE feed_id = ? AND "+condition+" ORDER BY id DESC",
			append([]any{feedID}, args...)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		for rows.Next() {
			var id int64
			var guid string
			if err = rows.Scan(&id, &guid); err != nil {
				return nil, err
			}
			if !guids[guid] {
				ids = append(ids, id)
			}
		}
		return ids, rows.Err()
	}

	// The link in the item is what older versions stored
	links := []any{item.Link, url}
	// Entries which can have been stored without a GUID
	const noGUID = "(guid = '' OR (hash = '' AND guid = url))"

	queries := []struct {
		condition string
		args      []any
	}{
		// The same item. An item with a GUID cannot be one with a different GUID.
		{"hash = ? AND (guid = '' OR ? = '')", []any{hash, item.GUID}},
		// The rest are for entries stored by older versions
		{"hash = '' AND guid = ? AND guid != ''", []any{hash}},
		{"url IN (?, ?) AND hash = '' AND guid = '' AND date_published = ?", append(links, oldDate)},
		// The link was unique, but is now shared
		{`url IN (?, ?) AND hash = '' AND guid = url AND title = ? AND (title != '' OR description = ?)
			AND (? = '' OR date_published = ?)`, append(links, item.Title, item.Description, date, date)},
	}
	for _, query := range queries {
		ids, err := find(query.condition, query.args...)
		if err != nil {
			return 0, err
		}
		if len(ids) > 0 {
			return ids[0], nil
		}
	}

	// An item which was changed, if its link identifies it
	if uniqueLink {
		ids, err := find("url IN (?, ?) AND "+noGUID, links...)
		if err != nil {
			return 0, err
		}
		if len(ids) == 1 {
			return ids[0], nil
		}
	}
	return 0, sql.ErrNoRows
}

// Adds a feed to the database.
// If the feed already exists, it updates the feed and its entries, and adds any new entries.
// If the feed does not exist, it inserts a new feed and its entries.
// The validators are stored along with the entries, so if anything fails the next sync fetches
// the whole feed again.
func AddFeed(feed *gofeed.Feed, etag, lastModified string) error {
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Check if the feed already exists
	var id int64
	err = tx.QueryRow("SELECT id FROM feeds WHERE url = ?", feed.Link).Scan(&id)
	if err == sql.ErrNoRows {
		// Insert new feed into the database
		log.Println("Adding new feed to DB:", feed.Link)
		res, err := tx.Exec("INSERT INTO feeds (url, title, description, etag, last_modified) VALUES (?, ?, ?, ?, ?)",
			feed.Link, feed.Title, feed.Description, etag, lastModified)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		log.Println("Feed already exists in DB, updating:", feed.Link)
		_, err = tx.Exec(`UPDATE feeds SET title = ?, description = ?, etag = ?, last_modified = ?,
			last_updated = CURRENT_TIMESTAMP WHERE id = ?`,
			feed.Title, feed.Description, etag, lastModified, id)
		if err != nil {
			return err
		}
	}

	links := map[string]int{}
	guids := map[string]bool{}
	for _, item := range feed.Items {
		links[item.Link]++
		if item.GUID != "" {
			guids[item.GUID] = true
		}
	}

	// Add entries. Those without a date get the same one, so that they stay in feed order.
	now := time.Now()
	seenGUIDs, seenHashes := map[string]bool{}, map[string]bool{}
	for _, item := range feed.Items {
		hash := getHash(item)
		seen, key := seenGUIDs, item.GUID
		if key == "" {
			seen, key = seenHashes, hash
		}
		if seen[key] {
			continue // Same item listed twice
		}
		seen[key] = true

		uniqueLink := item.Link != "" && links[item.Link] == 1
		if err = AddEntry(tx, id, item, hash, getURL(feed, item), uniqueLink, guids, now); err != nil {
			return err
		}
	}

	if err = tx.Commit(); err != nil {
		return err
	}
	log.Println(feed.Title, "added/updated successfully,", len(feed.Items), "entries.")
	return nil
}

// Get a hash that identifies an item within its feed. Older versions stored it as the GUID of
// some items, so the input must not change.
func getHash(item *gofeed.Item) string {
	s := item.Link + "\n" + item.Title + "\n" + item.Published
	if item.Title == "" {
		s += "\n" + item.Description + "\n" + item.Content
	}
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Get the URL to open for an item. This is its link, or else its permalink, resolved against
// the URL the feed was fetched from.
func getURL(feed *gofeed.Feed, item *gofeed.Item) string {
	link := item.Link
	if link == "" {
		link = item.Custom[permalinkKey]
	}
	ref, err := url.Parse(link)
	if link == "" || err != nil || ref.IsAbs() {
		return link
	}

	base := feed.FeedLink
	if base == "" {
		base = feed.Link
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return link
	}
	return baseURL.ResolveReference(ref).String()
}

func CloseDB() {
	if conn != nil {
		conn.Close()
	}
	log.Println("Closed DB connection.")
}

// Get all entries for feed with feedID
func GetEntries(feedID int) []*Entry {
	// Retrieve entries for a specific feed
	rows, err := conn.Query("SELECT id, url, title, description, date_published, read, content FROM entries WHERE feed_id = ? ORDER BY id", feedID)
	if err != nil {
		log.Println("Error querying entries:", err.Error())
		return nil
	}
	defer rows.Close()

	var entries []*Entry
	dates := map[*Entry]time.Time{}

	// Scan rows into Entry structs
	for rows.Next() {
		var (
			id            int
			url           string
			title         string
			description   string
			content       string
			datePublished string
			read          int
		)

		err := rows.Scan(&id, &url, &title, &description, &datePublished, &read, &content)
		if err != nil {
			log.Println("Error scanning entry:", err.Error())
			return nil
		}

		// Entries stored by older versions can contain control characters
		entry := &Entry{
			ID:            int64(id),
			URL:           removeControl(url),
			Title:         stripControl(title),
			Description:   stripControl(description),
			Content:       stripControl(content),
			DatePublished: datePublished,
			Read:          read == 1,
		}
		if date, err := parseDate(datePublished); err == nil {
			entry.DatePublished = date.Format(time.RFC822)
			dates[entry] = date
		}
		entries = append(entries, entry)
	}

	// Newest first, and in feed order if the dates are equal
	sort.SliceStable(entries, func(i, j int) bool {
		return dates[entries[i]].After(dates[entries[j]])
	})
	return entries
}

// Parse a date from the database. Older versions stored dates in RFC822 format.
func parseDate(date string) (t time.Time, err error) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC822, time.RFC822Z} {
		if t, err = time.Parse(layout, date); err == nil {
			break
		}
	}
	return t, err
}

func GetFeedByURL(url string) *Feed {
	row := conn.QueryRow("SELECT id, url, title, description FROM feeds WHERE url = ?", url)
	var (
		id          int64
		dbURL       string
		title       string
		description string
	)
	err := row.Scan(&id, &dbURL, &title, &description)
	if err != nil {
		return nil
	}

	feed := &Feed{
		ID:          id,
		URL:         dbURL,
		Title:       stripControl(title),
		Description: stripControl(description),
		Entries:     GetEntries(int(id)),
	}
	return feed
}

// Get the ETag and Last-Modified headers stored for a feed. Both are empty if there are none.
func getValidators(url string) (string, string) {
	var etag, lastModified string
	err := conn.QueryRow("SELECT etag, last_modified FROM feeds WHERE url = ?", url).Scan(&etag, &lastModified)
	if err != nil && err != sql.ErrNoRows {
		log.Println("Error querying feed validators:", err.Error())
	}
	return etag, lastModified
}

// Retrieve all feeds, in the order of the URLs in the configuration
func GetFeeds() []*Feed {
	var feeds []*Feed
	for _, url := range config.Config.URLs {
		log.Println("Checking feed URL:", *url)
		if len(*url) > 0 {
			feed := GetFeedByURL(*url)
			if feed != nil {
				log.Println("Feed found in database:", *url)
				feeds = append(feeds, feed)
			} else {
				log.Println("Feed not found in database:", *url)
			}
		}
	}
	return feeds
}

// Initialize SQLite database connection and creates the necessary tables if they do not exist.
func InitDB() error {
	log.Println("Loading database...")
	// Initialize the SQLite database connection
	var err error
	// Transactions take the write lock when they begin, so that they wait for other writers.
	// Taking it later fails at once if another connection is writing.
	conn, err = sql.Open("sqlite3", config.Config.DBFile+"?_txlock=immediate")
	if err != nil {
		return err
	}

	// Create the tables if they do not exist
	_, err = conn.Exec(`CREATE TABLE IF NOT EXISTS feeds (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		url TEXT,
		title TEXT,
		description TEXT,
		last_updated DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)

	if err != nil {
		return fmt.Errorf("creating feeds table: %w", err)
	}

	_, err = conn.Exec(`CREATE TABLE IF NOT EXISTS entries (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		feed_id INTEGER,
		url TEXT,
		title TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL DEFAULT '',
		date_published TEXT NOT NULL DEFAULT '',
		read INTEGER DEFAULT 0,
		FOREIGN KEY(feed_id) REFERENCES feeds(id)
	)`)

	if err != nil {
		return fmt.Errorf("creating entries table: %w", err)
	}

	// Add columns missing from databases created by older versions
	added := map[string]bool{}
	for _, column := range [][2]string{{"feeds", "etag"}, {"feeds", "last_modified"}, {"entries", "guid"}, {"entries", "hash"}} {
		if added[column[1]], err = addColumn(column[0], column[1], "TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("adding column %s to %s table: %w", column[1], column[0], err)
		}
	}

	// Fetch every feed in full once, so that entries stored by older versions get hashes and
	// URLs which can be opened
	if added["hash"] {
		if _, err = conn.Exec("UPDATE feeds SET etag = '', last_modified = ''"); err != nil {
			return fmt.Errorf("clearing feed validators: %w", err)
		}
	}

	_, err = conn.Exec("CREATE UNIQUE INDEX IF NOT EXISTS entries_guid ON entries(feed_id, guid) WHERE guid != ''")
	if err != nil {
		return fmt.Errorf("creating entries index: %w", err)
	}

	for _, column := range []string{"url", "hash"} {
		_, err = conn.Exec("CREATE INDEX IF NOT EXISTS entries_" + column + " ON entries(feed_id, " + column + ")")
		if err != nil {
			return fmt.Errorf("creating entries index: %w", err)
		}
	}

	log.Println("Database loaded successfully.")
	return nil
}

// Called by InitDB. Add a column to a table if it does not exist, and return whether it was added.
func addColumn(table, column, definition string) (bool, error) {
	var exists bool
	err := conn.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name = ?)", table, column).Scan(&exists)
	if err == nil && !exists {
		_, err = conn.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + definition)
		return err == nil, err
	}
	return false, err
}

// Mark an entry as read
func MarkRead(entryID int) error {
	stmt, err := conn.Prepare("UPDATE entries SET read = 1 WHERE id = ?")
	if err != nil {
		return err
	}
	defer stmt.Close()

	_, err = stmt.Exec(entryID)
	return err
}
