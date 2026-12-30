package feed

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"unicode"

	"github.com/bmoneill/sreader/config"
	"github.com/mmcdole/gofeed"
)

// Matches numeric character references (e.g. "&#27;")
var charRefRegex = regexp.MustCompile(`&#([0-9]+|[xX][0-9a-fA-F]+);?`)

// Open URL in web browser
func OpenInBrowser(url string, browser string) error {
	return openURL(url, browser)
}

// Open URL in media player
func OpenInPlayer(url string, player string) error {
	return openURL(url, "setsid", "nohup", player)
}

// Run command with an HTTP(S) URL as its last argument, without waiting for it to exit.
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

	cmd := exec.Command(command[0], append(command[1:], link)...)
	if err = cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // Reap the process once it exits
	return nil
}

// Sync feeds
// This function asynchronously GETs feeds, using the last_updated field
// in the database to only grab/update feeds that were updated since the last sync.
// The new feed contents are then stored in the database.
func Sync() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup

	// Listen for OS signals to gracefully shut down
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	// Start workers
	log.Println("Getting feeds...")
	for i := range config.Config.URLs {
		url := config.Config.URLs[i]
		if url == nil || len(strings.TrimSpace(*url)) < 1 {
			continue
		}

		feed := GetFeedByURL(*url)
		wg.Add(1)
		if feed != nil {
			go syncWorker(*url, feed.LastUpdated, &wg, ctx)
		} else {
			go syncWorker(*url, "", &wg, ctx)
		}
	}

	go func() {
		<-sigChan
		cancel() // Cancel context when signal received
	}()

	wg.Wait()

	log.Println("Updating DB...")
	feed_contents := loadRSSFeeds()
	for _, f := range feed_contents {
		if f != nil {
			if id, err := AddFeed(f); err != nil {
				log.Println("Error adding feed:", err.Error())
			} else {
				MarkUpdated(id)
			}
		}
	}
	log.Println("Done.")
}

// Unescape HTML entities and remove control characters
func formatHTMLString(s string) string {
	return stripControl(html.UnescapeString(s))
}

// Remove control characters other than newline and tab, so that feeds cannot send escape
// sequences to the terminal. The UI unescapes HTML once more when it renders an entry, so
// character references to control characters are replaced too.
func stripControl(s string) string {
	s = removeControl(s)
	return charRefRegex.ReplaceAllStringFunc(s, func(ref string) string {
		if removeControl(html.UnescapeString(ref)) == "" {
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

// Generate temporary filename for a given URL
func getTmpFilename(url string) string {
	urlsum := sha1.Sum([]byte(url))
	return config.Config.TmpDir + "/" + hex.EncodeToString(urlsum[:]) + ".tmp"
}

// Called by loadRSSFeeds. Parse feed from temporary file grabbed by syncWorkers and remove the file.
func loadRSSFeed(url string) *gofeed.Feed {
	filename := getTmpFilename(url)
	file, err := os.Open(filename)
	if err != nil {
		log.Println("Failed to open temporary file:", err.Error())
		return nil
	}

	fp := gofeed.NewParser()
	feed, err := fp.Parse(file)

	if err != nil {
		log.Println("Failed to parse feed (possibly wrong URL or badly formatted XML?)")
		return nil
	}

	// Unescape HTML entities and remove control characters
	feed.Description = formatHTMLString(feed.Description)
	feed.Title = formatHTMLString(feed.Title)

	// Set feed link to the URL used to fetch it
	feed.Link = url

	for _, item := range feed.Items {
		item.Title = formatHTMLString(item.Title)
		item.Description = formatHTMLString(item.Description)
		item.Content = formatHTMLString(item.Content)
		item.Link = removeControl(item.Link)
	}

	os.Remove(filename) // Clean up temporary file
	return feed
}

// Parse all downloaded RSS feeds
func loadRSSFeeds() []*gofeed.Feed {
	var feeds []*gofeed.Feed

	for _, url := range config.Config.URLs {
		if len(*url) > 0 {
			feeds = append(feeds, loadRSSFeed(*url))
		}
	}

	return feeds
}

// Single GET request worker
func syncWorker(url string, modTime string, wg *sync.WaitGroup, ctx context.Context) {
	defer wg.Done()

	// Get file name for URL
	filename := getTmpFilename(url)

	// Create request to fetch the feed
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		log.Println("Failed to create request for URL:", url, "Error:", err)
		return
	}

	// HTTP headers
	req.Header.Set("User-Agent", "sreader/1.0")
	if modTime != "" {
		req.Header.Set("If-Modified-Since", modTime)
	}

	// Do GET request
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Fatalln("Failed to fetch feed:", url, "Error:", err)
	}

	// Create the temporary file
	out, err := os.Create(filename)
	if err != nil {
		log.Fatalln("Failed to create temporary file:", err)
	}

	// Copy response body to the temporary file
	if resp.StatusCode == http.StatusOK {
		_, err = io.Copy(out, resp.Body)
		if err != nil {
			panic(err)
		}
	} else if resp.StatusCode != http.StatusNotModified {
		log.Println("Failed to download feed \"" + url + "\": " + resp.Status)
	}

	out.Close()

	select {
	case <-ctx.Done():
		// Context was cancelled, clean up and exit
		log.Println("Sync cancelled for URL:", url)
		os.Remove(filename)
		return
	default:
		return
	}
}
