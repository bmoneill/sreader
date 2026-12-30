package config

import (
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

type SreaderConfig struct {
	URLs []*string

	// Paths
	DBFile  string
	LogFile string
	TmpDir  string

	// Colors
	BG              string
	FG              string
	TitleBG         string
	TitleFG         string
	SelectedTitleBG string
	SelectedTitleFG string
	DescFG          string
	DescBG          string
	SelectedDescFG  string
	SelectedDescBG  string

	// Keys
	UpKey      string
	DownKey    string
	LeftKey    string
	RightKey   string
	BottomKey  string
	TopKey     string
	QuitKey    string
	SyncKey    string
	BrowserKey string
	PlayerKey  string
	FilterKey  string

	// External applications
	Player  string
	Browser string
}

const (
	// Default paths
	DefaultConfFile string = "~/.config/sreader/config.toml"
	defaultDBFile   string = "~/.local/share/sreader/sreader.db"
	defaultLogFile  string = "~/.local/share/sreader/sreader.log"
	defaultTmpDir   string = "~/.local/share/sreader"

	// Default colors
	defaultBG              string = "#000000"
	defaultFG              string = "#FFFFFF"
	defaultTitleBG         string = "#FFFFFF"
	defaultTitleFG         string = "#000000"
	defaultSelectedTitleBG string = "#7FB685"
	defaultSelectedTitleFG string = "#000000"
	defaultDescFG          string = "#000000"
	defaultDescBG          string = "#FFFFFF"
	defaultSelectedDescFG  string = "#000000"
	defaultSelectedDescBG  string = "#7FB685"

	// Default keys
	defaultUpKey      string = "k"
	defaultDownKey    string = "j"
	defaultLeftKey    string = "h"
	defaultRightKey   string = "l"
	defaultBottomKey  string = "G"
	defaultTopKey     string = "g"
	defaultQuitKey    string = "q"
	defaultSyncKey    string = "r"
	defaultBrowserKey string = "o"
	defaultPlayerKey  string = "v"
	defaultFilterKey  string = "/"

	// Default external applications
	defaultPlayer  string = "mpv"
	defaultBrowser string = "firefox"
)

// Configuration file written on the first run
// Values that depend on environment variables are commented out, so that the
// environment is still used unless the user overrides it.
const defaultConfFileContents string = `# sreader config

# URL list (REQUIRED)
URLs = [
    # "https://example.com/rss.xml",
]

#############
### PATHS ###
#############

# These default to $XDG_DATA_HOME/sreader if $XDG_DATA_HOME is set
# DBFile = "~/.local/share/sreader/sreader.db"
# LogFile = "~/.local/share/sreader/sreader.log"
# TmpDir = "~/.local/share/sreader"

##############
### COLORS ###
##############

# These colors are used for the text and background of the entire viewport
FG = "#FFFFFF" # White
BG = "#000000" # Black

# Title colors for lists
TitleFG = "#000000" # Black
TitleBG = "#FFFFFF" # White
SelectedTitleFG = "#000000" # Black
SelectedTitleBG = "#7FB685" # Light green

# Description colors for lists
DescFG = "#000000" # Black
DescBG = "#FFFFFF" # White
SelectedDescFG = "#000000" # Black
SelectedDescBG = "#7FB685" # Light green

####################
### KEY BINDINGS ###
####################

UpKey = "k" # Move up
DownKey = "j" # Move down
LeftKey = "h" # Go back to the previous view
RightKey = "l" # Open the selected item
BottomKey = "G" # Go to the end of the list
TopKey = "g" # Go to the start of the list
QuitKey = "q" # Quit the application
SyncKey = "r" # Sync feeds
BrowserKey = "o" # Open the selected entry in Browser
PlayerKey = "v" # Play the selected entry in Player
FilterKey = "/" # Search/filter the current view

#############################
### EXTERNAL APPLICATIONS ###
#############################

# These default to $PLAYER and $BROWSER if set
# Player = "mpv" # Media player
# Browser = "firefox" # Web browser
`

// Defaults
var (
	Config *SreaderConfig = &SreaderConfig{
		URLs: nil,

		// Paths
		DBFile:  defaultDBFile,
		LogFile: defaultLogFile,
		TmpDir:  defaultTmpDir,

		// Colors
		BG:              defaultBG,
		FG:              defaultFG,
		TitleBG:         defaultTitleBG,
		TitleFG:         defaultTitleFG,
		SelectedTitleBG: defaultSelectedTitleBG,
		SelectedTitleFG: defaultSelectedTitleFG,
		DescFG:          defaultDescFG,
		DescBG:          defaultDescBG,
		SelectedDescFG:  defaultSelectedDescFG,
		SelectedDescBG:  defaultSelectedDescBG,

		// Keys
		UpKey:      defaultUpKey,
		DownKey:    defaultDownKey,
		LeftKey:    defaultLeftKey,
		RightKey:   defaultRightKey,
		TopKey:     defaultTopKey,
		BottomKey:  defaultBottomKey,
		QuitKey:    defaultQuitKey,
		SyncKey:    defaultSyncKey,
		BrowserKey: defaultBrowserKey,
		PlayerKey:  defaultPlayerKey,
		FilterKey:  defaultFilterKey,

		// External applications
		Player:  defaultPlayer,
		Browser: defaultBrowser,
	}
)

func ExpandHome(path string) string {
	if path == "" {
		return ""
	}
	if path[0] == '~' {
		return os.Getenv("HOME") + path[1:]
	}
	return path
}

func LoadConfig(path string) {
	// Load environment variables if set
	if envPlayer := os.Getenv("PLAYER"); envPlayer != "" {
		Config.Player = envPlayer
	}
	if envBrowser := os.Getenv("BROWSER"); envBrowser != "" {
		Config.Browser = envBrowser
	}
	if dataHome := os.Getenv("XDG_DATA_HOME"); dataHome != "" {
		Config.DBFile = dataHome + "/sreader/sreader.db"
		Config.LogFile = dataHome + "/sreader/sreader.log"
		Config.TmpDir = dataHome + "/sreader"
	}

	// Load config file
	if path != "" {
		path = ExpandHome(path)
		file, err := os.Open(path)
		if errors.Is(err, fs.ErrNotExist) {
			WriteDefaultConfig(path)
		}
		if err != nil {
			log.Fatalln("Failed to open configuration file:", err.Error())
		}
		defer file.Close()
		_, err = toml.NewDecoder(file).Decode(Config)
		if err != nil {
			log.Fatalln("Failed to parse configuration file:", err.Error())
		}
	}

	if len(Config.URLs) == 0 {
		log.Fatalln("No URLs in configuration. Please add your RSS feed URLs to", path)
	}

	// Expand tilde in paths
	Config.DBFile = ExpandHome(Config.DBFile)
	Config.LogFile = ExpandHome(Config.LogFile)
	Config.TmpDir = ExpandHome(Config.TmpDir)

	// Make directories if non-existent
	os.MkdirAll(getDirectoryOfFile(Config.DBFile), 0700)
	os.MkdirAll(getDirectoryOfFile(Config.LogFile), 0700)
	os.MkdirAll(Config.TmpDir, 0700)
}

// Write the default configuration file and exit
// An existing file is never overwritten.
func WriteDefaultConfig(path string) {
	path = ExpandHome(path)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		log.Fatalln("Failed to create configuration directory:", err.Error())
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0666)
	if err != nil {
		log.Fatalln("Failed to create configuration file:", err.Error())
	}
	defer file.Close()

	// Write default configuration to file
	if _, err := file.WriteString(defaultConfFileContents); err != nil {
		log.Fatalln("Failed to write default configuration:", err.Error())
	}

	log.Println("Default configuration written to", path)
	log.Println("Please edit the configuration file to set your RSS feed URLs.")
	os.Exit(0)
}

func getDirectoryOfFile(path string) string {
	if path == "" {
		return ""
	}

	path = ExpandHome(path)
	dir := path
	if idx := len(dir) - 1; idx >= 0 {
		for i := len(dir) - 1; i >= 0; i-- {
			if dir[i] == '/' {
				dir = dir[:i]
				break
			}
		}
	}

	return dir
}
