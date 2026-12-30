package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/bmoneill/sreader/config"
	"github.com/bmoneill/sreader/feed"
	"github.com/bmoneill/sreader/ui"
)

// Log an error, show it to the user and exit
func fatal(msg string, err error) {
	log.Println(msg, err.Error())
	fmt.Fprintln(os.Stderr, "sreader:", msg, err.Error())
	os.Exit(1)
}

func main() {
	// Modify default config file path if $XDG_CONFIG_HOME is set
	confPath := config.ExpandHome(config.DefaultConfFile)
	if xdgConfDir := os.Getenv("XDG_CONFIG_HOME"); xdgConfDir != "" {
		confPath = xdgConfDir + "/sreader/config.toml"
	}

	// Parse command line flags
	confFlag := flag.String("c", confPath, "Path to the configuration file")
	syncFlag := flag.Bool("s", false, "Sync feeds and exit")
	flag.Parse()

	config.LoadConfig(*confFlag)
	writer, err := os.OpenFile(config.ExpandHome(config.Config.LogFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		log.Fatalln("Failed to open or create log file:", err.Error())
	}
	log.SetOutput(writer)

	if err := feed.InitDB(); err != nil {
		fatal("Failed to load database:", err)
	}

	// sync and quit if called with "-s" flag
	if *syncFlag {
		err := feed.Sync()
		feed.CloseDB()
		if err != nil {
			fmt.Fprintln(os.Stderr, "sreader:", err.Error())
			os.Exit(1)
		}
		return
	}

	feeds := feed.GetFeeds()

	ui := ui.Init(feeds)

	if _, err := ui.Run(); err != nil {
		feed.CloseDB()
		fatal("Failed to run UI:", err)
	}

	feed.CloseDB()
}
