package tui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/query"
)

// Update handles keys, window size, data arrivals and the change feed.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case tea.KeyMsg:
		return m.key(msg)
	case StatusMsg:
		m.status = string(msg)
		return m, nil
	case errMsg:
		m.err = msg.err
		return m, nil
	case sessionsMsg:
		if msg.filter != m.sessFilter {
			return m, nil // answers a filter the reader already changed
		}
		m.sessions = msg.rows
		m.sessMore = len(msg.rows) == msg.limit && msg.limit < query.SessionsLimit.Max
		m.cursor = min(m.cursor, max(0, len(m.sessions)-1))
		m.keepCursorVisible()
		return m, nil
	case modelsMsg:
		m.models = msg
		return m, nil
	case transcriptMsg:
		if msg.ref != m.tail {
			return m, nil // the reader moved on to another session
		}
		before := len(m.tailLines())
		m.transcript = mergeTail(m.transcript, msg.from, msg.msgs)
		if !m.follow {
			// Scroll counts lines up from the end: grow it with the tail so
			// the lines the reader is on stay on screen.
			m.scroll = max(0, m.scroll+len(m.tailLines())-before)
		}
		return m, nil
	case detailMsg:
		if msg.ref == m.tail {
			m.detail = msg.detail
		}
		return m, nil
	case toolsMsg:
		if msg.ref == m.tail {
			m.tools = msg.rows
		}
		return m, nil
	case eventsMsg:
		if msg.ref == m.tail {
			m.events = msg.rows
		}
		return m, nil
	case contextMsg:
		if msg.ref == m.tail {
			m.context = msg.ctx
		}
		return m, nil
	case overviewMsg:
		m.overview = overviewData(msg)
		return m, nil
	case insightsMsg:
		if msg.filter == m.insights {
			m.insightsData = msg
		}
		return m, nil
	case commandsMsg:
		if msg.filter == m.cmdFilter {
			m.commands = msg.rows
			m.cmdMore = len(msg.rows) == msg.limit && msg.limit < query.CommandsLimit.Max
			m.cmdList.move(noMotion, len(m.commands), max(1, (m.bodyHeight()-4)/commandRowLines))
		}
		return m, nil
	case artifactsMsg:
		if msg.filter == m.artFilter {
			m.artifacts, m.artKinds = msg.rows, msg.kinds
			m.artMore = len(msg.rows) == msg.limit
			m.artList.move(noMotion, len(m.artifacts), m.artifactsPage())
		}
		return m, nil
	case artifactMsg:
		m.artifact = msg.detail
		return m, nil
	case scanMsg:
		m.scan = msg
		m.scanList.move(noMotion, len(m.shownFindings()), m.scanPage())
		return m, nil
	case scanIgnoredMsg:
		return m, m.loadScan()
	case compareMsg:
		m.compare = msg
		return m, nil
	case usageMsg:
		if msg.filter == m.usage {
			m.usageData = msg
		}
		return m, nil
	case feedMsg:
		return m.applyFeed(query.Feed(msg))
	case broadTickMsg:
		return m.broadRefresh()
	}
	return m, nil
}

func (m Model) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// While a filter is typed, every key is text.
	if m.input.active && (m.view == viewSessions || m.view == viewCommands) {
		return m.keyInput(msg.String())
	}
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "tab", "shift+tab":
		at := 0
		for i, n := range nav {
			if n.view == m.view {
				at = i
			}
		}
		step := 1
		if msg.String() == "shift+tab" {
			step = len(nav) - 1
		}
		return m.enterPage(nav[(at+step)%len(nav)].view)
	case "1", "2", "3", "4", "5", "6", "7", "8":
		return m.enterPage(nav[msg.String()[0]-'1'].view)
	case "r":
		cmds := []tea.Cmd{m.loadOverview(), m.loadSessions(), m.loadUsage(), m.pageLoad()}
		if m.tail.id != "" {
			cmds = append(cmds, m.loadTail(m.tail, -1))
		}
		return m, tea.Batch(cmds...)
	}
	mo := m.motionFor(msg.String())
	page := m.bodyHeight()
	switch m.view {
	case viewOverview:
		switch mo {
		case toTop:
			m.pageScroll = 0
		case toBottom:
			m.pageScroll = 1 << 30 // View clamps the far end; it knows the page height
		default:
			m.pageScroll = max(0, min(m.pageScroll, m.overviewMaxScroll())+mo.step(page))
		}
	case viewSessions:
		return m.keySessions(msg.String(), mo)
	case viewTail:
		return m.keySession(msg.String(), mo)
	case viewUsage:
		return m.keyUsage(msg.String(), mo)
	case viewInsights:
		return m.keyInsights(msg.String(), mo)
	case viewCommands:
		return m.keyCommands(msg.String(), mo)
	case viewArtifacts:
		return m.keyArtifacts(msg.String(), mo)
	case viewArtifact:
		return m.keyArtifact(msg.String(), mo)
	case viewScan:
		return m.keyScan(msg.String(), mo)
	case viewCompare:
		m.pageScroll = scrollPage(m.pageScroll, mo, m.bodyHeight(), m.viewCompare(m.bodyWidth()))
		return m.keyCompare(msg.String())
	}
	return m, nil
}

