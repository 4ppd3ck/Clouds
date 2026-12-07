// Package ui implements the Bubble Tea terminal UI: a k9s-style resource
// table with a command bar, live filter, sorting, drill-down, detail/help
// views, console links, clipboard and S3/GCS downloads.
package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/table"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"clouds/cloud"
	"clouds/providers"
)

const spinnerFrames = "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"

// cacheTTL is how long a fetched view stays reusable when navigated back to.
// `r` (refresh) always bypasses the cache.
const cacheTTL = 45 * time.Second

type screen int

const (
	screenList screen = iota
	screenDetail
	screenHelp
	screenAuth
	screenLog
	screenBookmarks
)

type mode int

const (
	modeNormal mode = iota
	modeCommand
	modeFilter
	modeDownloadDir
	modeSshUser
	modeSshKey
	modeAction   // type-the-verb confirmation before a mutation runs
	modeBookmark // naming a bookmark for the current service and filter
)

type viewState struct {
	viewID      string
	title       string
	serviceName string
	fetch       cloud.FetchFunc
	resources   []cloud.Resource
	filter      string
	sortKey     string
	sortDesc    bool
}

// Msg types ---------------------------------------------------------------

type loadedMsg struct {
	viewID  string
	res     []cloud.Resource
	err     error
	elapsed time.Duration
}

type headerInfoMsg struct {
	connections []providers.ConnectionInfo
}

type statusMsg struct {
	msg   string
	isErr bool
}

type dlResult struct {
	path string
	err  error
}

type dlProgressMsg struct {
	text string
	next tea.Cmd
}

type dlDoneMsg struct {
	path string
	err  error
}

// execMsg hands a provider-prepared command to the renderer: bubbletea
// suspends the TUI, runs the process interactively, and resumes on exit.
type execMsg struct {
	spec  cloud.ExecSpec
	label string // method name for the completion status, e.g. "ssh", "ssm"
}

type logResult struct{ err error }

// logLinesMsg carries one batch of followed log lines plus the re-arm Cmd,
// mirroring dlProgressMsg.
type logLinesMsg struct {
	gen   int // which follow stream produced the batch
	lines []cloud.LogLine
	next  tea.Cmd
}

type logDoneMsg struct {
	gen int
	err error
}

type spinnerTickMsg struct{}

// cachedView is one fetched result kept for cacheTTL, keyed by viewID.
type cachedView struct {
	res []cloud.Resource
	at  time.Time
}

// followState is the live log view (screenLog): recent history followed by
// streamed batches of new lines. Only one stream runs at a time.
type followState struct {
	gen       int             // increments per started stream; stale messages are dropped
	title     string          // topbar breadcrumb, e.g. "CloudWatch Log Groups › /aws/lambda/api"
	label     string          // what is being followed, for status text
	lines     []cloud.LogLine // the newest cloud.MaxRows lines, oldest first
	dropped   int             // lines trimmed off the front of lines
	pinned    bool            // auto-scroll to the bottom as lines arrive
	newCount  int             // lines that arrived while scrolled up
	streaming bool            // the stream is still producing lines
	cancel    context.CancelFunc
}

// Model -------------------------------------------------------------------

type Model struct {
	impls    []providers.Impl
	catalogs []cloud.Provider
	provIdx  int

	stack []*viewState
	rows  []cloud.Resource

	table    table.Model
	input    textinput.Model
	viewport viewport.Model

	width, height int

	screen   screen
	mode     mode
	detail   cloud.Resource
	follow   followState
	helpFrom screen // where ? was pressed, so esc returns there
	helpY    int    // log scroll position saved while help is open

	pendingConnect cloud.Resource // row waiting at the ssh login prompt
	pendingMethod  *cloud.Connect // method it will connect with
	sshUser        string         // prompted login name (prefill + saved default)
	sshKey         string         // prompted key path

	pendingAction cloud.Resource // row waiting at the action confirm prompt
	pendingAct    *cloud.Action  // the confirmed mutation it will run
	bookmarks     []cloud.Bookmark

	status    string
	statusErr bool
	loading   bool
	loadMsg   string
	spinIdx   int

	connections    []providers.ConnectionInfo
	providerErrors map[string]providerFailure
	lastService    map[string]string
	cache          map[string]cachedView
	opts           cloud.Options
	initCmd        tea.Cmd
}

// NewModel builds the model; providers must already be resolved.
func NewModel(opts cloud.Options, impls []providers.Impl) Model {
	m := Model{
		opts:           opts,
		impls:          impls,
		lastService:    map[string]string{"aws": "ec2", "gcp": "gce", "azure": "vm"},
		cache:          make(map[string]cachedView),
		providerErrors: make(map[string]providerFailure),
		status:         "starting…",
	}
	m.bookmarks = opts.Bookmarks
	m.sshUser, m.sshKey = opts.SshUser, opts.SshKey
	for _, impl := range impls {
		m.catalogs = append(m.catalogs, impl.Catalog())
		m.connections = append(m.connections, providers.ConnectionInfo{Provider: impl.ID(), State: "checking", Summary: "checking credentials…"})
	}
	ti := textinput.New()
	ti.CharLimit = 120
	m.input = ti
	m.viewport = viewport.New(80, 24)
	m.initCmd = m.openService("aws", m.lastService["aws"])
	return m
}

// Init implements tea.Model. State (incl. loading flag) was seeded in
// NewModel; Init kicks off the first fetch plus the topbar identity lookup.
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.initCmd, connectionCheckCmd(m.impls))
}

// helpers -----------------------------------------------------------------

func (m *Model) top() *viewState {
	if len(m.stack) == 0 {
		return nil
	}
	return m.stack[len(m.stack)-1]
}

func (m *Model) setStat(msg string, isErr bool) {
	m.status, m.statusErr = msg, isErr
}

