// Saved views and bookmarks: `b` saves the current provider, service and
// filter under a name, `B` (or `:bookmarks`) opens the bookmarks screen.
// Bookmarks are stored as repeated `bookmark = …` lines in the Clouds
// config file, so they survive restarts and are hand-editable.
package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/table"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"clouds/cloud"
)

// beginBookmark prompts for a name to save the current view under. The
// bookmark targets the service the stack started from (not the drilled
// view) plus the filter currently typed.
func (m *Model) beginBookmark() tea.Cmd {
	vs := m.top()
	if vs == nil {
		return nil
	}
	m.mode = modeBookmark
	m.input.Prompt = "bookmark name for this service and filter (esc cancels): "
	m.input.Placeholder = "e.g. prod-ec2"
	m.input.SetValue(strings.ReplaceAll(strings.ToLower(cloud.Trunc(vs.serviceName, 40)), " ", "-"))
	return m.input.Focus()
}

// saveBookmark stores the bookmark (replacing one of the same name) and
// persists the list to the config file.
func (m *Model) saveBookmark(name string) tea.Cmd {
	name = strings.TrimSpace(name)
	if name == "" {
		m.setStat("bookmark cancelled — no name given", false)
		return nil
	}
	root := m.stack[0]
	bm := cloud.Bookmark{
		Name:     name,
		Provider: m.catalogs[m.provIdx].ID,
		Service:  strings.TrimPrefix(root.viewID, m.catalogs[m.provIdx].ID+"/"),
		Filter:   m.top().filter,
	}
	replaced := false
	for i := range m.bookmarks {
		if strings.EqualFold(m.bookmarks[i].Name, name) {
			m.bookmarks[i] = bm
			replaced = true
			break
		}
	}
	if !replaced {
		m.bookmarks = append(m.bookmarks, bm)
	}
	if err := cloud.SaveBookmarks(m.bookmarks, m.opts.ConfigPath); err != nil {
		m.setStat(fmt.Sprintf("could not save bookmark: %v", err), true)
		return nil
	}
	where := bm.Provider + "/" + bm.Service
	if bm.Filter != "" {
		where += " (filter: " + bm.Filter + ")"
	}
	m.setStat(fmt.Sprintf("✓ bookmarked %s → %s", bm.Name, where), false)
	return nil
}

// openBookmarks shows the saved views.
func (m *Model) openBookmarks() tea.Cmd {
	m.screen = screenBookmarks
	m.rebuildBookmarkTable()
	return nil
}

// rebuildBookmarkTable lays the bookmarks out in the shared table so the
// list screen's navigation (arrows, mouse) works unchanged.
func (m *Model) rebuildBookmarkTable() {
	cols := []table.Column{
		{Title: "NAME", Width: clamp(m.width*2/5, 12, 36)},
		{Title: "CLOUD", Width: clamp(m.width/8, 6, 8)},
		{Title: "SERVICE", Width: clamp(m.width/5, 8, 20)},
		{Title: "FILTER", Width: clamp(m.width/4, 8, 32)},
	}
	var rows []table.Row
	for _, bm := range m.bookmarks {
		filter := bm.Filter
		if filter == "" {
			filter = "-"
		}
		rows = append(rows, table.Row{
			cloud.Trunc(bm.Name, 36), bm.Provider, cloud.Trunc(bm.Service, 20), cloud.Trunc(filter, 32),
		})
	}
	tr := table.New(
		table.WithColumns(cols),
		table.WithRows(rows),
		table.WithFocused(true),
		table.WithHeight(clamp(m.height-5, 3, 200)),
	)
	tr.SetWidth(m.width)
	tr.SetStyles(tableStyles())
	m.table = tr
}

// updateBookmarks handles keys on the bookmarks screen.
func (m *Model) updateBookmarks(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "ctrl+c":
		return tea.Quit
	case "esc", "q":
		m.screen = screenList
		return nil
	case "?":
		m.helpFrom = screenBookmarks
		m.screen = screenHelp
		m.setViewportContent(helpContent(m.catalogs))
		return nil
	case "enter":
		return m.jumpToBookmark(m.table.Cursor())
	case "x":
		return m.removeBookmark(m.table.Cursor())
	default:
		return m.forwardTable(msg)
	}
}

// jumpToBookmark opens the bookmark's service and applies its filter.
func (m *Model) jumpToBookmark(i int) tea.Cmd {
	if i < 0 || i >= len(m.bookmarks) {
		return nil
	}
	bm := m.bookmarks[i]
	cmd := m.openService(bm.Provider, bm.Service)
	if vs := m.top(); vs != nil && bm.Filter != "" {
		vs.filter = bm.Filter
		m.rebuildTable()
	}
	return cmd
}

// removeBookmark deletes one bookmark and re-persists the list.
func (m *Model) removeBookmark(i int) tea.Cmd {
	if i < 0 || i >= len(m.bookmarks) {
		return nil
	}
	bm := m.bookmarks[i]
	m.bookmarks = append(m.bookmarks[:i], m.bookmarks[i+1:]...)
	if err := cloud.SaveBookmarks(m.bookmarks, m.opts.ConfigPath); err != nil {
		m.setStat(fmt.Sprintf("could not update bookmarks: %v", err), true)
		return nil
	}
	m.rebuildBookmarkTable()
	m.setStat(fmt.Sprintf("removed bookmark %s", bm.Name), false)
	return nil
}

func (m Model) bookmarksView() string {
	accent := accentFor(m.catalogs[m.provIdx].ID)
	title := fmt.Sprintf(" BOOKMARKS  (%d saved — enter open · x remove · esc back)", len(m.bookmarks))
	return lipgloss.JoinVertical(lipgloss.Left,
		lipgloss.NewStyle().Bold(true).Foreground(accent).Render(title),
		accentRule(accent, m.width),
		m.table.View(),
		m.bottomView(),
	)
}
