package feed

import (
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"log"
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
// guid is the value returned by getGUID. uniqueLink is whether no other item in the feed has
// the same link.
func AddEntry(tx *sql.Tx, feedID int64, item *gofeed.Item, guid string, uniqueLink bool) error {
	published := item.PublishedParsed
	if published == nil {
		published = item.UpdatedParsed
	}
	date, oldDate := "", ""
	if published != nil {
		date = published.UTC().Format(time.RFC3339Nano)
		oldDate = published.Format(time.RFC822)
	}

	// Check if the entry already exists
	var id int64
	err := tx.QueryRow("SELECT id FROM entries WHERE feed_id = ? AND guid = ? AND guid != ''", feedID, guid).Scan(&id)
	if err == sql.ErrNoRows {
		// Entries stored by older versions have no GUID and an RFC822 date
		err = tx.QueryRow(`SELECT id FROM entries
			WHERE feed_id = ? AND guid = '' AND url = ? AND (date_published = ? OR ?)
			ORDER BY date_published = ? DESC, id DESC LIMIT 1`,
			feedID, item.Link, oldDate, uniqueLink, oldDate).Scan(&id)
	}

	if err == sql.ErrNoRows {
		// Entries without a date are dated by when they were first seen
		if date == "" {
			date = time.Now().UTC().Format(time.RFC3339Nano)
		}
		_, err = tx.Exec("INSERT INTO entries (feed_id, guid, url, title, description, content, date_published) VALUES (?, ?, ?, ?, ?, ?, ?)",
			feedID, guid, item.Link, item.Title, item.Description, item.Content, date)
		return err
	}
	if err != nil {
		return err
	}

	// Keep the stored date if the item has none
	_, err = tx.Exec(`UPDATE entries SET guid = ?, url = ?, title = ?, description = ?, content = ?,
		date_published = COALESCE(NULLIF(?, ''), date_published) WHERE id = ?`,
		guid, item.Link, item.Title, item.Description, item.Content, date, id)
	return err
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
	for _, item := range feed.Items {
		links[item.Link]++
	}

	// Add entries
	seen := map[string]bool{}
	for _, item := range feed.Items {
		uniqueLink := item.Link != "" && links[item.Link] == 1
		guid := getGUID(item, uniqueLink)
		if seen[guid] {
			continue // Same item listed twice
		}
		seen[guid] = true

		if err = AddEntry(tx, id, item, guid, uniqueLink); err != nil {
			return err
		}
	}

	if err = tx.Commit(); err != nil {
		return err
	}
	log.Println(feed.Title, "added/updated successfully,", len(feed.Items), "entries.")
	return nil
}

// Get a string that identifies an item within its feed. This is its GUID if it has one, or its
// link if no other item has the same one, or else a hash of the item.
func getGUID(item *gofeed.Item, uniqueLink bool) string {
	if item.GUID != "" {
		return item.GUID
	}
	if uniqueLink {
		return item.Link
	}

	s := item.Link + "\n" + item.Title + "\n" + item.Published
	if item.Title == "" {
		s += "\n" + item.Description + "\n" + item.Content
	}
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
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
func InitDB() {
	log.Println("Loading database...")
	// Initialize the SQLite database connection
	var err error
	conn, err = sql.Open("sqlite3", config.Config.DBFile)
	if err != nil {
		log.Fatalln("Failed to load database.", err.Error())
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
		log.Fatalln("Error creating feeds table:", err.Error())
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
		log.Fatalln("Error creating entries table:", err.Error())
	}

	// Add columns missing from databases created by older versions
	addColumn("feeds", "etag", "TEXT NOT NULL DEFAULT ''")
	addColumn("feeds", "last_modified", "TEXT NOT NULL DEFAULT ''")
	addColumn("entries", "guid", "TEXT NOT NULL DEFAULT ''")

	_, err = conn.Exec("CREATE UNIQUE INDEX IF NOT EXISTS entries_guid ON entries(feed_id, guid) WHERE guid != ''")
	if err != nil {
		log.Fatalln("Error creating entries index:", err.Error())
	}

	log.Println("Database loaded successfully.")
}

// Called by InitDB. Add a column to a table if it does not exist.
func addColumn(table, column, definition string) {
	var exists bool
	err := conn.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name = ?)", table, column).Scan(&exists)
	if err == nil && !exists {
		_, err = conn.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + definition)
	}
	if err != nil {
		log.Fatalln("Error adding column", column, "to", table, "table:", err.Error())
	}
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