func (m *Model) selected() (cloud.Resource, bool) {
	i := m.table.Cursor()
	if i < 0 || i >= len(m.rows) {
		return cloud.Resource{}, false
	}
	return m.rows[i], true
}

// openService resets the stack to a top-level service view.
func (m *Model) openService(providerID, token string) tea.Cmd {
	for idx, cat := range m.catalogs {
		if cat.ID != providerID {
			continue
		}
		svc, ok := cat.Find(token)
		if !ok {
			m.setStat(fmt.Sprintf("unknown service: %s (press ? for help)", token), true)
			return nil
		}
		m.provIdx = idx
		m.lastService[providerID] = svc.ID
		m.screen = screenList
		m.mode = modeNormal
		m.stack = []*viewState{{
			viewID:      providerID + "/" + svc.ID,
			title:       svc.Name,
			serviceName: svc.Name,
			fetch:       svc.Fetch,
			sortKey:     "NAME",
		}}
		return m.startFetch(false)
	}
	return nil
}

func (m *Model) drillDown(r cloud.Resource) tea.Cmd {
	top := m.top()
	if top == nil {
		return nil
	}
	id := r.ID
	if id == "" {
		id = r.Name
	}
	m.stack = append(m.stack, &viewState{
		viewID:      top.viewID + "/" + id,
		title:       top.title + " › " + cloud.Trunc(r.Name, 24),
		serviceName: top.serviceName,
		fetch:       cloud.FetchFunc(r.Sub),
		sortKey:     "NAME",
	})
	return m.startFetch(false)
}

// startFetch begins loading the top view. A fresh-enough cached result is
// replayed instantly unless force is set (the `r` refresh key).
func (m *Model) startFetch(force bool) tea.Cmd {
	top := m.top()
	if top == nil {
		return nil
	}
	if !force {
		if c, ok := m.cache[top.viewID]; ok && time.Since(c.at) < cacheTTL {
			top.resources = c.res
			m.loading = false
			m.rebuildTable()
			m.setStat(fmt.Sprintf("%d %s (cached — r to refresh)", len(m.rows), top.serviceName), false)
			return nil
		}
	}
	m.loading = true
	m.loadMsg = fmt.Sprintf("loading %s …", top.serviceName)
	return tea.Batch(fetchCmd(top.viewID, top.fetch, m.opts), spinnerCmd())
}

func fetchCmd(viewID string, f cloud.FetchFunc, opts cloud.Options) tea.Cmd {
	return func() tea.Msg {
		t0 := time.Now()
		timeout := 90 * time.Second
		if opts.AllRegions {
			timeout = 5 * time.Minute // multi-region scans legitimately take longer
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		res, err := f(ctx, opts)
		return loadedMsg{viewID: viewID, res: res, err: err, elapsed: time.Since(t0)}
	}
}

// connectionCheckCmd resolves provider readiness in parallel.
func connectionCheckCmd(impls []providers.Impl) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		connections := make([]providers.ConnectionInfo, len(impls))
		cloud.ParallelRange(len(impls), len(impls), func(i int) {
			connections[i] = impls[i].CheckConnection(ctx)
		})
		return headerInfoMsg{connections: connections}
	}
}

func (m *Model) checkConnections() tea.Cmd {
	for i := range m.connections {
		m.connections[i].State = "checking"
		m.connections[i].Summary = "checking credentials…"
	}
	if m.screen == screenAuth {
		m.setViewportContent(authContent(m.connections, m.providerErrors, m.opts))
	}
	return connectionCheckCmd(m.impls)
}

// Update --------------------------------------------------------------------

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.rebuildTable()
		if m.screen == screenLog {
			m.renderFollow()
		}
		if m.screen == screenBookmarks {
			m.rebuildBookmarkTable()
		}
		return m, nil

	case loadedMsg:
		top := m.top()
		if top == nil || top.viewID != msg.viewID {
			return m, nil // user navigated away while loading
		}
		m.loading = false
		if msg.err != nil {
			top.resources = nil
			m.rows = nil
			delete(m.cache, msg.viewID)
			m.rebuildTable()
			providerID := strings.SplitN(msg.viewID, "/", 2)[0]
			m.providerErrors[providerID] = explainProviderFailure(providerID, msg.err, m.opts)
			m.setStat(fmt.Sprintf("%s %s failed · press c for help, r to retry", strings.ToUpper(providerID), top.serviceName), true)
			if m.screen == screenAuth {
				m.setViewportContent(authContent(m.connections, m.providerErrors, m.opts))
			}
			return m, nil
		}
		providerID := strings.SplitN(msg.viewID, "/", 2)[0]
		delete(m.providerErrors, providerID)
		top.resources = msg.res
		m.cache[msg.viewID] = cachedView{res: msg.res, at: time.Now()}
		m.rebuildTable()
		m.setStat(fmt.Sprintf("loaded %d %s in %.1fs", len(m.rows), top.serviceName, msg.elapsed.Seconds()), false)
		if m.screen == screenAuth {
			m.setViewportContent(authContent(m.connections, m.providerErrors, m.opts))
		}
		return m, nil

	case headerInfoMsg:
		copy(m.connections, msg.connections)
		if len(m.providerErrors) == 0 {
			m.setStat("connection check complete · c for setup and recovery", false)
		}
		if m.screen == screenAuth {
			m.setViewportContent(authContent(m.connections, m.providerErrors, m.opts))
		}
		return m, nil

	case statusMsg:
		m.setStat(msg.msg, msg.isErr)
		return m, nil

	case dlProgressMsg:
		m.setStat("⬇ "+msg.text, false)
		return m, msg.next

	case dlDoneMsg:
		if msg.err != nil {
			m.setStat(fmt.Sprintf("download failed: %v", msg.err), true)
		} else {
			m.setStat(fmt.Sprintf("✓ downloaded → %s", msg.path), false)
		}
		return m, nil

	case execMsg:
		// Suspend the TUI, run the session interactively, repaint after.
		m.setStat(msg.spec.Title, false)
		return m, tea.ExecProcess(msg.spec.Cmd, func(err error) tea.Msg {
			if err != nil {
				return statusMsg{msg: fmt.Sprintf("%s session failed: %v", msg.label, err), isErr: true}
			}
			return statusMsg{msg: fmt.Sprintf("%s session ended", msg.label)}
		})

	case logLinesMsg:
		// Keep re-arming even when the view moved on, so the producer's
		// channel always drains; a stale stream's lines are dropped. Lines
		// for the live stream are buffered whatever is on screen (help may
		// be open over the view), so none go missing.
		if msg.gen == m.follow.gen {
			m.appendLogLines(msg.lines)
		}
		return m, msg.next

	case logDoneMsg:
		if msg.gen == m.follow.gen {
			m.follow.streaming = false
			if msg.err != nil && m.screen == screenLog {
				m.setStat(fmt.Sprintf("follow failed: %v — esc to close", msg.err), true)
			}
		}
		return m, nil

	case spinnerTickMsg:
		if m.loading {
			m.spinIdx++
			return m, spinnerCmd()
		}
		return m, nil

	case tea.MouseMsg:
		if m.mode != modeNormal {
			return m, nil
		}
		if m.screen == screenList || m.screen == screenBookmarks {
			return m, m.forwardTable(msg)
		}
		return m, m.forwardViewport(msg)

	case tea.KeyMsg:
		if m.mode != modeNormal {
			return m, m.updateInput(msg)
		}
		switch m.screen {
		case screenDetail:
			return m, m.updateDetail(msg)
		case screenHelp:
			return m, m.updateHelp(msg)
		case screenAuth:
			return m, m.updateAuth(msg)
		case screenLog:
			return m, m.updateLog(msg)
		case screenBookmarks:
			return m, m.updateBookmarks(msg)
		}
		return m, m.updateList(msg)
	}
	return m, nil
}

