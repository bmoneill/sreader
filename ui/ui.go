package ui

import (
	"fmt"

	html2markdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"github.com/bmoneill/sreader/config"
	"github.com/bmoneill/sreader/feed"
	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const titlestr = "sreader: "

type viewState int

// View states
const (
	feedListView viewState = iota
	entryListView
	entryView
)

var (
	listDelegate list.DefaultDelegate
	appStyle     lipgloss.Style
)

type feedItem struct {
	id    int64
	title string
	desc  string
	entry *feed.Entry // nil if the item is a feed
}

func (f feedItem) Title() string       { return f.title }
func (f feedItem) Description() string { return f.desc }
func (f feedItem) FilterValue() string { return f.title }

type model struct {
	feeds     []*feed.Feed
	view      viewState
	feedList  list.Model
	entryList list.Model
	entry     viewport.Model
	openFeed  int64       // ID of the feed shown in entryList
	openEntry *feed.Entry // Entry shown in entry
	width     int
	height    int
}

type syncDoneMsg struct {
	feeds []*feed.Feed
	err   error
}

// Handles user input and updates the model accordingly
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case syncDoneMsg:
		m.setFeeds(msg.feeds)
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.feedList.SetSize(msg.Width, msg.Height)
		m.entryList.SetSize(msg.Width, msg.Height)
		m.entry.Width = msg.Width
		m.entry.Height = msg.Height
	case tea.KeyMsg:
		// Let bubbletea handle filtering
		if m.entryList.FilterState() == list.Filtering || m.feedList.FilterState() == list.Filtering {
			break
		}

		switch msg.String() {
		case config.Config.QuitKey:
			return m, tea.Quit
		case config.Config.LeftKey:
			switch m.view {
			case feedListView:
				return m, tea.Quit
			case entryListView:
				m.updateFeedList()
				m.view = feedListView
			case entryView:
				m.updateEntryList()
				m.view = entryListView
			}
			return m, nil
		case config.Config.RightKey:
			switch m.view {
			case feedListView:
				if item, ok := m.feedList.SelectedItem().(feedItem); ok {
					m.enterFeed(item.id)
				}
			case entryListView:
				if entry := m.selectedEntry(); entry != nil {
					m.enterEntry(entry)
				}
			}
			return m, nil
		case config.Config.DownKey:
			switch m.view {
			case feedListView:
				m.feedList, _ = m.feedList.Update(msg)
			case entryListView:
				m.entryList, _ = m.entryList.Update(msg)
			case entryView:
				m.entry.ScrollDown(1)
			}
			return m, nil
		case config.Config.UpKey:
			switch m.view {
			case feedListView:
				m.feedList, _ = m.feedList.Update(msg)
			case entryListView:
				m.entryList, _ = m.entryList.Update(msg)
			case entryView:
				m.entry.ScrollUp(1)
			}
			return m, nil
		case config.Config.SyncKey:
			return m, func() tea.Msg {
				feed.Sync()
				return syncDoneMsg{feeds: feed.GetFeeds(), err: nil}
			}
		case config.Config.BrowserKey:
			if entry := m.selectedEntry(); entry != nil {
				feed.OpenInBrowser(entry.URL, config.Config.Browser)
			}
			return m, nil
		case config.Config.PlayerKey:
			if entry := m.selectedEntry(); entry != nil {
				feed.OpenInPlayer(entry.URL, config.Config.Player)
			}
			return m, nil
		case config.Config.FilterKey:
			switch m.view {
			case feedListView:
				m.feedList.SetFilterState(list.Filtering)
			case entryListView:
				m.entryList.SetFilterState(list.Filtering)
			}
			return m, nil
		}
	}

	switch m.view {
	case feedListView:
		if m.feedList.FilterState() == list.Filtering &&
			len(m.feedList.FilterValue()) > 0 &&
			m.feedList.FilterValue()[0] == config.Config.FilterKey[0] {
			m.feedList.SetFilterText(m.feedList.FilterValue()[1:])
		}

		newFeedListModel, cmd := m.feedList.Update(msg)
		m.feedList = newFeedListModel
		cmds = append(cmds, cmd)
	case entryListView:
		if m.entryList.FilterState() == list.Filtering &&
			len(m.entryList.FilterValue()) > 0 &&
			m.entryList.FilterValue()[0] == config.Config.FilterKey[0] {
			m.entryList.SetFilterText(m.entryList.FilterValue()[1:])
		}

		newEntryListModel, cmd := m.entryList.Update(msg)
		m.entryList = newEntryListModel
		cmds = append(cmds, cmd)
	case entryView:
		newEntryModel, cmd := m.entry.Update(msg)
		m.entry = newEntryModel
		cmds = append(cmds, cmd)
	}

	return m, tea.Batch(cmds...)
}

