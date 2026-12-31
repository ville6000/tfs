package tui

import (
	"context"
	"strconv"
	"sync"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/ville6000/tfs/internal/domain"
	"github.com/ville6000/tfs/internal/ui"
)

// HomeSources load the home screen. Each source fills its sections on its own, so a failing or
// slow one never holds up the others.
type HomeSources struct {
	// PullRequests fills both the reviews waiting for the user and their own pull requests.
	PullRequests func(context.Context) (domain.MyPullRequests, error)
	Approvals    func(context.Context) ([]domain.ReleaseApproval, error)
	Builds       func(context.Context) ([]domain.Build, error)
	WorkItems    func(context.Context) ([]domain.WorkItem, error)
}

// Load reads every source at once, for static output. A source that fails leaves its sections
// empty, with its error under the section's JSON name.
func (s HomeSources) Load(ctx context.Context, project string) domain.Home {
	// Empty sections are empty lists in JSON, not null.
	h := domain.Home{Project: project, ReviewRequests: []domain.ReviewRequest{}, Approvals: []domain.ReleaseApproval{},
		PullRequests: []domain.PullRequest{}, Builds: []domain.Build{}, WorkItems: []domain.WorkItem{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	run := func(name string, load func() error) {
		wg.Go(func() {
			if err := load(); err != nil {
				mu.Lock()
				defer mu.Unlock()
				if h.Errors == nil {
					h.Errors = map[string]string{}
				}
				h.Errors[name] = err.Error()
			}
		})
	}
	run("pullRequests", func() error {
		prs, err := s.PullRequests(ctx)
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		h.ReviewRequests = append(h.ReviewRequests, prs.ToReview...)
		h.PullRequests = append(h.PullRequests, prs.Created...)
		if prs.Note != "" {
			h.Notes = append(h.Notes, prs.Note)
		}
		return nil
	})
	run("approvals", func() error {
		as, err := s.Approvals(ctx)
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		h.Approvals = append(h.Approvals, as...)
		return nil
	})
	run("builds", func() error {
		bs, err := s.Builds(ctx)
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		h.Builds = append(h.Builds, bs...)
		return nil
	})
	run("workItems", func() error {
		ws, err := s.WorkItems(ctx)
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		h.WorkItems = append(h.WorkItems, ws...)
		return nil
	})
	wg.Wait()
	return h
}

// homeSource identifies one of the HomeSources.
type homeSource int

const (
	sourcePullRequests homeSource = iota
	sourceApprovals
	sourceBuilds
	sourceWorkItems
)

// The sections, in the order they are shown: pull requests first, then work items, then the rest.
const (
	sectionReviews = iota
	sectionPullRequests
	sectionWorkItems
	sectionApprovals
	sectionBuilds
)

type homeLoadedMsg struct {
	screen    int64
	source    homeSource
	prs       domain.MyPullRequests
	approvals []domain.ReleaseApproval
	builds    []domain.Build
	items     []domain.WorkItem
	err       error
}

// Home shows what waits for the user (pull requests to review, release approvals) and how their
// own pull requests, builds and work items are doing, in one scrollable list of sections.
type Home struct {
	id      int64
	project string
	act     *Actions
	builds  *Builds
	rel     *Releases
	src     HomeSources
	sectionList
	ticking bool
	now     func() time.Time
}

// NewHome creates the home screen of project. act serves the work item and pull request rows,
// builds and rel the build and approval rows.
func NewHome(project string, act *Actions, builds *Builds, rel *Releases, src HomeSources) *Home {
	// In the order of sectionReviews to sectionBuilds.
	return &Home{
		id: nextID(), project: project, act: act, builds: builds, rel: rel, src: src,
		sectionList: newSectionList(
			newSection(ui.HomeReviews, Column{Max: 8}, Column{Max: 20}, Column{Max: 20},
				Column{Max: 24}, Column{Max: 4}, Column{Flex: true}),
			newSection(ui.HomePullRequests, Column{Max: 8}, Column{Max: 20}, Column{Max: 24},
				Column{Max: 20}, Column{Max: 4}, Column{Flex: true}),
			newSection(ui.HomeWorkItems, Column{Max: 8}, Column{Max: 20}, Column{Max: 14},
				Column{Flex: true}),
			newSection(ui.HomeApprovals, Column{Max: 28}, Column{Max: 24}, Column{Max: 20},
				Column{Max: 18}, Column{Max: 4}),
			newSection(ui.HomeBuilds, Column{Max: 8}, Column{Max: 28}, Column{Max: 30},
				Column{Max: 22}, Column{Max: 4}, Column{Max: 8}),
		),
	}
}

func (h *Home) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func (h *Home) load(source homeSource) tea.Cmd {
	msg := homeLoadedMsg{screen: h.id, source: source}
	switch source {
	case sourcePullRequests:
		return Busy("loading pull requests", func() tea.Msg {
			msg.prs, msg.err = h.src.PullRequests(context.Background())
			return msg
		})
	case sourceApprovals:
		return Busy("loading approvals", func() tea.Msg {
			msg.approvals, msg.err = h.src.Approvals(context.Background())
			return msg
		})
	case sourceBuilds:
		return Busy("loading builds", func() tea.Msg {
			msg.builds, msg.err = h.src.Builds(context.Background())
			return msg
		})
	}
	return Busy("loading work items", func() tea.Msg {
		msg.items, msg.err = h.src.WorkItems(context.Background())
		return msg
	})
}

func (h *Home) reload() tea.Cmd {
	return tea.Batch(h.load(sourcePullRequests), h.load(sourceApprovals), h.load(sourceBuilds), h.load(sourceWorkItems))
}

func (h *Home) Init() tea.Cmd   { return h.reload() }
func (h *Home) Title() string   { return h.project }
func (h *Home) Capturing() bool { return false }

// apply shows what a source loaded; failures show in their sections.
func (h *Home) apply(msg homeLoadedMsg) tea.Cmd {
	now := h.clock()
	switch msg.source {
	case sourcePullRequests:
		var rows []Row
		var entries []any
		for _, r := range msg.prs.ToReview {
			rows = append(rows, Row{
				Key:    r.ID,
				Cells:  []string{strconv.Itoa(r.ID), r.Repository, r.CreatedBy, ui.ReviewVia(r), ui.FormatAge(r.Created, now), r.Title},
				Styles: []lipgloss.Style{ui.ID, ui.Accent, ui.Muted, {}, ui.Muted, {}},
			})
			entries = append(entries, r)
		}
		h.fill(sectionReviews, rows, entries, msg.err, msg.prs.Note)
		rows, entries = nil, nil
		for _, p := range msg.prs.Created {
			title, style := ui.PullRequestTitle(p)
			rows = append(rows, Row{
				Key:    p.ID,
				Cells:  []string{strconv.Itoa(p.ID), p.Repository, p.Approval.String(), p.TargetBranch, ui.FormatAge(p.Created, now), title},
				Styles: []lipgloss.Style{ui.ID, ui.Accent, ui.ApprovalStyle(p.Approval), ui.Muted, ui.Muted, style},
			})
			entries = append(entries, p)
		}
		h.fill(sectionPullRequests, rows, entries, msg.err, "")
	case sourceApprovals:
		var rows []Row
		var entries []any
		for _, a := range msg.approvals {
			rows = append(rows, Row{
				Key:    a.ID,
				Cells:  []string{a.Pipeline, a.Release, a.Stage, approvalWhen(a), ui.FormatAge(a.Created, now)},
				Styles: []lipgloss.Style{ui.Accent, ui.Bold, ui.Warn, ui.Muted, ui.Muted},
			})
			entries = append(entries, a)
		}
		h.fill(sectionApprovals, rows, entries, msg.err, "")
	case sourceBuilds:
		var rows []Row
		var entries []any
		running := false
		for _, b := range msg.builds {
			started := b.Started
			if started.IsZero() {
				started = b.Queued
			}
			rows = append(rows, Row{
				Key:    b.ID,
				Cells:  []string{strconv.Itoa(b.ID), b.Pipeline, b.Branch, ui.BuildLabel(b.State()), ui.FormatAge(started, now), ui.FormatDuration(b.Duration(now))},
				Styles: []lipgloss.Style{ui.ID, ui.Accent, {}, {}, ui.Muted, ui.Muted},
			})
			entries = append(entries, b)
			running = running || !b.State().Done()
		}
		h.fill(sectionBuilds, rows, entries, msg.err, "")
		if running && !h.ticking {
			h.ticking = true
			return tick(h.id)
		}
	case sourceWorkItems:
		var rows []Row
		var entries []any
		for _, w := range msg.items {
			rows = append(rows, homeWorkItemRow(w))
			entries = append(entries, w)
		}
		h.fill(sectionWorkItems, rows, entries, msg.err, "")
	}
	return nil
}

func homeWorkItemRow(w domain.WorkItem) Row {
	return Row{
		Key:    w.ID,
		Cells:  []string{strconv.Itoa(w.ID), w.Type, w.State, w.Title},
		Styles: []lipgloss.Style{ui.ID, ui.TypeStyle(w.Type), ui.StateStyle(w.State), {}},
	}
}

func (h *Home) Help() []key.Binding {
	keys := []key.Binding{keyEnter, keyOpen}
	switch e, _ := h.selected(); e.(type) {
	case domain.ReviewRequest:
		keys = append(keys, keyApprove, keyApproveComplete, keyAutoComplete, keyCheckout, keyPRWorktree)
	case domain.PullRequest:
		keys = append(keys, keyAutoComplete, keyCheckout, keyPRWorktree)
	case domain.ReleaseApproval:
		keys = append(keys, keyApprove, keyReject)
	case domain.WorkItem:
		keys = append(keys, keyState, keyBranch, keyWorktree, keyComment)
		keys = append(keys, h.act.worklogKeys(keyLogTime)...)
	}
	keys = append(keys, h.act.worklogKeys(keyWorklogs)...)
	return append(keys, keyCopy, keyRefresh, keyNextSection, keyPrevSection, keyUp, keyDown, keyTop, keyBottom)
}

func (h *Home) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case homeLoadedMsg:
		if msg.screen != h.id {
			return h, nil
		}
		return h, h.apply(msg)
	case buildTickMsg:
		if msg.screen != h.id {
			return h, nil
		}
		h.ticking = false
		return h, h.load(sourceBuilds)
	case workItemChangedMsg:
		s := h.sections[sectionWorkItems]
		for i, e := range s.entries {
			if w, ok := e.(domain.WorkItem); ok && w.ID == msg.item.ID {
				s.entries[i] = msg.item
				s.table.UpdateRow(homeWorkItemRow(msg.item))
			}
		}
		return h, nil
	case releaseChangedMsg:
		return h, h.load(sourceApprovals)
	case pullRequestChangedMsg:
		return h, h.load(sourcePullRequests)
	case tea.KeyPressMsg:
		return h, h.key(msg)
	}
	return h, nil
}