func spinnerCmd() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg { return spinnerTickMsg{} })
}

func (m *Model) forwardTable(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	m.table, cmd = m.table.Update(msg)
	return cmd
}

func (m *Model) forwardViewport(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	m.viewport, cmd = m.viewport.Update(msg)
	return cmd
}

func (m *Model) updateList(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "ctrl+c":
		return tea.Quit
	case "esc":
		return m.back()
	case "q":
		if len(m.stack) > 1 {
			return m.back()
		}
		return tea.Quit
	case ":":
		m.mode = modeCommand
		m.input.Prompt = ": "
		m.input.Placeholder = "service (e.g. ec2, s3, gce) — q quits, ? help"
		m.input.SetValue("")
		return m.input.Focus()
	case "/":
		m.mode = modeFilter
		m.input.Prompt = "/ "
		m.input.Placeholder = "filter (substring, esc to clear)"
		m.input.SetValue("")
		return m.input.Focus()
	case "?":
		m.helpFrom = screenList
		m.screen = screenHelp
		m.setViewportContent(helpContent(m.catalogs))
		return nil
	case "c":
		m.screen = screenAuth
		m.setViewportContent(authContent(m.connections, m.providerErrors, m.opts))
		m.setStat("checking provider connections…", false)
		return m.checkConnections()
	case "o":
		m.screen = screenList
		m.mode = modeDownloadDir
		m.input.Prompt = "download folder (ctrl+u clears): "
		m.input.Placeholder = "~/Downloads/clouds"
		m.input.SetValue(m.downloadDirValue())
		return m.input.Focus()
	case "enter":
		r, ok := m.selected()
		if !ok {
			return nil
		}
		if r.Sub != nil {
			return m.drillDown(r)
		}
		return m.openDetail(r)
	case "d":
		r, ok := m.selected()
		if !ok {
			return nil
		}
		return consoleCmd(r)
	case "y":
		r, ok := m.selected()
		if !ok {
			return nil
		}
		return copyCmd(r.Name)
	case "g":
		r, ok := m.selected()
		if !ok {
			return nil
		}
		return m.startDownload(r)
	case "a":
		r, ok := m.selected()
		if !ok {
			return nil
		}
		return m.beginAction(r)
	case "e":
		return m.exportView()
	case "b":
		return m.beginBookmark()
	case "B":
		return m.openBookmarks()
	case "f":
		r, ok := m.selected()
		if !ok {
			return nil
		}
		return m.startFollow(r)
	case "x":
		r, ok := m.selected()
		if !ok {
			return nil
		}
		return m.beginConnect(r, r.Ssh)
	case "X":
		r, ok := m.selected()
		if !ok {
			return nil
		}
		if r.Ssm == nil {
			m.setStat("Session Manager is only available for EC2 instances", true)
			return nil
		}
		return m.connect(r, r.Ssm, "", "")
	case "s":
		return m.actionSort()
	case "S":
		return m.actionSortReverse()
	case "r":
		return m.startFetch(true) // refresh always bypasses the cache
	case "p":
		next := (m.provIdx + 1) % len(m.catalogs)
		cat := m.catalogs[next]
		return m.openService(cat.ID, m.lastService[cat.ID])
	case "1", "2", "3", "4", "5":
		if idx := int(msg.String()[0] - '1'); idx < len(m.catalogs) {
			cat := m.catalogs[idx]
			return m.openService(cat.ID, m.lastService[cat.ID])
		}
		return nil
	default:
		return m.forwardTable(msg)
	}
}

func (m *Model) back() tea.Cmd {
	if len(m.stack) > 1 {
		m.stack = m.stack[:len(m.stack)-1]
		m.rebuildTable()
		if top := m.top(); top != nil {
			m.setStat(fmt.Sprintf("back to %s", top.title), false)
		}
	}
	return nil
}