// enterPage switches to a page and loads its data fresh: pages beyond
// the first three load only when opened.
func (m Model) enterPage(v view) (Model, tea.Cmd) {
	m.view, m.pageScroll = v, 0
	return m, m.pageLoad()
}

// pageLoad is the open page's own load, for the pages that load on entry.
func (m Model) pageLoad() tea.Cmd {
	switch m.view {
	case viewInsights:
		return m.loadInsights()
	case viewCommands:
		return m.loadCommands(max(commandsPage, min(len(m.commands), query.CommandsLimit.Max)))
	case viewArtifacts:
		return m.loadArtifacts(max(artifactsPage, len(m.artifacts)))
	case viewScan:
		return m.loadScan()
	case viewCompare:
		return m.loadCompare()
	}
	return nil
}

// applyFeed turns one feed batch into the reloads it calls for. The list
// and cost reloads are cheap queries; the tail fetches only the changed
// suffix of the session on screen.
func (m Model) applyFeed(f query.Feed) (tea.Model, tea.Cmd) {
	m.lastFeed = time.Now()
	if f.Reset {
		m.broad = true
		var cmd tea.Cmd
		if m.tail.id != "" {
			cmd = m.reloadSession(-1)
		}
		return m, tea.Batch(cmd, m.scheduleBroad())
	}
	tailFrom := -2 // no tail change
	for _, c := range f.Changes {
		// Every kind changes something a list, a total or a page shows.
		m.broad = true
		switch c.Kind {
		case db.ChangeSessionTail, db.ChangeSessionUpdate, db.ChangeSessionRemove:
			ref := sessionRef{c.Agent, c.Session}
			m.changedAt[ref.key()] = m.lastFeed
			if ref != m.tail {
				continue
			}
			switch {
			case c.Kind == db.ChangeSessionTail && c.FromSeq != nil && tailFrom != -1:
				if tailFrom == -2 || *c.FromSeq < tailFrom {
					tailFrom = *c.FromSeq
				}
			default:
				tailFrom = -1 // reload the whole tail
			}
		case db.ChangePricing:
			// New prices change every cost, the open session's included.
			if m.tail.id != "" {
				tailFrom = -1
			}
		}
	}
	var cmd tea.Cmd
	if tailFrom != -2 {
		// The session the reader watches refreshes at once.
		cmd = m.reloadSession(tailFrom)
	}
	return m, tea.Batch(cmd, m.scheduleBroad())
}

// broadInterval is how often lists, totals and pages refresh at most, as
// in the web UI (BROAD_FLUSH_MS in ui/src/live.ts): during a first index
// pass the feed changes several times a second for minutes, and the
// aggregates behind those views are the expensive queries.
const broadInterval = 3 * time.Second

type broadTickMsg struct{}

// scheduleBroad arms one broad refresh, at once if the last one is old
// enough, otherwise when the interval has passed.
func (m *Model) scheduleBroad() tea.Cmd {
	if !m.broad || m.broadArmed {
		return nil
	}
	m.broadArmed = true
	wait := time.Until(m.lastBroad.Add(broadInterval))
	if wait <= 0 {
		return func() tea.Msg { return broadTickMsg{} }
	}
	return tea.Tick(wait, func(time.Time) tea.Msg { return broadTickMsg{} })
}

// broadRefresh reloads everything a change can touch outside the open
// session.
func (m Model) broadRefresh() (Model, tea.Cmd) {
	m.broad, m.broadArmed, m.lastBroad = false, false, time.Now()
	return m, tea.Batch(m.loadOverview(), m.loadSessions(), m.loadUsage(), m.pageLoad())
}

// mergeTail swaps a fetched suffix into the loaded transcript: rows from
// the first fetched seq on are replaced, earlier ones kept. from < 0 means
// the fetch is the whole tail.
func mergeTail(loaded []query.TranscriptMessage, from int, fetched []query.TranscriptMessage) []query.TranscriptMessage {
	if from < 0 {
		return fetched
	}
	out := make([]query.TranscriptMessage, 0, len(loaded)+len(fetched))
	for _, msg := range loaded {
		if msg.Seq < from {
			out = append(out, msg)
		}
	}
	out = append(out, fetched...)
	if len(out) > tailLimit {
		out = out[len(out)-tailLimit:]
	}
	return out
}
