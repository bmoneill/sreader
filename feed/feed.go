package feed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/bmoneill/sreader/config"
	"github.com/mmcdole/gofeed"
	rssparser "github.com/mmcdole/gofeed/rss"
)

// Result of fetching a single feed
type syncResult struct {
	url          string
	etag         string
	lastModified string
	feed         *gofeed.Feed
	err          error
}

const maxConcurrentRequests = 16

// Key in gofeed.Item.Custom for the GUID of an RSS item, if it is a link
const permalinkKey = "permalink"

// Largest feed to accept, in bytes after decompression
var maxFeedSize int64 = 32 << 20

// The timeout covers the whole request, including reading the body
var client = &http.Client{Timeout: 30 * time.Second}

// Matches numeric character references (e.g. "&#27;")
var charRefRegex = regexp.MustCompile(`&#([0-9]+|[xX][0-9a-fA-F]+);?`)

// Translates RSS feeds like gofeed does, but also keeps GUIDs that are permalinks
type rssTranslator struct {
	gofeed.DefaultRSSTranslator
}

func (t *rssTranslator) Translate(source any) (*gofeed.Feed, error) {
	feed, err := t.DefaultRSSTranslator.Translate(source)
	if err != nil {
		return nil, err
	}

	// The items are translated one to one
	for i, item := range source.(*rssparser.Feed).Items {
		// GUIDs are permalinks unless stated otherwise
		if item.GUID == nil || strings.EqualFold(item.GUID.IsPermalink, "false") {
			continue
		}
		u, err := url.Parse(item.GUID.Value)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		if feed.Items[i].Custom == nil {
			feed.Items[i].Custom = map[string]string{}
		}
		feed.Items[i].Custom[permalinkKey] = removeControl(item.GUID.Value)
	}
	return feed, nil
}

// Open URL in web browser. Returns when the browser exits.
func OpenInBrowser(url string, browser string) error {
	return openURL(url, browser)
}

// Open URL in media player. Returns when the player exits.
func OpenInPlayer(url string, player string) error {
	return openURL(url, "setsid", "nohup", player)
}

// Run command with an HTTP(S) URL as its last argument and wait for it to exit.
// Feeds supply the URL, so anything else (e.g. a command line option) is refused.
func openURL(link string, command ...string) (err error) {
	defer func() {
		if err != nil {
			log.Println("Failed to open URL:", err.Error())
		}
	}()

	u, err := url.Parse(link)
	if err != nil {
		return err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("not an HTTP(S) URL: %q", link)
	}

	// setsid and nohup start even if the program they run does not exist
	if _, err = exec.LookPath(command[len(command)-1]); err != nil {
		return err
	}

	if err = exec.Command(command[0], append(command[1:], link)...).Run(); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(command[len(command)-1]), err)
	}
	return nil
}

// Sync feeds
// This function asynchronously GETs feeds, using the validators (ETag and Last-Modified)
// stored in the database to only grab/update feeds that were updated since the last sync.
// The new feed contents are then stored in the database.
// Feeds that fail are logged and skipped, and reported in the returned error.
func Sync() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var wg sync.WaitGroup
	var results []*syncResult
	slots := make(chan struct{}, maxConcurrentRequests)

	// Start workers
	log.Println("Getting feeds...")
	for _, url := range config.Config.URLs {
		if url == nil || len(strings.TrimSpace(*url)) < 1 {
			continue
		}

		res := &syncResult{url: *url}
		res.etag, res.lastModified = getValidators(*url)
		results = append(results, res)
		wg.Add(1)
		go syncWorker(ctx, res, slots, &wg)
	}

	wg.Wait()

	log.Println("Updating DB...")
	failed := 0
	for _, res := range results {
		if ctx.Err() != nil {
			log.Println("Sync cancelled.")
			return errors.New("sync cancelled")
		}

		if res.err == nil && res.feed != nil {
			res.err = AddFeed(res.feed, res.etag, res.lastModified)
		}
		if res.err != nil {
			log.Println("Failed to sync feed:", res.url, "Error:", res.err.Error())
			failed++
		}
	}
	log.Println("Done.")

	if failed > 0 {
		return fmt.Errorf("%d of %d feeds failed to sync, see log for details", failed, len(results))
	}
	return nil
}