func (m *Model) openDetail(r cloud.Resource) tea.Cmd {
	m.detail = r
	m.screen = screenDetail
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", r.Name)
	fmt.Fprintf(&b, "%s\n", r.Kind)
	meta := strings.Join(nonEmpty(strings.ToLower(identityColumn(r.Kind))+": "+r.ID, "region: "+r.Region), "  ·  ")
	if meta != "" {
		fmt.Fprintf(&b, "%s\n", meta)
	}
	if len(r.Fields) > 0 {
		width := 0
		for _, f := range r.Fields {
			if len(f.Key) > width {
				width = len(f.Key)
			}
		}
		b.WriteString("\n")
		for _, f := range r.Fields {
			fmt.Fprintf(&b, "%-*s  %s\n", width, f.Key, orDash(f.Value))
		}
	}
	if r.Console != "" {
		fmt.Fprintf(&b, "\nconsole:  %s\n", r.Console)
	}
	if r.Detail != "" {
		fmt.Fprintf(&b, "\n%s\n", r.Detail)
	}
	m.setViewportContent(b.String())
	return nil
}

func (m *Model) updateDetail(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "ctrl+c":
		return tea.Quit
	case "esc", "q":
		m.screen = screenList
		return nil
	case "d":
		return consoleCmd(m.detail)
	case "y":
		return copyCmd(m.detail.Name)
	case "g":
		return m.startDownload(m.detail)
	case "a":
		return m.beginAction(m.detail)
	case "e":
		return m.exportDetail()
	case "x":
		return m.beginConnect(m.detail, m.detail.Ssh)
	case "X":
		if m.detail.Ssm == nil {
			m.setStat("Session Manager is only available for EC2 instances", true)
			return nil
		}
		return m.connect(m.detail, m.detail.Ssm, "", "")
	default:
		return m.forwardViewport(msg)
	}
}

func (m *Model) updateHelp(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "ctrl+c":
		return tea.Quit
	case "esc", "q":
		m.screen = m.helpFrom
		if m.screen == screenLog { // help was opened over the live log view
			m.renderFollow()
			if !m.follow.pinned {
				m.viewport.SetYOffset(m.helpY)
			}
		}
		return nil
	default:
		return m.forwardViewport(msg)
	}
}

func (m *Model) updateAuth(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "ctrl+c":
		return tea.Quit
	case "esc", "q":
		m.screen = screenList
		return nil
	case "r":
		m.setStat("rechecking provider connections…", false)
		return m.checkConnections()
	default:
		return m.forwardViewport(msg)
	}
}

func (m *Model) downloadDirValue() string {
	if m.opts.DownloadDir != "" {
		return m.opts.DownloadDir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join("Downloads", "clouds")
	}
	return filepath.Join(home, "Downloads", "clouds")
}

func (m *Model) saveDownloadDir(value string) tea.Cmd {
	path := strings.TrimSpace(value)
	if path == "~" || (len(path) > 1 && path[0] == '~' && (path[1] == '/' || path[1] == '\\')) {
		home, err := os.UserHomeDir()
		if err != nil {
			m.setStat(fmt.Sprintf("could not resolve home directory: %v", err), true)
			return nil
		}
		if path == "~" {
			path = home
		} else {
			path = filepath.Join(home, strings.TrimLeft(path[1:], `/\\`))
		}
	}
	if path != "" {
		abs, err := filepath.Abs(path)
		if err != nil {
			m.setStat(fmt.Sprintf("invalid download directory: %v", err), true)
			return nil
		}
		path = filepath.Clean(abs)
	}
	if err := cloud.SaveDownloadDir(path, m.opts.ConfigPath); err != nil {
		m.setStat(fmt.Sprintf("could not save download directory: %v", err), true)
		return nil
	}
	m.opts.DownloadDir = path
	if path == "" {
		m.setStat("download folder reset to ~/Downloads/clouds", false)
	} else {
		m.setStat("download folder set to "+path, false)
	}
	return nil
}

func (m *Model) updateInput(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "ctrl+c":
		return tea.Quit
	case "ctrl+u":
		switch m.mode {
		case modeDownloadDir, modeSshUser, modeSshKey, modeAction, modeBookmark:
			m.input.SetValue("")
			return nil
		}
	case "esc":
		wasFilter := m.mode == modeFilter
		wasSsh := m.mode == modeSshUser || m.mode == modeSshKey
		wasAction := m.mode == modeAction
		m.mode = modeNormal
		m.input.Blur()
		if wasFilter {
			if vs := m.top(); vs != nil {
				vs.filter = ""
			}
			m.rebuildTable()
		}
		if wasSsh {
			m.pendingConnect, m.pendingMethod = cloud.Resource{}, nil
		}
		if wasAction {
			m.cancelAction()
		}
		return nil
	case "enter":
		text := strings.TrimSpace(m.input.Value())
		wasFilter := m.mode == modeFilter
		wasDownloadDir := m.mode == modeDownloadDir
		wasSshUser := m.mode == modeSshUser
		wasSshKey := m.mode == modeSshKey
		wasAction := m.mode == modeAction
		wasBookmark := m.mode == modeBookmark
		m.mode = modeNormal
		m.input.Blur()
		if wasFilter {
			if vs := m.top(); vs != nil {
				vs.filter = text
			}
			m.rebuildTable()
			return nil
		}
		if wasDownloadDir {
			return m.saveDownloadDir(text)
		}
		if wasSshUser {
			return m.continueSshPrompt(text)
		}
		if wasSshKey {
			return m.finishSshPrompt(text)
		}
		if wasAction {
			return m.confirmAction(text)
		}
		if wasBookmark {
			return m.saveBookmark(text)
		}
		return m.execCommand(text)
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if m.mode == modeFilter {
		if vs := m.top(); vs != nil && vs.filter != m.input.Value() {
			vs.filter = m.input.Value()
			m.rebuildTable()
		}
	}
	return cmd
}

