<div align="center">
    <h1><b>sreader</b></h1>
    <h4>A TUI Atom and RSS Feed Reader for Linux</h4>
    <a href="https://github.com/bmoneill/sreader/actions/workflows/go.yml">
      <img src="https://github.com/bmoneill/sreader/actions/workflows/go.yml/badge.svg?branch=main" alt="CI Status" />
    </a>
    <a href="https://coveralls.io/github/bmoneill/sreader?branch=main">
      <img src="https://coveralls.io/repos/github/bmoneill/sreader/badge.svg?branch=main" alt="Coverage Status" />
    </a>
    <a href="https://github.com/bmoneill/sreader/security/dependabot">
      <img src="https://img.shields.io/badge/dependabot-active-brightgreen?style=flat-square&logo=dependabot" alt="Dependabot Active" />
    </a>
</div>

## Table of Contents

- [Features](#features)
- [Usage](#usage)
- [Installation](#installation)
- [Keybindings](#keybindings)
- [Configuration](#configuration)
- [Screenshots](#screenshots)
- [Roadmap](#roadmap)
- [Bugs](#bugs)
- [License](#license)

## Features

- [x] Clean, intuitive TUI interface
- [x] Open entries in browser or media player
- [x] Vim key bindings
- [x] [XDG Base Directory Specification](https://specifications.freedesktop.org/basedir-spec/latest/) compliant

## Usage

```shell
sreader [-c configfile] [-s]
```

- `-c`: Set configuration file
- `-s`: Sync feeds

## Installation

### Requirements

- Go 1.26 or later
- A C compiler (e.g. `gcc`) and cgo enabled, needed by
  [go-sqlite3](https://github.com/mattn/go-sqlite3)

Without cgo, sreader still builds but exits on startup. Go disables cgo if
`CGO_ENABLED=0` is set or no C compiler is found.

### Linux

```shell
go install github.com/bmoneill/sreader@latest
$(go env GOPATH)/bin/sreader
```

If `$GOBIN` is set, sreader is installed to `$GOBIN/sreader` instead.

## Keybindings

sreader uses Vim-like keybindings by default.

- `h`: Go back, or quit from the feed list
- `j`: Select next item
- `k`: Select previous item
- `l`: Open selected item
- `g`: Jump to start of list
- `G`: Jump to end of list
- `/`: Filter list items
- `o`: Open selected list entry in web browser
- `v`: Open selected list entry in video player
- `r`: Refresh feeds
- `q`: Quit

## Configuration

sreader can load settings, including feed URLs, colors, keybindings, and paths
through a configuration file. See [config_example.toml](config_example.toml) for
an example.

The example configuration file contains all the default values, besides the URL
list. After installing, you can run sreader to generate a configuration file
and then add your feed URLs. Colors must be in hex format. sreader will exit if
URLs are not defined in your configuration file.

sreader will also use `$BROWSER` and `$PLAYER` environment variables if not
overridden by your configuration file.

If `$XDG_CONFIG_HOME` is set, sreader will load config files at
`$XDG_CONFIG_HOME/sreader/config.toml` by default.

If `$XDG_DATA_HOME` is set (and these paths are not overridden in your
configuration file), sreader will default to the following paths:

- `DBFile`: `$XDG_DATA_HOME/sreader/sreader.db`
- `LogFile`: `$XDG_DATA_HOME/sreader/sreader.log`

## Screenshots

### Index view

![index](https://oneill.sh/img/sreader-index.png)

### Feed view

![feedview](https://oneill.sh/img/sreader-feedview.png)

### Entry view

![entryview](https://oneill.sh/img/sreader-entryview.png)

## Roadmap

- [ ] Meta-feeds: Combine entries from multiple feeds in one list (not started)
- [ ] Podcast support: Play audio attached to feed entries (not started)

## Bugs

If you find a bug, submit an issue, PR, or email me with a description and/or patch.

## License

Copyright (c) 2020-2026 Ben O'Neill <ben@oneill.sh>. This work is released under
the terms of the MIT License. See [LICENSE](LICENSE) for the license terms.
