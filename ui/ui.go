package ui

import (
	"fmt"
	"io"
	"log"
	"strings"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/bmoneill/sreader/config"
	"github.com/bmoneill/sreader/feed"
	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const (
	titlestr = "sreader: "
	maxWidth = 500 // hopefully enough for most screens

	// Shown in front of entry titles, must have the same length
	unreadMark = "* "
	readMark   = "  "
)

type viewState int

// View states
const (
	feedListView viewState = iota
	entryListView
	entryView
)

var (
	listDelegate itemDelegate
	appStyle     lipgloss.Style
)

type feedItem struct {
	id    int64
	title string
	desc  string
	entry *feed.Entry // nil if the item is a feed
}

func (f feedItem) Title() string {
	if f.entry == nil {
		return f.title
	}
	if f.entry.Read {
		return readMark + f.title
	}
	return unreadMark + f.title
}

func (f feedItem) Description() string { return f.desc }
func (f feedItem) FilterValue() string { return f.title }

type itemDelegate struct {
	list.DefaultDelegate
}

// Renders a list item with a full-width background.
// The width cannot be part of the delegate's styles, as the default delegate
// would pad every part of a title matched by a filter to that width.
func (d itemDelegate) Render(w io.Writer, m list.Model, index int, item list.Item) {
	titleStyle, descStyle := d.Styles.NormalTitle, d.Styles.NormalDesc
	if index == m.Index() && !m.SettingFilter() {
		titleStyle, descStyle = d.Styles.SelectedTitle, d.Styles.SelectedDesc
	}

	var s strings.Builder
	d.DefaultDelegate.Render(&s, m, index, item)
	title, desc, _ := strings.Cut(s.String(), "\n")
	fmt.Fprintf(w, "%s\n%s", titleStyle.Width(maxWidth).Render(title), descStyle.Width(maxWidth).Render(desc))
}

type model struct {
	feeds     []*feed.Feed
	view      viewState
	feedList  list.Model
	entryList list.Model
	entry     viewport.Model
	openFeed  int64       // ID of the feed shown in entryList
	openEntry *feed.Entry // Entry shown in entry
	syncing   bool
	status    string
	width     int
	height    int
}

type syncDoneMsg struct {
	feeds []*feed.Feed
	err   error
}

type openFailedMsg struct {
	err error
}

// Handles user input and updates the model accordingly
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case syncDoneMsg:
		m.syncing = false
		m.status = "sync completed"
		if msg.err != nil {
			m.status = "sync failed: " + msg.err.Error()
		}
		m.setFeeds(msg.feeds)
	case openFailedMsg:
		m.status = "failed to open: " + msg.err.Error()
	case tea.WindowSizeMsg:
		m.width, m.height = min(msg.Width, maxWidth), msg.Height
		m.updateSize()

		// Wrap the text to the new width
		switch m.view {
		case entryListView:
			m.updateEntryList()
		case entryView:
			m.updateEntryView()
		}
	case tea.KeyMsg:
		// Keys pressed in quick succession can arrive as one message
		if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 && !msg.Paste && !m.filtering() {
			return m.updateKeys(msg)
		}

		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}

		// Let bubbletea handle filtering
		if m.filtering() {
			break
		}

		// Clear the filter before handling other uses of esc
		if msg.String() == "esc" && (m.view == feedListView && m.feedList.IsFiltered() ||
			m.view == entryListView && m.entryList.IsFiltered()) {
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
			if m.syncing {
				return m, nil
			}
			m.syncing = true
			m.status = "syncing feeds..."
			return m, func() tea.Msg {
				err := feed.Sync()
				return syncDoneMsg{feeds: feed.GetFeeds(), err: err}
			}
		case config.Config.BrowserKey:
			return m, m.openLink(feed.OpenInBrowser, config.Config.Browser)
		case config.Config.PlayerKey:
			return m, m.openLink(feed.OpenInPlayer, config.Config.Player)
		case config.Config.FilterKey:
			// The lists handle this themselves
			if m.view == entryView {
				return m, nil
			}
		}
	}

	switch m.view {
	case feedListView:
		cmds = append(cmds, updateList(&m.feedList, msg))
	case entryListView:
		cmds = append(cmds, updateList(&m.entryList, msg))
	case entryView:
		newEntryModel, cmd := m.entry.Update(msg)
		m.entry = newEntryModel
		cmds = append(cmds, cmd)
	}

	return m, tea.Batch(cmds...)
}