func (m *Model) execCommand(text string) tea.Cmd {
	if text == "" {
		return nil
	}
	cmd := strings.ToLower(strings.Fields(text)[0])
	switch cmd {
	case "q", "quit", "exit":
		return tea.Quit
	case "?", "help":
		m.helpFrom = screenList
		m.screen = screenHelp
		m.setViewportContent(helpContent(m.catalogs))
		return nil
	case "auth", "connect":
		m.screen = screenAuth
		m.setViewportContent(authContent(m.connections, m.providerErrors, m.opts))
		return m.checkConnections()
	case "download-dir", "output":
		m.mode = modeDownloadDir
		m.input.Prompt = "download folder (ctrl+u clears): "
		m.input.Placeholder = "~/Downloads/clouds"
		m.input.SetValue(m.downloadDirValue())
		return m.input.Focus()
	case "bookmarks", "bm":
		return m.openBookmarks()
	}
	for _, cat := range m.catalogs {
		if cmd == cat.ID {
			return m.openService(cat.ID, m.lastService[cat.ID])
		}
	}
	if _, ok := m.catalogs[m.provIdx].Find(cmd); ok {
		return m.openService(m.catalogs[m.provIdx].ID, cmd)
	}
	for i, cat := range m.catalogs {
		if i != m.provIdx {
			if _, ok := cat.Find(cmd); ok {
				return m.openService(cat.ID, cmd)
			}
		}
	}
	m.setStat(fmt.Sprintf("unknown command: %s — press ? for help", cmd), true)
	return nil
}

func (m *Model) actionSort() tea.Cmd {
	vs := m.top()
	if vs == nil {
		return nil
	}
	keys := []string{"NAME", "ID"}
	for _, r := range m.rows {
		if len(keys) >= 8 {
			break
		}
		for _, f := range r.Fields {
			if !contains(keys, f.Key) {
				keys = append(keys, f.Key)
			}
		}
	}
	if !contains(keys, vs.sortKey) {
		vs.sortKey, vs.sortDesc = "NAME", false
	}
	vs.sortKey = keys[(index(keys, vs.sortKey)+1)%len(keys)]
	vs.sortDesc = false
	m.rebuildTable()
	m.setStat(fmt.Sprintf("sorted by %s ↑", vs.sortKey), false)
	return nil
}

func (m *Model) actionSortReverse() tea.Cmd {
	vs := m.top()
	if vs == nil {
		return nil
	}
	vs.sortDesc = !vs.sortDesc
	m.rebuildTable()
	arrow := "↑"
	if vs.sortDesc {
		arrow = "↓"
	}
	m.setStat(fmt.Sprintf("sorted by %s %s", vs.sortKey, arrow), false)
	return nil
}

func (m *Model) startDownload(r cloud.Resource) tea.Cmd {
	if r.Download == nil {
		m.setStat("nothing to download here — g works on S3/GCS objects (press enter to browse)", true)
		return nil
	}
	m.setStat(fmt.Sprintf("downloading %s: %s …", r.Download.Label, cloud.Trunc(r.Name, 44)), false)
	opts := m.opts
	prog := make(chan string, 64)
	res := make(chan dlResult, 1)
	go func() {
		defer close(prog)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		p, err := r.Download.Run(ctx, opts, func(s string) { prog <- s })
		res <- dlResult{path: p, err: err}
	}()
	var listen tea.Cmd
	listen = func() tea.Msg {
		select {
		case s, ok := <-prog:
			if !ok {
				r := <-res
				return dlDoneMsg{path: r.path, err: r.err}
			}
			return dlProgressMsg{text: s, next: listen}
		case r := <-res:
			return dlDoneMsg{path: r.path, err: r.err}
		}
	}
	return listen
}

// startFollow opens the live log view for r (the `f` key on a log group/log).
// It mirrors startDownload: the provider's Tail.Start runs in a goroutine,
// batches arrive on a channel, and a self-re-arming listen Cmd forwards them
// to the model.
func (m *Model) startFollow(r cloud.Resource) tea.Cmd {
	if r.Tail == nil {
		m.setStat("nothing to follow here — f follows CloudWatch log groups and Cloud Logging logs", true)
		return nil
	}
	m.stopFollow() // never two streams at once
	label := cloud.Trunc(r.Tail.Label, 44)
	title := label
	if top := m.top(); top != nil {
		title = top.title + " › " + label
	}
	m.follow.gen++
	ctx, cancel := context.WithCancel(context.Background())
	m.follow = followState{
		gen:       m.follow.gen,
		title:     title,
		label:     r.Tail.Label,
		pinned:    true,
		streaming: true,
		cancel:    cancel,
	}
	m.screen = screenLog
	m.setStat("following "+label+" …", false)
	m.renderFollow()

	tail := r.Tail
	opts := m.opts
	gen := m.follow.gen
	prog := make(chan []cloud.LogLine, 64)
	res := make(chan logResult, 1)
	go func() {
		defer close(prog)
		// The emit wrapper unblocks on cancellation so the producer cannot
		// leak waiting on a send nobody reads.
		err := tail.Start(ctx, opts, func(batch []cloud.LogLine) {
			select {
			case prog <- batch:
			case <-ctx.Done():
			}
		})
		res <- logResult{err: err}
	}()
	var listen tea.Cmd
	listen = func() tea.Msg {
		select {
		case batch, ok := <-prog:
			if !ok {
				r := <-res
				return logDoneMsg{gen: gen, err: r.err}
			}
			return logLinesMsg{gen: gen, lines: batch, next: listen}
		case r := <-res:
			return logDoneMsg{gen: gen, err: r.err}
		}
	}
	return listen
}

