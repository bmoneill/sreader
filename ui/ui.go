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
	title string
	desc  string
	link  string
	date  string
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
		m.feeds = msg.feeds
		// Update current visible list based on current view
		switch m.view {
		case feedListView:
			m.updateFeedList()
		case entryListView:
			m.updateEntryList()
		}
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
		case config.Config.RightKey:
			switch m.view {
			case feedListView:
				m.updateEntryList()
				m.view = entryListView
			case entryListView:
				m.updateEntryView()
				m.view = entryView
			}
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
				err := feed.Sync()
				return syncDoneMsg{feeds: feed.GetFeeds(), err: err}
			}
		case config.Config.BrowserKey:
			if m.view == entryListView || m.view == entryView {
				link := m.feeds[m.feedList.Cursor()].Entries[m.entryList.Cursor()].URL
				feed.OpenInBrowser(link, config.Config.Browser)
			}
			return m, nil
		case config.Config.PlayerKey:
			if m.view == entryListView || m.view == entryView {
				link := m.feeds[m.feedList.Cursor()].Entries[m.entryList.Cursor()].URL
				feed.OpenInPlayer(link, config.Config.Player)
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
	return tea.NewProgram(m, tea.WithAltScreen())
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
	feedItems := make([]list.Item, len(feeds))
	for i, f := range feeds {
		feedItems[i] = feedItem{title: f.Title, desc: f.Description, link: f.URL}
	}

	feedList := list.New(feedItems, list.NewDefaultDelegate(), width, height)
	feedList.Title = "Feeds"

	entryItems := []list.Item{}
	entryList := list.New(entryItems, list.NewDefaultDelegate(), width, height)
	entryList.Title = "Entries"

	// Hide duplicated keybind help strings (we implement our own)
	feedList.SetShowHelp(false)
	entryList.SetShowHelp(false)

	vp := viewport.New(width, height)
	if len(feeds) > 0 && len(feeds[0].Entries) > 0 {
		vp.SetContent(feeds[0].Entries[0].Content)
	}

	return model{
		feeds:     feeds,
		view:      feedListView,
		feedList:  feedList,
		entryList: entryList,
		entry:     vp,
		width:     width,
		height:    height,
	}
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

// In entryList, updates the list of entries based on the currently selected feed.
func (m *model) updateEntryList() {
	entryItems := []list.Item{}

	if len(m.feeds) == 0 {
		m.entryList.SetItems(entryItems)
		return
	}
	feedIdx := m.feedList.Cursor()

	if feedIdx < 0 || feedIdx >= len(m.feeds) {
		m.entryList.SetItems(entryItems)
		return
	}

	for _, item := range m.feeds[feedIdx].Entries {
		entryItems = append(entryItems, feedItem{
			title: item.Title,
			link:  item.URL,
			desc:  htmlTruncate(item.Description, m.width-2),
		})
	}

	m.entryList.SetItems(entryItems)
	m.entryList.SetDelegate(listDelegate)
}

// In entryView, updates the viewport with the content of the currently selected entry.
func (m *model) updateEntryView() {
	// Set the content to the selected entry's content
	content := "\nDate: " + m.feeds[m.feedList.Cursor()].Entries[m.entryList.Cursor()].DatePublished
	content += "\nLink: " + m.feeds[m.feedList.Cursor()].Entries[m.entryList.Cursor()].URL
	content += "\n\n" + htmlTruncate(m.feeds[m.feedList.Cursor()].Entries[m.entryList.Cursor()].Description, m.width-2)
	content += "\n\n" + htmlTruncate(m.feeds[m.feedList.Cursor()].Entries[m.entryList.Cursor()].Content, m.width-2)
	m.entry.SetContent(content)
	m.entry.GotoTop()
}

func (m *model) updateFeedList() {
	feedItems := []list.Item{}
	for _, f := range m.feeds {
		feedItems = append(feedItems, feedItem{
			title: f.Title,
			desc:  f.Description,
			link:  f.URL,
		})
	}

	m.feedList.SetItems(feedItems)
	m.feedList.SetDelegate(listDelegate)
	m.feedList.Select(0)
}
