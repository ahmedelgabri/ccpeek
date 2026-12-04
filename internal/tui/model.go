// Package tui is `ccpeek tui`: a live terminal view over the same query
// service and change feed as the web UI (docs/live-plan.md, part 2).
//
// Three views — active sessions, the selected session's live tail, and a
// cost meter. Every refresh is driven by the change feed, so the screen
// moves when the archive does, whichever process indexed the change.
package tui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ahmedelgabri/ccpeek/internal/query"
	"github.com/ahmedelgabri/ccpeek/internal/tui/charts"
)

type view int

const (
	viewOverview view = iota
	viewSessions
	viewCost
	viewTail // a session's page, opened from a list; not in the nav
)

// nav is the sidebar, in order; its index+1 is the page's number key.
var nav = []struct {
	view  view
	label string
}{
	{viewOverview, "Overview"},
	{viewSessions, "Sessions"},
	{viewCost, "Usage"},
}

// Page sizes. The sessions list holds what fits a tall terminal; the tail
// keeps the newest messages, which is what a live view is for.
const (
	sessionsLimit = 100
	tailLimit     = 500
	costDays      = 14
)

// Model is the Bubble Tea model. Build it with New.
type Model struct {
	ctx context.Context
	svc *query.Service

	width, height int
	view          view
	pageScroll    int  // lines scrolled down on a scrolling page
	pendingG      bool // the first g of gg

	overview overviewData
	canvas   *charts.Canvas

	sessions   []query.SessionSummary
	cursor     int
	sessFilter sessionFilter
	sessScroll int  // first list line on screen
	sessMore   bool // more sessions match than are loaded
	models     []string
	input      textInput
	// changedAt marks sessions the feed touched while the TUI was open.
	changedAt map[string]time.Time

	// The open session's page.
	tail       sessionRef
	transcript []query.TranscriptMessage
	follow     bool
	scroll     int // transcript lines up from its end
	detail     *query.SessionDetail
	tools      []query.ToolCallRow
	events     []query.EventRow
	context    *query.SessionContext
	sessTab    string
	tabScroll  int // lines down in a tab other than the transcript

	today  *query.UsageRow
	block  *query.BlockRow
	days   []query.UsageRow
	charts chartRenderer

	status   string
	err      error
	lastFeed time.Time
}

type sessionRef struct{ agent, id string }

func (r sessionRef) key() string { return r.agent + "\x00" + r.id }

// New builds the model. ctx bounds the feed subscription.
func New(ctx context.Context, svc *query.Service) Model {
	return Model{
		ctx:       ctx,
		svc:       svc,
		changedAt: map[string]time.Time{},
		follow:    true,
		charts:    textCharts{},
		canvas:    charts.New(false, 0, 0),
		status:    "starting…",
	}
}

// WithCharts swaps the chart renderer (the Kitty graphics one, when the
// terminal supports it).
func (m Model) WithCharts(c chartRenderer) Model {
	m.charts = c
	return m
}

// WithCanvas sets the chart canvas (the Kitty-capable one, when the
// terminal supports images).
func (m Model) WithCanvas(c *charts.Canvas) Model {
	m.canvas = c
	return m
}

// StatusMsg replaces the status line: indexing role, progress, warnings.
type StatusMsg string

// Messages the model sends itself.
type (
	feedMsg       query.Feed
	transcriptMsg struct {
		ref  sessionRef
		from int // first seq fetched; -1 = whole tail
		msgs []query.TranscriptMessage
	}
	costMsg struct {
		today *query.UsageRow
		block *query.BlockRow
		days  []query.UsageRow
	}
	errMsg struct{ err error }
)

// Init loads the first data. The change feed arrives through Follow.
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.loadOverview(), m.loadSessions(), m.loadCost(), m.loadModels())
}

// Follow sends every change-feed batch to the program (pass its Send)
// until ctx ends. It runs outside the model, as Bubble Tea expects of a
// stream: a command blocked on a channel is a goroutine nobody owns. It
// starts at the head, because the model's first loads show everything
// already in the archive.
func Follow(ctx context.Context, svc *query.Service, send func(tea.Msg)) error {
	head, err := svc.FeedHead(ctx)
	if err != nil {
		return err
	}
	return svc.Follow(ctx, head, func(f query.Feed) error {
		send(feedMsg(f))
		return nil
	})
}

// loadTail fetches the selected session's transcript: the newest
// tailLimit messages when from < 0, otherwise everything from seq from.
func (m Model) loadTail(ref sessionRef, from int) tea.Cmd {
	return func() tea.Msg {
		start := from
		if start < 0 {
			detail, err := m.svc.Session(m.ctx, ref.agent, ref.id)
			if err != nil {
				return errMsg{err}
			}
			start = max(0, detail.Messages-tailLimit)
		}
		msgs, err := m.svc.Transcript(m.ctx, ref.agent, ref.id, query.TranscriptOptions{FromSeq: start, Limit: query.TranscriptLimit.Max})
		if err != nil {
			return errMsg{err}
		}
		return transcriptMsg{ref: ref, from: from, msgs: msgs}
	}
}

func (m Model) loadCost() tea.Cmd {
	return func() tea.Msg {
		now := time.Now().UTC()
		days, err := m.svc.Usage(m.ctx, query.UsageFilter{
			GroupBy: "day",
			Since:   now.AddDate(0, 0, -(costDays - 1)).Format("2006-01-02"),
			Until:   now.Format("2006-01-02"),
		})
		if err != nil {
			return errMsg{err}
		}
		out := costMsg{days: days}
		for i := range days {
			if days[i].Group == now.Format("2006-01-02") {
				out.today = &days[i]
			}
		}
		blocks, err := m.svc.Blocks(m.ctx, "", 1)
		if err != nil {
			return errMsg{err}
		}
		if len(blocks) > 0 && blocks[0].Active {
			out.block = &blocks[0]
		}
		return out
	}
}