// stopFollow cancels the running stream, if any.
func (m *Model) stopFollow() {
	if m.follow.cancel != nil {
		m.follow.cancel()
	}
	m.follow.cancel = nil
	m.follow.streaming = false
}

// appendLogLines adds a batch to the buffer, keeping the newest
// cloud.MaxRows lines, and repaints while the view is on screen.
func (m *Model) appendLogLines(batch []cloud.LogLine) {
	f := &m.follow
	shift := 0 // rows that fell off the top: a scrolled-back reader keeps their place
	if over := len(f.lines) + len(batch) - cloud.MaxRows; over > 0 {
		lost := min(over, len(f.lines))
		shift = m.logRowCount(f.lines[:lost])
		f.lines = append(f.lines[:0], f.lines[lost:]...)
		f.dropped += over
	}
	f.lines = append(f.lines, batch...)
	if len(f.lines) > cloud.MaxRows { // one batch longer than the whole buffer
		f.lines = append(f.lines[:0], f.lines[len(f.lines)-cloud.MaxRows:]...)
	}
	if !f.pinned {
		f.newCount += len(batch)
	}
	if m.screen != screenLog {
		return
	}
	m.renderFollow()
	if !f.pinned {
		m.viewport.SetYOffset(m.viewport.YOffset - shift)
	}
}

// syncPin re-attaches the tail once the user scrolled back to the bottom.
func (m *Model) syncPin() {
	m.follow.pinned = m.viewport.AtBottom()
	if m.follow.pinned {
		m.follow.newCount = 0
	}
}

// renderFollow repaints the log text at the current size, staying pinned to
// the bottom while the tail is being followed.
func (m *Model) renderFollow() {
	m.viewport.Width = m.width
	m.viewport.Height = clamp(m.height-4, 3, 200)
	m.viewport.SetContent(m.logText())
	if m.follow.pinned {
		m.viewport.GotoBottom()
	}
}

// updateLog handles keys on the live log view.
func (m *Model) updateLog(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "ctrl+c":
		return tea.Quit
	case "esc", "q":
		m.stopFollow()
		m.screen = screenList
		m.setStat("stopped following "+cloud.Trunc(m.follow.label, 44), false)
		return nil
	case "G", "end":
		m.follow.pinned, m.follow.newCount = true, 0
		m.renderFollow()
		return nil
	case "g", "home":
		m.follow.pinned = false
		m.viewport.GotoTop()
		m.syncPin() // a buffer that fits on one screen is still at the bottom
		return nil
	case "?":
		m.helpFrom, m.helpY = screenLog, m.viewport.YOffset
		m.screen = screenHelp
		m.setViewportContent(helpContent(m.catalogs))
		return nil
	default:
		cmd := m.forwardViewport(msg)
		m.syncPin()
		return cmd
	}
}

func consoleCmd(r cloud.Resource) tea.Cmd {
	return func() tea.Msg {
		if r.Console == "" {
			return statusMsg{msg: "no console link for this resource", isErr: true}
		}
		if err := openBrowser(r.Console); err != nil {
			return statusMsg{msg: fmt.Sprintf("open failed: %v", err), isErr: true}
		}
		return statusMsg{msg: fmt.Sprintf("opening console for %s …", cloud.Trunc(r.Name, 30))}
	}
}

func copyCmd(s string) tea.Cmd {
	return func() tea.Msg {
		if err := copyText(s); err != nil {
			return statusMsg{msg: fmt.Sprintf("copy failed: %v", err), isErr: true}
		}
		return statusMsg{msg: fmt.Sprintf("copied: %s", cloud.Trunc(s, 40))}
	}
}

// table ----------------------------------------------------------------

func (m *Model) rebuildTable() {
	if m.width == 0 {
		m.width = 120
	}
	vs := m.top()
	if vs == nil {
		m.rows = nil
		return
	}
	rows := cloud.FilterResources(vs.resources, vs.filter)
	rows = cloud.SortResources(rows, vs.sortKey, vs.sortDesc)
	m.rows = rows

	height := m.height - 5
	height = clamp(height, 3, 200)

	keys := unionKeys(rows, 6)
	idTitle := "ID"
	if len(rows) > 0 {
		idTitle = identityColumn(rows[0].Kind)
	}
	tr := table.New(
		table.WithColumns(columnsFor(keys, m.width, idTitle)),
		table.WithRows(rowsFor(rows, keys)),
		table.WithFocused(true),
		table.WithHeight(height),
	)
	tr.SetWidth(m.width)
	tr.SetStyles(tableStyles())
	m.table = tr
}

func unionKeys(rows []cloud.Resource, cap int) []string {
	keys := make([]string, 0, cap)
	for _, r := range rows {
		for _, f := range r.Fields {
			if len(keys) >= cap {
				return keys
			}
			if !contains(keys, f.Key) {
				keys = append(keys, f.Key)
			}
		}
	}
	return keys
}

func columnsFor(keys []string, total int, idTitle string) []table.Column {
	nameW := clamp(total*2/5, 12, 36)
	idW := clamp(total/4, 10, 30)
	rest := total - nameW - idW - len(keys)*2
	extraW := 12
	if len(keys) > 0 {
		extraW = clamp(rest/len(keys), 8, 28)
	}
	cols := []table.Column{{Title: "NAME", Width: nameW}, {Title: idTitle, Width: idW}}
	for _, k := range keys {
		cols = append(cols, table.Column{Title: k, Width: extraW})
	}
	return cols
}

func identityColumn(kind string) string {
	if strings.HasSuffix(kind, "/object") {
		return "SIZE"
	}
	return "ID"
}