// Unescape HTML entities and remove control characters
func formatHTMLString(s string) string {
	return stripControl(html.UnescapeString(s))
}

// Remove control characters other than newline and tab, so that feeds cannot send escape
// sequences to the terminal. The UI unescapes HTML when it renders an entry, so
// character references to control characters are replaced too.
func stripControl(s string) string {
	s = removeControl(s)
	return charRefRegex.ReplaceAllStringFunc(s, func(ref string) string {
		// html.UnescapeString ignores short references without a semicolon, such as "&#7",
		// unless more text follows them
		if removeControl(html.UnescapeString(strings.TrimSuffix(ref, ";")+";")) == "" {
			return " "
		}
		return ref
	})
}

// Remove literal control characters other than newline and tab
func removeControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
}

// Parse a feed downloaded from url
func loadRSSFeed(url string, body io.Reader) (feed *gofeed.Feed, err error) {
	// gofeed panics on some malformed JSON feeds
	defer func() {
		if r := recover(); r != nil {
			feed, err = nil, fmt.Errorf("failed to parse feed: %v", r)
		}
	}()

	parser := gofeed.NewParser()
	parser.RSSTranslator = &rssTranslator{}
	feed, err = parser.Parse(body)
	if err != nil {
		return nil, fmt.Errorf("failed to parse feed (possibly wrong URL or badly formatted XML?): %w", err)
	}

	// Unescape HTML entities in plain text and remove control characters
	feed.Description = formatHTMLString(feed.Description)
	feed.Title = formatHTMLString(feed.Title)

	// Set feed link to the URL used to fetch it
	feed.Link = url
	// Relative links are resolved against this
	feed.FeedLink = url

	for _, item := range feed.Items {
		item.Title = formatHTMLString(item.Title)
		// These are HTML, which the UI converts to text
		item.Description = stripControl(item.Description)
		item.Content = stripControl(item.Content)
		item.Link = removeControl(item.Link)
	}

	return feed, nil
}

// Single GET request worker. Stores the feed, or the error, in res.
// res.feed stays nil if the feed was not modified since the last sync.
// Each worker holds one of the slots during its request.
func syncWorker(ctx context.Context, res *syncResult, slots chan struct{}, wg *sync.WaitGroup) {
	defer wg.Done()
	slots <- struct{}{}
	defer func() { <-slots }()

	// Create request to fetch the feed
	req, err := http.NewRequestWithContext(ctx, "GET", res.url, nil)
	if err != nil {
		res.err = err
		return
	}

	// HTTP headers
	req.Header.Set("User-Agent", "sreader/1.0")
	if res.etag != "" {
		req.Header.Set("If-None-Match", res.etag)
	}
	if res.lastModified != "" {
		req.Header.Set("If-Modified-Since", res.lastModified)
	}

	// Do GET request
	resp, err := client.Do(req)
	if err != nil {
		res.err = err
		return
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		res.etag = resp.Header.Get("ETag")
		res.lastModified = resp.Header.Get("Last-Modified")
		body, err := io.ReadAll(http.MaxBytesReader(nil, resp.Body, maxFeedSize))
		if err != nil {
			res.err = err
			return
		}
		res.feed, res.err = loadRSSFeed(res.url, bytes.NewReader(body))
		if res.feed != nil {
			// The URL after any redirects
			res.feed.FeedLink = resp.Request.URL.String()
		}
	case http.StatusNotModified:
		log.Println("Feed not modified:", res.url)
	default:
		res.err = errors.New("unexpected response: " + resp.Status)
	}
}