// Renders the current view of the model.
func (m model) View() string {
	s := fmt.Sprintf("%s\n\n", titlestr)
	switch m.view {
	case feedListView:
		s += m.feedList.View()
	case entryListView:
		s += m.entryList.View()
	case entryView:
		s += m.entry.View()
	}

	// Controls helper
	s += "\n[" + config.Config.LeftKey + "] back [" + config.Config.RightKey +
		"] enter [" + config.Config.DownKey + "/" + config.Config.UpKey +
		"] move [" + config.Config.QuitKey + "] quit [" + config.Config.SyncKey +
		"] sync [" + config.Config.BrowserKey + "] open [" + config.Config.PlayerKey + "] play"

	// Render the entire UI with the app style
	return appStyle.Render(lipgloss.Place(m.width, m.height, lipgloss.Left, lipgloss.Top, s))
}

// Initializes the UI with the given feeds and configuration.
func Init(feeds []*feed.Feed) *tea.Program {
	return tea.NewProgram(initModel(feeds), tea.WithAltScreen())
}

// Loads the styles and initializes the model with them
func initModel(feeds []*feed.Feed) model {
	width, height := 500, 24 // width set to 500, hopefully enough for most screens

	// Styles
	bg := lipgloss.Color(config.Config.BG)
	fg := lipgloss.Color(config.Config.FG)
	selectedTitleFG := lipgloss.Color(config.Config.SelectedTitleFG)
	selectedTitleBG := lipgloss.Color(config.Config.SelectedTitleBG)
	selectedDescFG := lipgloss.Color(config.Config.SelectedDescFG)
	selectedDescBG := lipgloss.Color(config.Config.SelectedDescBG)
	titleFG := lipgloss.Color(config.Config.TitleFG)
	titleBG := lipgloss.Color(config.Config.TitleBG)
	descFG := lipgloss.Color(config.Config.DescFG)
	descBG := lipgloss.Color(config.Config.DescBG)

	// Load list delegate with styles
	listDelegate = list.NewDefaultDelegate()
	listDelegate.Styles.NormalTitle = lipgloss.NewStyle().
		Foreground(titleFG).
		Background(titleBG).
		Width(width)
	listDelegate.Styles.SelectedTitle = lipgloss.NewStyle().
		Foreground(selectedTitleFG).
		Background(selectedTitleBG).
		Width(width)
	listDelegate.Styles.NormalDesc = lipgloss.NewStyle().
		Foreground(descFG).
		Background(descBG).
		Width(width)
	listDelegate.Styles.SelectedDesc = lipgloss.NewStyle().
		Foreground(selectedDescFG).
		Background(selectedDescBG).
		Width(width)

	m := newModel(feeds, width, height)
	m.feedList.SetDelegate(listDelegate)
	m.feedList.SetShowTitle(true)
	m.feedList.SetShowFilter(true)
	setKeyBinds(&m.feedList)
	m.entryList.SetDelegate(listDelegate)
	m.entryList.SetShowTitle(true)
	m.entryList.SetShowFilter(true)
	setKeyBinds(&m.entryList)

	appStyle = lipgloss.NewStyle().
		Foreground(fg).
		Background(bg).
		Width(width)
	return m
}

func (m model) Init() tea.Cmd {
	return nil
}

// Converts HTML to plain text and wraps lines at the specified width.
func htmlTruncate(content string, width int) string {
	md, err := html2markdown.ConvertString(content)
	if err != nil {
		return content
	}

	runes := []rune(md)
	var result []rune
	lineLen := 0
	isLink := false

	for i := 0; i < len(runes); i++ {
		ch := runes[i]

		// Very small heuristic to avoid wrapping inside "http..." sequences
		// Check for start of URL (simple, not exhaustive)
		if ch == 'h' && i+3 < len(runes) {
			snippet := string(runes[i : i+4])
			if snippet == "http" {
				isLink = true
			}
		}

		// End of URL heuristics
		if isLink && (ch == ' ' || ch == '\n' || ch == '\t') {
			isLink = false
		}

		result = append(result, ch)
		if ch == '\n' {
			lineLen = 0
			continue
		}
		lineLen++

		if lineLen >= width && !isLink {
			// Find a previous space/newline to wrap at
			for j := len(result) - 1; j >= 0; j-- {
				if result[j] == ' ' || result[j] == '\n' {
					result[j] = '\n'
					lineLen = len(result) - j - 1
					break
				}
			}
		}
	}
	return string(result)
}