func rowsFor(rows []cloud.Resource, keys []string) []table.Row {
	out := make([]table.Row, 0, len(rows))
	for _, r := range rows {
		vals := make(map[string]string, len(r.Fields))
		for _, f := range r.Fields {
			vals[f.Key] = f.Value
		}
		cells := []string{cloud.Trunc(r.Name, 48), cloud.Trunc(r.ID, 32)}
		for _, k := range keys {
			cells = append(cells, cloud.Trunc(orDash(vals[k]), 28))
		}
		out = append(out, table.Row(cells))
	}
	return out
}

func tableStyles() table.Styles {
	s := table.DefaultStyles()
	s.Header = s.Header.BorderStyle(lipgloss.NormalBorder()).BorderBottom(true).Bold(true)
	s.Selected = s.Selected.Bold(false).Foreground(lipgloss.Color("229")).Background(lipgloss.Color("57"))
	return s
}

// view ------------------------------------------------------------------

func (m Model) View() string {
	if m.width == 0 {
		return "starting…"
	}
	switch m.screen {
	case screenDetail:
		return m.detailView()
	case screenHelp:
		return m.helpView()
	case screenAuth:
		return m.authView()
	case screenLog:
		return m.logView()
	case screenBookmarks:
		return m.bookmarksView()
	}
	return m.listView()
}

func (m Model) listView() string {
	accent := accentFor(m.catalogs[m.provIdx].ID)
	rule := lipgloss.NewStyle().Foreground(accent).Render(strings.Repeat("─", m.width))
	return lipgloss.JoinVertical(lipgloss.Left,
		m.topbarView(accent),
		rule,
		m.table.View(),
		m.bottomView(),
	)
}

func (m Model) topbarView(accent lipgloss.Color) string {
	accentStyle := lipgloss.NewStyle().Bold(true).Foreground(accent)
	l1 := accentStyle.Render(" ☁ clouds "+VersionLabel()) + dimStyle.Render("  ")
	for i, cat := range m.catalogs {
		c := accentFor(cat.ID)
		if i == m.provIdx {
			l1 += lipgloss.NewStyle().Bold(true).Foreground(c).Render("● " + cat.ID)
		} else {
			l1 += dimStyle.Foreground(c).Render("○ " + cat.ID)
		}
		if i < len(m.connections) {
			conn := m.connections[i]
			l1 += dimStyle.Render("  ") + connectionBadge(conn)
			if conn.Summary != "" {
				l1 += dimStyle.Render(" " + compactConnectionSummary(conn))
			}
			l1 += dimStyle.Render(" ")
		}
	}
	if m.screen == screenLog {
		return l1 + "\n" + m.logTitleLine(accentStyle)
	}
	vs := m.top()
	l2 := ""
	if vs != nil {
		l2 += accentStyle.Render(vs.title) + dimStyle.Render("  ")
		shown := len(m.rows)
		count := fmt.Sprintf("%d", shown)
		if shown != len(vs.resources) {
			count = fmt.Sprintf("%d/%d", shown, len(vs.resources))
		}
		l2 += dimStyle.Render(fmt.Sprintf("%s resources", count))
		if vs.filter != "" {
			l2 += filterStyle.Render(fmt.Sprintf("   filter: %s", vs.filter))
		}
		if vs.sortKey != "NAME" || vs.sortDesc {
			arrow := "↑"
			if vs.sortDesc {
				arrow = "↓"
			}
			l2 += sortStyle.Render(fmt.Sprintf("   sort: %s %s", vs.sortKey, arrow))
		}
	}
	return l1 + "\n" + l2
}

// logTitleLine is the topbar's second line while following logs.
func (m Model) logTitleLine(accentStyle lipgloss.Style) string {
	f := m.follow
	l2 := accentStyle.Render(f.title) + dimStyle.Render(fmt.Sprintf("  %d lines", len(f.lines)))
	if f.dropped > 0 {
		l2 += dimStyle.Render(fmt.Sprintf(" · %d older dropped", f.dropped))
	}
	switch {
	case f.newCount > 0:
		l2 += filterStyle.Render(fmt.Sprintf("   ↓ %d new — G to resume", f.newCount))
	case f.streaming:
		l2 += okStyle.Render("   ● following")
	default:
		l2 += dimStyle.Render("   ○ stopped")
	}
	return l2
}

func (m Model) bottomView() string {
	if m.mode != modeNormal {
		return m.input.View()
	}
	msg := m.status
	style := lipgloss.NewStyle().Bold(true)
	if m.loading {
		frame := string(spinnerFrames[m.spinIdx%len(spinnerFrames)])
		msg = frame + " " + m.loadMsg
		style = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81"))
	} else if m.statusErr {
		style = errStyle
	}
	hints := "enter detail · a action · g download · f follow logs · e export yaml · b save view · x ssh · X ssm · c auth · o folder · r refresh · p cloud · ? help · q quit"
	switch m.screen {
	case screenLog:
		hints = "G bottom · g top · esc stop following"
	case screenAuth:
		hints = "r recheck connections · esc return · ↑/↓ scroll"
	case screenBookmarks:
		hints = "enter open · x remove · esc return"
	}
	return style.Render(" "+msg+" ") + dimStyle.Render("│ "+hints)
}

func (m Model) detailView() string {
	accent := accentFor(m.catalogs[m.provIdx].ID)
	rule := lipgloss.NewStyle().Foreground(accent).Render(strings.Repeat("─", m.width))
	header := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("51")).Render(cloud.Trunc(m.detail.Name, maxInt(4, m.width-20))) +
		dimStyle.Render("  "+m.detail.Kind)
	return lipgloss.JoinVertical(lipgloss.Left, header, rule, m.viewport.View(), m.bottomView())
}

