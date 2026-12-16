package tui

import (
	"slices"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/query"
)

// Update handles keys, window size, data arrivals and the change feed.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		wasNarrow := m.bodyWidth() < commandPreviewWidth
		m.width, m.height = msg.Width, msg.Height
		if m.view == viewCommands && wasNarrow && m.bodyWidth() >= commandPreviewWidth {
			return m, m.previewCommands()
		}
		return m, nil
	case tea.KeyMsg:
		if m.view == viewTail && m.tracing() && msg.String() == "+" {
			m.replaySpeed = max(m.replaySpeed, 1) * 2
			if m.replaySpeed > 4 {
				m.replaySpeed = 1
			}
			if m.replay != nil {
				return m.scheduleReplay()
			}
			return m, nil
		}
		if m.view == viewTail && m.tracing() && msg.String() == " " {
			if m.replay != nil {
				m.replay = nil
				return m, nil
			}
			if m.tabScroll >= len(m.traceRows())-1 {
				m.tabScroll = 0
			}
			return m.scheduleReplay()
		}
		m.replay = nil
		return m.key(msg)
	case *replayTick:
		if msg != m.replay {
			return m, nil
		}
		rows := m.traceRows()
		m.tabScroll = min(msg.next, max(0, len(rows)-1))
		m, cmd := m.scheduleReplay()
		if m.sessTab == "files" && len(rows) > 0 {
			cmd = tea.Batch(cmd, m.inspectCall(rows[m.tabScroll].Seq))
		}
		return m, cmd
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
		m.err = nil
		if m.showPreview && !m.followNewest && m.cursor < len(m.sessions) {
			selected := m.sessions[m.cursor]
			for i, s := range msg.rows {
				if s.Agent == selected.Agent && s.ID == selected.ID {
					m.cursor = i
					break
				}
			}
		}
		m.sessions = msg.rows
		m.sessMore = len(msg.rows) == msg.limit && msg.limit < query.SessionsLimit.Max
		m.cursor = min(m.cursor, max(0, len(m.sessions)-1))
		m.keepCursorVisible()
		if m.showPreview && m.view == viewSessions {
			m, expiry := m.scheduleActivityExpiry()
			preview := m.loadPreview()
			return m, tea.Batch(expiry, preview)
		}
		return m.scheduleActivityExpiry()
	case previewLoaded:
		if m.latest == msg.request {
			m.latest = &msg.data
		}
		return m, nil
	case activityExpired:
		if !time.Time(msg).Equal(m.activityDeadline) {
			return m, nil
		}
		m.activityDeadline = time.Time{}
		if m.view == viewSessions {
			m.keepCursorVisible()
		}
		return m.scheduleActivityExpiry()
	case modelsMsg:
		m.models = msg
		return m, nil
	case transcriptMsg:
		if msg.ref != m.tail || msg.anchor != m.anchor {
			return m, nil // the reader moved on to another session
		}
		m.err = nil
		if m.anchor != nil {
			m.transcript, m.follow = msg.msgs, false
			m.tailVer++
			m.alignAnchorScroll()
			if m.toolsLoaded {
				m.anchorPending = false
			}
			return m, nil
		}
		if !m.follow {
			before := len(m.tailLines())
			m.transcript = mergeTail(m.transcript, msg.from, msg.msgs)
			m.tailVer++
			// Scroll counts lines up from the end: grow it with the tail so
			// the lines the reader is on stay on screen.
			m.scroll = max(0, m.scroll+len(m.tailLines())-before)
		} else {
			m.transcript = mergeTail(m.transcript, msg.from, msg.msgs)
			m.tailVer++
		}
		return m, nil
	case detailMsg:
		if msg.ref == m.tail {
			m.err = nil
			m.detail = msg.detail
			if m.view == viewTail && m.sessTab == "subagents" {
				return m.previewBranch()
			}
		}
		return m, nil
	case toolsMsg:
		if msg.ref == m.tail {
			m.tools = msg.rows
			m.toolsLoaded = true
			m.traceDetail = nil
			m.tailVer++
			if m.anchor != nil && m.anchorPending && len(m.transcript) > 0 {
				m.alignAnchorScroll()
				m.anchorPending = false
			}
			if m.pendingCall != nil && m.sessTab == "trace" {
				seq := *m.pendingCall
				m.pendingCall = nil
				for i, t := range m.tools {
					if t.Seq == seq {
						m.tabScroll = i
						return m, m.inspectCall(seq)
					}
				}
			}
		}
		return m, nil
	case promptJump:
		if m.view == viewTail && m.sessTab == "transcript" && msg.ref == m.tail && msg.anchor == m.anchor && msg.seq >= 0 {
			return m.jumpTo(msg.seq)
		}
		return m, nil
	case replayMsg:
		if m.tail == msg.ref {
			m.steps = msg.steps
			if m.sessTab == "replay" {
				m.tabScroll = min(m.tabScroll, max(0, len(m.steps)-1))
			}
		}
		return m, nil
	case traceDetailMsg:
		rows := m.traceRows()
		if m.tail == msg.ref && m.tracing() && m.tabScroll < len(rows) && rows[m.tabScroll].Seq == msg.seq {
			m.traceDetail, m.err = msg.detail, msg.err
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
	case projectFilesMsg:
		if msg.path == m.sessFilter.project {
			m.projectFiles = msg
		}
		return m, nil
	case projectsMsg:
		path := m.sessFilter.project
		if m.projectFocus {
			if options := m.projectOptions(); m.projectList.cursor < len(options) {
				path = options[m.projectList.cursor].Path
			}
		}
		m.projects = msg
		m.selectProjectPath(path)
		return m.scheduleActivityExpiry()
	case hitsMsg:
		a := &m.archive
		if m.view == viewFind && a.query == msg.text && a.project == msg.project && a.agent == msg.agent {
			m.err = msg.err
			if msg.err != nil {
				return m, nil
			}
			a.result = msg.result
			return m.filterHits()
		}
		return m, nil
	case previewMsg:
		if m.archive.request == msg.request && m.view == msg.request.page {
			m.archive.preview = msg.lines
		}
		return m, nil
	case weekMsg:
		if m.hourly && msg.until == m.weekEnd {
			m.err = nil
			m.week = msg.week
			if m.hour < 0 || m.week.Hours[m.hour/24][m.hour%24] == 0 {
				m.hour = m.nextHour(-1)
			}
		}
		return m, nil
	case overviewMsg:
		m.err = nil
		m.overview = overviewData(msg)
		return m.scheduleActivityExpiry()
	case insightsMsg:
		if msg.filter == m.insights {
			m.err = nil
			m.insightsData = msg
			m.eventList.move(noMotion, len(msg.events), m.previewPage())
			if len(msg.events) == 0 {
				m.inspectEvents = false
			}
		}
		return m, nil
	case commandsMsg:
		if msg.preview {
			f := m.cmdFilter
			if m.cmdList.cursor < len(m.commands) && f.sameAs == 0 {
				f.sameAs = m.commands[m.cmdList.cursor].RunID
				if f == msg.filter {
					m.cmdPreview = msg.rows
				}
			}
			return m, nil
		}
		if msg.filter == m.cmdFilter {
			m.err = nil
			m.commands = msg.rows
			m.cmdMore = len(msg.rows) == msg.limit && msg.limit < query.CommandsLimit.Max
			m.cmdList.move(noMotion, len(m.commands), max(1, (m.bodyHeight()-4)/commandRowLines))
			m.cmdPreview = nil
			return m, m.previewCommands()
		}
		return m, nil
	case artifactsMsg:
		if msg.filter == m.artFilter {
			m.err = nil
			m.artifacts, m.artKinds = msg.rows, msg.kinds
			maxArt := query.ArtifactsLimit.Max
			m.artMore = len(msg.rows) == msg.limit && (maxArt <= 0 || msg.limit < maxArt)
			m.artList.move(noMotion, len(m.artifacts), m.artifactsPage())
			if m.view == viewArtifacts && m.artPreview {
				cmd := m.previewArtifact()
				return m, cmd
			}
		}
		return m, nil
	case artifactMsg:
		if msg.key == m.artOpen {
			m.err = nil
			m.artifact = msg.detail
			m.artVer++
		}
		return m, nil
	case scanMsg:
		m.err = nil
		m.scan = msg
		m.scanList.move(noMotion, len(m.shownFindings()), m.scanPage())
		return m, nil
	case scanIgnoredMsg:
		m.err = nil
		return m, m.loadScan()
	case compareMsg:
		if msg.refA == m.compareA && msg.refB == m.compareB {
			m.err = nil
			m.compare = msg
		}
		return m, nil
	case usageMsg:
		if msg.filter == m.usage {
			m.err = nil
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
	if m.input.active && (m.view == viewSessions || m.view == viewCommands || m.view == viewFind) {
		return m.keyInput(msg.String())
	}
	switch msg.String() {
	case "P":
		return m.enterPage(viewSessions)
	case "F":
		return m.enterPage(viewFind)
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
		m.err = nil
		m.dirtyOverview, m.dirtySessions, m.dirtyUsage = false, false, false
		cmds := []tea.Cmd{m.loadOverview(), m.loadSessions(), m.loadUsage(), m.pageLoad()}
		if m.view == viewTail && m.tail.id != "" {
			cmds = append(cmds, m.reloadSession(-1))
		} else if m.view == viewArtifact && m.artOpen.name != "" {
			cmds = append(cmds, m.loadArtifact(query.ArtifactSummary{
				Agent: m.artOpen.agent, Kind: m.artOpen.kind, Name: m.artOpen.name,
			}))
		}
		return m, tea.Batch(cmds...)
	}
	mo := m.motionFor(msg.String())
	switch m.view {
	case viewOverview:
		if msg.String() == "d" {
			m.hourly = !m.hourly
			m.pageScroll = 0
			if m.hourly {
				return m.loadWeek("")
			}
			return m, nil
		}
		if !m.hourly && m.overview.stats != nil {
			switch msg.String() {
			case "left", "[", "right", "]", "0":
				years, i := m.activityYears()
				if len(years) == 0 {
					return m, nil
				}
				switch msg.String() {
				case "left", "[":
					i = max(0, i-1)
				case "right", "]":
					i = min(len(years)-1, i+1)
				case "0":
					i = len(years) - 1
				}
				m.activityYear = years[i]
				if i == len(years)-1 {
					m.activityYear = ""
				}
				m.pageScroll = 0
				return m, nil
			}
		}
		if m.hourly && m.week != nil {
			switch msg.String() {
			case "[", "]":
				end, _ := time.Parse(time.DateOnly, m.week.Until)
				days := 7
				if msg.String() == "[" {
					days = -7
				}
				return m.loadWeek(end.AddDate(0, 0, days).Format(time.DateOnly))
			case "0":
				return m.loadWeek("")
			case "h", "l":
				step := 1
				if msg.String() == "h" {
					step = -1
				}
				m.hour = m.nextHour(step)
				m.pageScroll = 0
				return m, nil
			case "enter", "D", "W":
				during := m.week.Since + ".." + m.week.Until
				if msg.String() != "W" {
					if m.hour < 0 {
						return m, nil
					}
					during = m.hourKey()
					if msg.String() == "D" {
						during = during[:10]
					}
				}
				m.sessFilter = sessionFilter{during: during, subagents: true}
				m.cursor, m.sessScroll = 0, 0
				m.dirtySessions = true
				return m.enterPage(viewSessions)
			}
		}
		switch msg.String() {
		case "n", "N", "t", "enter":
			return m.recentKey(msg.String())
		}
		m.scrollPage(mo, m.viewOverview)
	case viewFind:
		return m.keyArchive(msg.String(), mo)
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
		m.scrollPage(mo, m.viewCompare)
		return m.keyCompare(msg.String())
	}
	return m, nil
}

// enterPage switches to a page and loads its data fresh: pages beyond
// the first three load only when opened, and the first three reload lazily
// if a broad refresh arrived while they were off-screen.
func (m Model) enterPage(v view) (Model, tea.Cmd) {
	m.view, m.pageScroll, m.err = v, 0, nil
	if v != viewTail {
		m.tail, m.anchor, m.anchorPending, m.pendingCall, m.replay = sessionRef{}, nil, false, nil, nil
	}
	m.input = textInput{}
	m.projectFocus = false
	m.showPreview, m.followNewest, m.latest = false, false, nil
	if v == viewSessions {
		m.selectProjectPath(m.sessFilter.project)
	}
	if v == viewFind {
		m.archive = archiveState{}
		m.input.active = true
	}
	switch v {
	case viewOverview:
		if m.dirtyOverview {
			m.dirtyOverview = false
			return m, m.loadOverview()
		}
		return m.scheduleActivityExpiry()
	case viewSessions:
		if m.dirtySessions {
			m.dirtySessions = false
			return m, m.loadSessions()
		}
		return m.scheduleActivityExpiry()
	case viewUsage:
		if m.dirtyUsage {
			m.dirtyUsage = false
			return m, m.loadUsage()
		}
	}
	return m, m.pageLoad()
}

// pageLoad is the open page's own load, for the pages that load on entry.
func (m Model) pageLoad() tea.Cmd {
	switch m.view {
	case viewFind:
		return m.loadArchive()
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

func (m *Model) alignAnchorScroll() {
	m.scroll = max(0, len(m.tailLines())-m.sessionBodyHeight())
	if m.pendingCall != nil && m.sessTab == "transcript" {
		if !m.toolsLoaded {
			return
		}
		for line, calls := range m.cache.toolLines {
			if slices.Contains(calls, m.readingCall) {
				m.scroll = max(0, m.scroll-line+1)
				break
			}
		}
		m.pendingCall = nil
	}
}

// applyFeed turns one feed batch into the reloads it calls for. The list
// and cost reloads are cheap queries; the tail fetches only the changed
// suffix of the session on screen.
func (m Model) applyFeed(f query.Feed) (tea.Model, tea.Cmd) {
	m.lastFeed = time.Now()
	watching := m.view == viewTail && m.tail.id != ""
	if f.Reset {
		m.broad = true
		var cmd tea.Cmd
		if watching {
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
			if !watching || ref != m.tail {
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
			if watching {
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

// broadRefresh reloads only the active page and marks off-screen eager
// pages dirty so they reload on entry instead of firing every aggregate
// query every 3 seconds while hidden.
func (m Model) broadRefresh() (Model, tea.Cmd) {
	now := time.Now()
	m.broad, m.broadArmed, m.lastBroad = false, false, now
	m.dirtyOverview, m.dirtySessions, m.dirtyUsage = true, true, true
	switch m.view {
	case viewOverview:
		m.dirtyOverview = false
		return m, m.loadOverview()
	case viewSessions:
		m.dirtySessions = false
		return m, m.loadSessions()
	case viewUsage:
		m.dirtyUsage = false
		return m, m.loadUsage()
	default:
		return m, m.pageLoad()
	}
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