// Initializes the model
func newModel(feeds []*feed.Feed, width, height int) model {
	feedList := list.New(nil, list.NewDefaultDelegate(), width, height)
	feedList.Title = "Feeds"

	entryList := list.New(nil, list.NewDefaultDelegate(), width, height)
	entryList.Title = "Entries"

	// Hide duplicated keybind help strings (we implement our own)
	feedList.SetShowHelp(false)
	entryList.SetShowHelp(false)

	m := model{
		feeds:     feeds,
		view:      feedListView,
		feedList:  feedList,
		entryList: entryList,
		entry:     viewport.New(width, height),
		width:     width,
		height:    height,
	}
	m.updateFeedList()
	return m
}

func setKeyBinds(l *list.Model) {
	// Unused binds
	l.KeyMap.NextPage.Unbind()
	l.KeyMap.PrevPage.Unbind()

	l.KeyMap.CursorDown.SetKeys(config.Config.DownKey)
	l.KeyMap.CursorUp.SetKeys(config.Config.UpKey)
	l.KeyMap.GoToStart.SetKeys(config.Config.TopKey)
	l.KeyMap.GoToEnd.SetKeys(config.Config.BottomKey)
}

// Replaces the items of a list, keeping the filter and the selected item
func setItems(l *list.Model, items []list.Item) {
	index := l.Index()
	selected, _ := l.SelectedItem().(feedItem)

	if cmd := l.SetItems(items); cmd != nil {
		// Filter now, as the selected item has to be found in the result
		*l, _ = l.Update(cmd())
	}
	l.SetDelegate(listDelegate) // Also updates the number of pages

	visible := l.VisibleItems()
	index = max(0, min(index, len(visible)-1))
	for i, item := range visible {
		if item.(feedItem).id == selected.id {
			index = i
			break
		}
	}
	l.Select(index)
}

// Returns the feed with the given ID, or nil if there is none
func (m model) findFeed(id int64) *feed.Feed {
	for _, f := range m.feeds {
		if f.ID == id {
			return f
		}
	}
	return nil
}

// Returns the entry selected in entryList or shown in entryView, or nil if there is none
func (m model) selectedEntry() *feed.Entry {
	switch m.view {
	case entryListView:
		if item, ok := m.entryList.SelectedItem().(feedItem); ok {
			return item.entry
		}
	case entryView:
		return m.openEntry
	}
	return nil
}

// Switches to the list of entries of a feed
func (m *model) enterFeed(id int64) {
	if id != m.openFeed {
		m.openFeed = id
		m.entryList.ResetFilter()
		m.entryList.ResetSelected()
	}
	m.updateEntryList()
	m.view = entryListView
}

// Switches to the content of an entry
func (m *model) enterEntry(entry *feed.Entry) {
	m.openEntry = entry
	m.updateEntryView()
	m.entry.GotoTop()
	m.view = entryView
}

// Replaces the feeds after a sync, staying on the same feed and entry
func (m *model) setFeeds(feeds []*feed.Feed) {
	m.feeds = feeds
	for _, f := range m.feeds {
		for _, entry := range f.Entries {
			if m.view == entryView && entry.ID == m.openEntry.ID {
				m.openEntry = entry
				m.updateEntryView()
			}
		}
	}

	m.updateFeedList()
	m.updateEntryList()
}

// In entryList, updates the list of entries based on the currently open feed.
func (m *model) updateEntryList() {
	f := m.findFeed(m.openFeed)
	if f == nil {
		return
	}

	entryItems := []list.Item{}
	for _, item := range f.Entries {
		entryItems = append(entryItems, feedItem{
			id:    item.ID,
			title: item.Title,
			desc:  htmlTruncate(item.Description, m.width-2),
			entry: item,
		})
	}

	setItems(&m.entryList, entryItems)
}

// In entryView, updates the viewport with the content of the currently open entry.
func (m *model) updateEntryView() {
	content := "\nDate: " + m.openEntry.DatePublished
	content += "\nLink: " + m.openEntry.URL
	content += "\n\n" + htmlTruncate(m.openEntry.Description, m.width-2)
	content += "\n\n" + htmlTruncate(m.openEntry.Content, m.width-2)
	m.entry.SetContent(content)
}

// In feedList, updates the list of feeds.
func (m *model) updateFeedList() {
	feedItems := []list.Item{}
	for _, f := range m.feeds {
		feedItems = append(feedItems, feedItem{
			id:    f.ID,
			title: f.Title,
			desc:  f.Description,
		})
	}

	setItems(&m.feedList, feedItems)
}