func (m Model) logView() string {
	accent := accentFor(m.catalogs[m.provIdx].ID)
	rule := lipgloss.NewStyle().Foreground(accent).Render(strings.Repeat("─", m.width))
	return lipgloss.JoinVertical(lipgloss.Left, m.topbarView(accent), rule, m.viewport.View(), m.bottomView())
}

// logText renders the buffer as console text, oldest first: one timestamped
// block per line, long messages wrapped under themselves.
func (m Model) logText() string {
	if len(m.follow.lines) == 0 {
		if m.follow.streaming {
			return dimStyle.Render("no recent lines — waiting for new ones …")
		}
		return dimStyle.Render("no lines received.")
	}
	showOrigin := m.mixedOrigin()
	var b strings.Builder
	for _, ln := range m.follow.lines {
		for _, row := range logRows(ln, m.width, showOrigin) {
			b.WriteString(row)
			b.WriteByte('\n')
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// logRowCount is how many screen rows the lines take at the current width.
func (m Model) logRowCount(lines []cloud.LogLine) int {
	n, showOrigin := 0, m.mixedOrigin()
	for _, ln := range lines {
		n += len(logRows(ln, m.width, showOrigin))
	}
	return n
}

// mixedOrigin reports whether the buffer holds lines from more than one
// stream or log, in which case every line is tagged with where it came from.
func (m Model) mixedOrigin() bool {
	first := ""
	for _, ln := range m.follow.lines {
		if ln.Origin == "" {
			continue
		}
		if first == "" {
			first = ln.Origin
		} else if ln.Origin != first {
			return true
		}
	}
	return false
}

// logRows renders one log line as one or more screen rows: the time, the
// stream or log it came from (when the view mixes several) and a severity
// tag, then the full message wrapped under itself. w is the screen width.
func logRows(ln cloud.LogLine, w int, showOrigin bool) []string {
	var head strings.Builder
	head.WriteString(dimStyle.Render(stamp(ln.Time)) + "  ")
	spare := w - 10 // columns left for the message; tags only while it stays readable
	if showOrigin && ln.Origin != "" && spare >= 62 {
		head.WriteString(dimStyle.Render(fmt.Sprintf("%-16s", cloud.Trunc(ln.Origin, 16))) + "  ")
		spare -= 18
	}
	if ln.Severity != "" && spare >= 32 {
		head.WriteString(sevStyle(ln.Severity).Render(fmt.Sprintf("%-8s", ln.Severity)) + "  ")
		spare -= 10
	}
	prefix := head.String()
	body := lipgloss.NewStyle().Width(maxInt(w-lipgloss.Width(prefix), 1)).Render(cleanLogText(ln.Message))
	rows := strings.Split(body, "\n")
	rows[0] = prefix + rows[0]
	indent := strings.Repeat(" ", lipgloss.Width(prefix))
	for i := 1; i < len(rows); i++ {
		rows[i] = indent + rows[i]
	}
	return rows
}

// stamp renders a log time for the line prefix: just the clock for today's
// lines, the date too for older history. A zero time renders blank.
func stamp(t time.Time) string {
	if t.IsZero() {
		return "        "
	}
	now := time.Now()
	if y, mo, d := t.Local().Date(); y == now.Year() && mo == now.Month() && d == now.Day() {
		return t.Format("15:04:05")
	}
	return t.Format("01-02 15:04:05")
}

// sevStyle colors a Cloud Logging severity tag.
func sevStyle(sev string) lipgloss.Style {
	switch strings.ToUpper(sev) {
	case "ERROR", "CRITICAL", "ALERT", "EMERGENCY":
		return logErrorStyle
	case "WARNING", "NOTICE":
		return logWarnStyle
	case "DEBUG", "DEFAULT":
		return dimStyle
	}
	return lipgloss.NewStyle()
}

// cleanLogText drops control characters other than newlines from a log
// message: escape sequences or carriage returns echoed into a log would
// otherwise corrupt the full-screen layout.
func cleanLogText(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n', r >= 0x20 && r != 0x7f, r > 0x9f:
			return r
		case r == '\t':
			return ' '
		default:
			return -1
		}
	}, s)
}

func (m Model) helpView() string {
	accent := accentFor(m.catalogs[m.provIdx].ID)
	rule := lipgloss.NewStyle().Foreground(accent).Render(strings.Repeat("─", m.width))
	return lipgloss.JoinVertical(lipgloss.Left,
		lipgloss.NewStyle().Bold(true).Render(fmt.Sprintf(" clouds %s — help (esc to go back)", VersionLabel())),
		rule,
		m.viewport.View(),
		m.bottomView(),
	)
}

func (m Model) authView() string {
	accent := accentFor("aws")
	rule := lipgloss.NewStyle().Foreground(accent).Render(strings.Repeat("─", m.width))
	return lipgloss.JoinVertical(lipgloss.Left,
		lipgloss.NewStyle().Bold(true).Foreground(accent).Render(" CONNECT / AUTH  (esc to return)"),
		rule,
		m.viewport.View(),
		m.bottomView(),
	)
}

func connectionBadge(conn providers.ConnectionInfo) string {
	label := strings.ToUpper(conn.Provider) + " "
	style := dimStyle
	switch conn.State {
	case "ready":
		label += "✓"
		style = okStyle
	case "warning":
		label += "!"
		style = filterStyle
	case "setup":
		label += "setup"
		style = errStyle
	case "demo":
		label += "demo"
	}
	return style.Render(label)
}

func (m *Model) setViewportContent(s string) {
	m.viewport.Width = m.width
	m.viewport.Height = clamp(m.height-3, 3, 200)
	m.viewport.SetContent(s)
	m.viewport.GotoTop()
}

// small helpers ---------------------------------------------------------

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func nonEmpty(parts ...string) []string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func index(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return -1
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