// Handles a message with several keys as if they were pressed one by one.
// Everything after the filter key is text to filter by.
func (m model) updateKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	for i := range msg.Runes {
		runes := msg.Runes[i : i+1]
		if m.filtering() {
			runes = msg.Runes[i:]
		}

		newModel, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: runes, Alt: msg.Alt})
		m = newModel.(model)
		cmds = append(cmds, cmd)
		if len(runes) > 1 {
			break
		}
	}
	return m, tea.Batch(cmds...)
}

// Returns whether the user is typing a filter
func (m model) filtering() bool {
	return m.feedList.SettingFilter() || m.entryList.SettingFilter()
}

// Opens the link of the selected entry with one of the feed.OpenIn functions.
// These wait for the program to exit, so they run in the background.
func (m model) openLink(open func(string, string) error, program string) tea.Cmd {
	entry := m.selectedEntry()
	if entry == nil {
		return nil
	}
	link := entry.URL
	return func() tea.Msg {
		if err := open(link, program); err != nil {
			return openFailedMsg{err: err}
		}
		return nil
	}
}

// Renders the current view of the model.
func (m model) View() string {
	var s string
	switch m.view {
	case feedListView:
		s = m.feedList.View()
	case entryListView:
		s = m.entryList.View()
	case entryView:
		s = m.entry.View()
	}

	// The lists do not shrink below the height of one item
	s = m.header() + "\n" + firstLines(s, m.bodyHeight()) + "\n" + m.controls()
	s = firstLines(s, m.height)

	// Render the entire UI with the app style
	return appStyle.Render(lipgloss.Place(m.width, m.height, lipgloss.Left, lipgloss.Top, s))
}

// Renders the title and sync status, followed by a blank line
func (m model) header() string {
	s := []rune(titlestr + printable(m.status))
	return string(s[:min(len(s), m.width)]) + "\n"
}

// Renders the controls helper, wrapped to the width of the window
func (m model) controls() string {
	s := "[" + config.Config.LeftKey + "] back [" + config.Config.RightKey +
		"] enter [" + config.Config.DownKey + "/" + config.Config.UpKey +
		"] move [" + config.Config.QuitKey + "] quit [" + config.Config.SyncKey +
		"] sync [" + config.Config.BrowserKey + "] open [" + config.Config.PlayerKey + "] play"
	return lipgloss.NewStyle().Width(m.width).Render(s)
}

// Returns the number of lines between the header and the controls helper
func (m model) bodyHeight() int {
	return max(0, m.height-lipgloss.Height(m.header())-lipgloss.Height(m.controls()))
}

// Fits the lists and the viewport to the window
func (m *model) updateSize() {
	height := m.bodyHeight()
	m.feedList.SetSize(m.width, height)
	m.entryList.SetSize(m.width, height)
	m.entry.Width = m.width
	m.entry.Height = height
}

// Returns at most n lines from the start of s
func firstLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	return strings.Join(lines[:min(len(lines), n)], "\n")
}

// Converts text to a single line of printable ASCII
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r < ' ' || r >= 0x7f && r < 0xa0:
			return -1
		case r >= 0xa0:
			return '?'
		}
		return r
	}, singleLine(s))
}

// Joins the lines of s, as list items and the header must not add lines to the view
func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// Initializes the UI with the given feeds and configuration.
func Init(feeds []*feed.Feed) *tea.Program {
	return tea.NewProgram(initModel(feeds), tea.WithAltScreen())
}

