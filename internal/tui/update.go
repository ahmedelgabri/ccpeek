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
	case overviewMsg:
		m.overview = overviewData(msg)
		return m, nil
	case costMsg:
		m.today, m.block, m.days = msg.today, msg.block, msg.days
		return m, nil
	case feedMsg:
		return m.applyFeed(query.Feed(msg))
	}
	return m, nil
}

func (m Model) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// While a filter is typed, every key is text.
	if m.view == viewSessions && m.input.active {
		return m.keySessions(msg.String(), noMotion)
	}
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "tab", "shift+tab":
		step := 1
		if msg.String() == "shift+tab" {
			step = len(nav) - 1
		}
		at := 0
		for i, n := range nav {
			if n.view == m.view {
				at = i
			}
		}
		m.view, m.pageScroll = nav[(at+step)%len(nav)].view, 0
	case "1", "2", "3":
		m.view, m.pageScroll = nav[msg.String()[0]-'1'].view, 0
	case "esc":
		if m.view == viewTail {
			m.view = viewSessions
		}
	case "r":
		cmds := []tea.Cmd{m.loadOverview(), m.loadSessions(), m.loadCost()}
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
		// scroll counts lines up from the end, so down is negative.
		top := max(0, len(m.tailLines())-(page-1))
		switch mo {
		case toTop:
			m.scroll = top
		case toBottom:
			m.scroll = 0
		default:
			m.scroll = max(0, min(top, m.scroll-mo.step(page-1)))
		}
		if msg.String() == "f" {
			m.follow = !m.follow
		}
		// Scrolling back up is reading history: stop following until the
		// reader returns to the end.
		if m.scroll > 0 {
			m.follow = false
		} else if mo == toBottom {
			m.follow = true
		}
	}
	return m, nil
}

// openSession shows one session's page.
func (m Model) openSession(ref sessionRef) (Model, tea.Cmd) {
	m.tail = ref
	m.transcript, m.scroll, m.follow = nil, 0, true
	m.view = viewTail
	return m, m.loadTail(ref, -1)
}

// applyFeed turns one feed batch into the reloads it calls for. The list
// and cost reloads are cheap queries; the tail fetches only the changed
// suffix of the session on screen.
func (m Model) applyFeed(f query.Feed) (tea.Model, tea.Cmd) {
	m.lastFeed = time.Now()
	var cmds []tea.Cmd
	if f.Reset {
		cmds = append(cmds, m.loadOverview(), m.loadSessions(), m.loadCost())
		if m.tail.id != "" {
			cmds = append(cmds, m.loadTail(m.tail, -1))
		}
		return m, tea.Batch(cmds...)
	}
	sessions, cost := false, false
	tailFrom := -2 // no tail change
	for _, c := range f.Changes {
		switch c.Kind {
		case db.ChangeSessionTail, db.ChangeSessionUpdate, db.ChangeSessionRemove:
			sessions = true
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
		case db.ChangeAggregates:
			cost, sessions = true, true
		}
	}
	if sessions || cost {
		cmds = append(cmds, m.loadOverview())
	}
	if sessions {
		cmds = append(cmds, m.loadSessions())
	}
	if cost {
		cmds = append(cmds, m.loadCost())
	}
	if tailFrom != -2 {
		cmds = append(cmds, m.loadTail(m.tail, tailFrom))
	}
	return m, tea.Batch(cmds...)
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
