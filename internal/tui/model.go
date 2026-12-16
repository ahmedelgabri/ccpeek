// Package tui is `ccpeek tui`: a live terminal view over the same query
// service and change feed as the web UI.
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
	viewUsage
	viewInsights
	viewCommands
	viewArtifacts
	viewScan
	viewCompare
	viewFind
	viewTail     // a session's page, opened from a list; not in the nav
	viewArtifact // one artifact, opened from Artifacts; not in the nav
)

// nav is the navigation bar, in order; its index+1 is the page's number key.
var nav = []struct {
	view  view
	label string
}{
	{viewOverview, "Overview"},
	{viewSessions, "Projects"},
	{viewUsage, "Usage"},
	{viewInsights, "Insights"},
	{viewCommands, "Commands"},
	{viewArtifacts, "Artifacts"},
	{viewScan, "Scan"},
	{viewCompare, "Compare"},
	{viewFind, "Find"},
}

// Page sizes. The sessions list holds what fits a tall terminal; the tail
// keeps the newest messages, which is what a live view is for.
const (
	sessionsLimit = 100
	tailLimit     = 500
)

// Model is the Bubble Tea model. Build it with New.
type Model struct {
	ctx context.Context
	svc *query.Service

	width, height int
	view          view
	pageScroll    int  // lines scrolled down on a scrolling page
	pendingG      bool // the first g of gg

	archive      archiveState
	overview     overviewData
	recentIndex  int
	activityYear string
	hourly       bool
	weekEnd      string
	week         *query.ActivityWeek
	hour         int
	canvas       *charts.Canvas
	cache        *renderCache

	projects                    []query.Project
	projectList                 cursorList
	projectFocus, projectHidden bool
	showPreview, followNewest   bool
	latest                      *projectPreview
	sessions                    []query.SessionSummary
	cursor                      int
	sessFilter                  sessionFilter
	sessCompact                 bool
	sessScroll                  int  // first list line on screen
	sessMore                    bool // more sessions match than are loaded
	models                      []string
	input                       textInput
	activityDeadline            time.Time

	// The open session's page.
	tail             sessionRef
	transcript       []query.TranscriptMessage
	tailVer          int
	follow           bool
	scroll           int // transcript lines up from its end
	detail           *query.SessionDetail
	tools            []query.ToolCallRow
	toolsLoaded      bool
	traceDetail      *query.ToolCallDetail
	steps            []query.ToolCallRow
	anchor           *int
	anchorPending    bool
	replay           *replayTick
	replaySpeed      int
	changesOnly      bool
	changePath       string
	fromReading      bool
	readingCall      int
	readingLens      int
	expandedActivity map[int]bool
	pendingCall      *int
	branches         []branch
	folded           map[string]bool
	events           []query.EventRow
	context          *query.SessionContext
	sessTab          string
	tabScroll        int // lines down in a tab other than the transcript

	usage      usageFilter
	usageData  usageMsg
	usageIndex int

	insights      insightsFilter
	insightsData  insightsMsg
	inspectEvents bool
	eventList     cursorList

	commands   []query.CommandRow
	cmdFilter  commandsFilter
	cmdList    cursorList
	cmdMore    bool
	cmdPreview []query.CommandRow
	returnView view

	artifacts    []query.ArtifactSummary
	artKinds     []query.KindCount
	artFilter    artifactsFilter
	artList      cursorList
	artMore      bool
	artSource    int
	projectFiles projectFilesMsg
	artOpen      artifactKey
	artPreview   bool
	artReturn    view
	artifact     *query.ArtifactDetail
	artVer       int

	scan     scanMsg
	scanAll  bool
	scanList cursorList

	compareA, compareB sessionRef
	compare            compareMsg

	status   string
	err      error
	lastFeed time.Time
	// Broad refreshes (lists, totals, pages) are throttled; see
	// scheduleBroad. Off-screen pages mark dirty instead of querying while hidden.
	broad, broadArmed                        bool
	dirtyOverview, dirtySessions, dirtyUsage bool
	lastBroad                                time.Time
}

type sessionRef struct{ agent, id string }

// renderCache memoizes expensive word-wrapped lines across Bubble Tea's
// value-receiver Update/View cycles so scrolling never re-sanitizes and
// re-wraps unchanged transcripts or artifacts on every keypress.
type renderCache struct {
	tailVer, tailWidth int
	tailLines          []string
	toolLines          map[int][]int
	activityLines      map[int]int
	prompts            []readingPrompt
	artVer, artWidth   int
	artLines           []string
}

// New builds the model. ctx bounds the feed subscription.
func New(ctx context.Context, svc *query.Service) Model {
	return Model{
		ctx:       ctx,
		svc:       svc,
		follow:    true,
		cmdFilter: commandsFilter{grouped: true},
		usage:     usageFilter{group: "day"},
		insights:  insightsFilter{tab: "errors"},
		canvas:    charts.New(false, 0, 0),
		cache:     &renderCache{},
		status:    "starting…",
	}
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
		ref    sessionRef
		from   int // first seq fetched; -1 = whole tail
		anchor *int
		msgs   []query.TranscriptMessage
	}
	errMsg struct{ err error }
)

// Init loads the first data. The change feed arrives through Follow.
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.loadOverview(), m.loadSessions(), m.loadUsage(), m.loadModels())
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
// tailLimit messages when from < 0, otherwise everything from seq from
// (rewound to the preceding loaded group's leader so timeline grouping stays
// continuous across live appends).
func (m Model) loadTail(ref sessionRef, from int) tea.Cmd {
	if m.anchor == nil && from >= 0 && len(m.transcript) > 0 {
		for i := len(m.transcript) - 1; i >= 0; i-- {
			if m.transcript[i].Seq < from {
				if t := m.transcript[i].Timeline; t != nil && t.Group < from {
					from = t.Group
				}
				break
			}
		}
	}
	return func() tea.Msg {
		start := from
		if m.anchor != nil {
			start, from = *m.anchor, -1
		} else if start < 0 {
			count, err := m.svc.SessionMessageCount(m.ctx, ref.agent, ref.id)
			if err != nil {
				return errMsg{err}
			}
			start = max(0, count-tailLimit)
		}
		msgs, err := m.svc.Transcript(m.ctx, ref.agent, ref.id, query.TranscriptOptions{FromSeq: start, Thinking: true, Timeline: true, Limit: query.TranscriptLimit.Max})
		if err != nil {
			return errMsg{err}
		}
		return transcriptMsg{ref: ref, from: from, msgs: msgs, anchor: m.anchor}
	}
}