// Loads the styles and initializes the model with them
func initModel(feeds []*feed.Feed) model {
	width, height := maxWidth, 24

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
	listDelegate = itemDelegate{list.NewDefaultDelegate()}
	listDelegate.Styles.NormalTitle = lipgloss.NewStyle().
		Foreground(titleFG).
		Background(titleBG)
	listDelegate.Styles.SelectedTitle = lipgloss.NewStyle().
		Foreground(selectedTitleFG).
		Background(selectedTitleBG)
	listDelegate.Styles.NormalDesc = lipgloss.NewStyle().
		Foreground(descFG).
		Background(descBG)
	listDelegate.Styles.SelectedDesc = lipgloss.NewStyle().
		Foreground(selectedDescFG).
		Background(selectedDescBG)

	// Used until something is typed in the filter
	listDelegate.Styles.DimmedTitle = listDelegate.Styles.NormalTitle
	listDelegate.Styles.DimmedDesc = listDelegate.Styles.NormalDesc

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

// Creates a converter from HTML to Markdown that does not escape text, as it is shown as is
func newConverter() *converter.Converter {
	conv := converter.NewConverter(
		converter.WithPlugins(base.NewBasePlugin(), commonmark.NewCommonmarkPlugin()),
		converter.WithEscapeMode(converter.EscapeModeDisabled),
	)

	// The base plugin escapes these characters even so
	unescape := strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")
	conv.Register.TextTransformer(func(_ converter.Context, s string) string {
		return unescape.Replace(s)
	}, converter.PriorityStandard+1)
	return conv
}

// Converts HTML to plain text and wraps lines at the specified width.
func htmlTruncate(content string, width int) string {
	md, err := newConverter().ConvertString(content)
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
	entryList.Filter = filterEntries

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
	m.updateSize()
	m.updateFeedList()
	return m
}

func setKeyBinds(l *list.Model) {
	// We handle quitting ourselves
	l.DisableQuitKeybindings()

	// Unused binds
	l.KeyMap.NextPage.Unbind()
	l.KeyMap.PrevPage.Unbind()

	l.KeyMap.CursorDown.SetKeys(config.Config.DownKey)
	l.KeyMap.CursorUp.SetKeys(config.Config.UpKey)
	l.KeyMap.GoToStart.SetKeys(config.Config.TopKey)
	l.KeyMap.GoToEnd.SetKeys(config.Config.BottomKey)
	l.KeyMap.Filter.SetKeys(config.Config.FilterKey)
}

// Filters entries by title, taking the mark in front of it into account
func filterEntries(term string, targets []string) []list.Rank {
	ranks := list.DefaultFilter(term, targets)
	for _, rank := range ranks {
		for i := range rank.MatchedIndexes {
			rank.MatchedIndexes[i] += len(unreadMark)
		}
	}
	return ranks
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

	selectItem(l, selected.id, index)
}

// Selects the item with the given ID, or the one closest to index if there is none
func selectItem(l *list.Model, id int64, index int) {
	visible := l.VisibleItems()
	index = max(0, min(index, len(visible)-1))
	for i, item := range visible {
		if item.(feedItem).id == id {
			index = i
			break
		}
	}
	l.Select(index)
}

// Passes a message to a list, keeping the selected item when a filter is opened or cleared
func updateList(l *list.Model, msg tea.Msg) tea.Cmd {
	index, state, filter := l.Index(), l.FilterState(), l.FilterValue()
	selected, _ := l.SelectedItem().(feedItem)

	newList, cmd := l.Update(msg)
	*l = newList

	if l.FilterState() != state {
		selectItem(l, selected.id, index)
	} else if l.FilterValue() != filter {
		l.Select(0) // The matches are about to change
	}
	return cmd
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

// Switches to the content of an entry and marks it as read
func (m *model) enterEntry(entry *feed.Entry) {
	if !entry.Read {
		entry.Read = true
		if err := feed.MarkRead(int(entry.ID)); err != nil {
			log.Println("Failed to mark entry as read:", err.Error())
		}
	}

	m.openEntry = entry
	m.updateEntryView()
	m.entry.GotoTop()
	m.view = entryView
}

// Replaces the feeds after a sync, staying on the same feed and entry
func (m *model) setFeeds(feeds []*feed.Feed) {
	// Entries may have been read after the sync loaded them
	read := map[int64]bool{}
	for _, f := range m.feeds {
		for _, entry := range f.Entries {
			read[entry.ID] = entry.Read
		}
	}

	m.feeds = feeds
	for _, f := range m.feeds {
		for _, entry := range f.Entries {
			entry.Read = entry.Read || read[entry.ID]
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
			title: singleLine(item.Title),
			desc:  readMark + htmlTruncate(item.Description, m.width-2),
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
			title: singleLine(f.Title),
			desc:  f.Description,
		})
	}

	setItems(&m.feedList, feedItems)
}
