package config

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

const testURL string = `URLs = ["https://example.com/rss.xml"]` + "\n"

// LoadConfig may exit, so the tests run it in a copy of the test binary.
// The copy prints the loaded configuration.
func TestMain(m *testing.M) {
	if path, ok := os.LookupEnv("SREADER_TEST_CONFIG"); ok {
		LoadConfig(path)
		if err := toml.NewEncoder(os.Stdout).Encode(Config); err != nil {
			panic(err)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Run LoadConfig in dir, which is also the home directory
func loadConfig(t *testing.T, dir string, path string, env ...string) (*SreaderConfig, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(os.Args[0])
	cmd.Dir = dir
	cmd.Env = append([]string{"HOME=" + dir, "SREADER_TEST_CONFIG=" + path}, env...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()

	conf := &SreaderConfig{}
	if _, err := toml.Decode(stdout.String(), conf); err != nil {
		t.Fatal(err)
	}
	return conf, stderr.String(), err
}

func writeFile(t *testing.T, path string, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(contents)
}

// Check that contents set every option, besides URLs, to its default value
func checkDefaults(t *testing.T, contents string) {
	t.Helper()
	conf := &SreaderConfig{}
	if _, err := toml.Decode(contents, conf); err != nil {
		t.Fatal(err)
	}
	conf.URLs = Config.URLs
	if !reflect.DeepEqual(conf, Config) {
		t.Errorf("got %+v, want %+v", *conf, *Config)
	}
}

func TestExampleConfigHasDefaults(t *testing.T) {
	checkDefaults(t, readFile(t, "../config_example.toml"))
}

func TestGeneratedConfigHasDefaults(t *testing.T) {
	commented := regexp.MustCompile(`(?m)^# (\w+ = )`)
	checkDefaults(t, commented.ReplaceAllString(defaultConfFileContents, "$1"))
}

func TestFirstRun(t *testing.T) {
	for _, path := range []string{"~/.config/sreader/config.toml", "new/dir/config.toml", "config.toml"} {
		t.Run(path, func(t *testing.T) {
			dir := t.TempDir()
			name := strings.TrimPrefix(path, "~/")
			file := filepath.Join(dir, name)

			_, stderr, err := loadConfig(t, dir, path, "BROWSER=first", "XDG_DATA_HOME="+dir+`/a"b\c`)
			if err != nil {
				t.Fatal(err, stderr)
			}
			if contents := readFile(t, file); contents != defaultConfFileContents {
				t.Error("unexpected configuration file:", contents)
			}

			// The file has no URLs yet
			_, stderr, err = loadConfig(t, dir, path)
			if err == nil || !strings.Contains(stderr, "No URLs in configuration") || !strings.Contains(stderr, name) {
				t.Error("unexpected result with no URLs:", err, stderr)
			}

			// The environment is still used once URLs are set
			contents := strings.Replace(defaultConfFileContents, `# "https:`, `"https:`, 1)
			writeFile(t, file, contents)
			conf, stderr, err := loadConfig(t, dir, path, "BROWSER=second", "PLAYER=player", "XDG_DATA_HOME="+dir+"/data")
			if err != nil {
				t.Fatal(err, stderr)
			}
			if len(conf.URLs) != 1 || conf.Browser != "second" || conf.Player != "player" ||
				conf.DBFile != dir+"/data/sreader/sreader.db" ||
				conf.LogFile != dir+"/data/sreader/sreader.log" {
				t.Errorf("unexpected configuration: %+v", *conf)
			}
		})
	}
}

func TestConfigOverridesEnvironment(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir+"/config.toml", testURL+`Browser = "conf"`+"\n"+`DBFile = "~/conf/my.db"`)
	conf, stderr, err := loadConfig(t, dir, "config.toml", "BROWSER=env", "XDG_DATA_HOME="+dir+"/data")
	if err != nil {
		t.Fatal(err, stderr)
	}
	if conf.Browser != "conf" || conf.DBFile != dir+"/conf/my.db" {
		t.Errorf("unexpected configuration: %+v", *conf)
	}
}

func TestRelativePaths(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir+"/config.toml", testURL+`DBFile = "rel.db"`+"\n"+`LogFile = "logs/rel.log"`)
	if _, stderr, err := loadConfig(t, dir, "config.toml"); err != nil {
		t.Fatal(err, stderr)
	}
	if _, err := os.Stat(dir + "/rel.db"); !os.IsNotExist(err) {
		t.Error("rel.db was created as a directory")
	}
	if info, err := os.Stat(dir + "/logs"); err != nil || !info.IsDir() {
		t.Error("logs was not created:", err)
	}
	if _, err := os.Stat(dir + "/logs/rel.log"); !os.IsNotExist(err) {
		t.Error("rel.log was created as a directory")
	}
}

func TestLoadConfigErrors(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir+"/file", "")
	writeFile(t, dir+"/syntax.toml", "URLs = [")
	writeFile(t, dir+"/nourls.toml", `UpKey = "k"`)
	writeFile(t, dir+"/data.toml", testURL+`DBFile = "file/sreader.db"`)

	for path, want := range map[string]string{
		"file/config.toml":     "Failed to open configuration file:",
		"file/dir/config.toml": "Failed to open configuration file:",
		"syntax.toml":          "Failed to parse configuration file:",
		"nourls.toml":          "No URLs in configuration.",
		"data.toml":            "Failed to create directory:",
	} {
		if _, stderr, err := loadConfig(t, dir, path); err == nil || !strings.Contains(stderr, want) {
			t.Errorf("%s: got %v %q, want %q", path, err, stderr, want)
		}
	}
}

func TestUnreadableConfigIsKept(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can read any file")
	}
	path := t.TempDir() + "/config.toml"
	writeFile(t, path, testURL)
	if err := os.Chmod(path, 0200); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := loadConfig(t, filepath.Dir(path), path)
	if err == nil || !strings.Contains(stderr, "Failed to open configuration file:") {
		t.Error("unexpected result:", err, stderr)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if contents := readFile(t, path); contents != testURL {
		t.Error("configuration file was changed:", contents)
	}
}

func TestUnknownOptions(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir+"/config.toml", testURL+`TmpDir = "~/tmp"`+"\n"+`QuitKye = "x"`+"\n"+`quitkey = "z"`)
	conf, stderr, err := loadConfig(t, dir, "config.toml")
	if err != nil {
		t.Fatal(err, stderr)
	}
	if !strings.Contains(stderr, "Unknown option in configuration file: QuitKye") || strings.Count(stderr, "Unknown") != 1 {
		t.Error("unexpected output:", stderr)
	}
	if conf.QuitKey != "z" {
		t.Errorf("QuitKey = %q", conf.QuitKey)
	}
}

func TestExpandHome(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	for path, want := range map[string]string{
		"":             "",
		"~":            "/home/me",
		"~/a.db":       "/home/me/a.db",
		"~other/a.db":  "~other/a.db",
		"/a/~/b.db":    "/a/~/b.db",
		"relative.log": "relative.log",
	} {
		if got := ExpandHome(path); got != want {
			t.Errorf("ExpandHome(%q) = %q, want %q", path, got, want)
		}
	}
}