func (h *Home) key(msg tea.KeyPressMsg) tea.Cmd {
	switch {
	case key.Matches(msg, keyRefresh):
		return h.reload()
	case key.Matches(msg, keyWorklogs):
		return h.act.worklogsScreen()
	case h.navigate(msg):
		return nil
	}
	return h.action(msg)
}

// action runs the key's action on the selected entry.
func (h *Home) action(msg tea.KeyPressMsg) tea.Cmd {
	e, ok := h.selected()
	if !ok {
		return nil
	}
	switch e := e.(type) {
	case domain.ReviewRequest:
		return h.pullRequestKey(msg, e.PullRequest, true)
	case domain.PullRequest:
		return h.pullRequestKey(msg, e, false)
	case domain.ReleaseApproval:
		url := h.rel.Client.ReleaseWebURL(h.rel.Project, e.ReleaseID)
		switch {
		case key.Matches(msg, keyApprove):
			return h.rel.decide(e, true)
		case key.Matches(msg, keyReject):
			return h.rel.decide(e, false)
		case key.Matches(msg, keyEnter):
			return Push(NewReleaseView(h.rel, e.ReleaseID))
		case key.Matches(msg, keyOpen):
			return openURL(h.rel.Open, url)
		case key.Matches(msg, keyCopy):
			return copyURL(url)
		}
	case domain.Build:
		switch {
		case key.Matches(msg, keyEnter):
			return Push(NewBuildView(h.builds, e.ID))
		case key.Matches(msg, keyOpen):
			return openURL(h.builds.Open, e.URL)
		case key.Matches(msg, keyCopy):
			return copyURL(e.URL)
		}
	case domain.WorkItem:
		switch {
		case key.Matches(msg, keyEnter):
			return Push(NewWorkItemDetail(h.act, e.ID))
		case key.Matches(msg, keyOpen):
			return openURL(h.act.Open, e.URL)
		case key.Matches(msg, keyCopy):
			return copyURL(e.URL)
		case key.Matches(msg, keyState):
			return h.act.changeState(e)
		case key.Matches(msg, keyBranch):
			return h.act.branch(e)
		case key.Matches(msg, keyWorktree):
			return h.act.worktree(e)
		case key.Matches(msg, keyComment):
			return h.act.comment(e.ID)
		case key.Matches(msg, keyLogTime):
			return h.act.logTimeOn(e)
		}
	}
	return nil
}

// pullRequestKey runs a key on a pull request: one to review when review, else one of the user's
// own, which they can set to auto-complete but are not offered to approve.
func (h *Home) pullRequestKey(msg tea.KeyPressMsg, pr domain.PullRequest, review bool) tea.Cmd {
	switch {
	case key.Matches(msg, keyEnter):
		return Push(NewPullRequestDetail(h.act, pr))
	case key.Matches(msg, keyOpen):
		return openURL(h.act.Open, pr.URL)
	case key.Matches(msg, keyCopy):
		return copyURL(pr.URL)
	case key.Matches(msg, keyCheckout):
		return h.act.checkout(pr, false)
	case key.Matches(msg, keyPRWorktree):
		return h.act.checkout(pr, true)
	case key.Matches(msg, keyAutoComplete):
		return h.act.autoComplete(pr, false)
	case review:
		cmd, _ := h.act.reviewKey(msg, pr)
		return cmd
	}
	return nil
}
