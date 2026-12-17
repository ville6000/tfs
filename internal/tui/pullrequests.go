package tui

import (
	"context"
	"fmt"
	"strconv"
	"sync"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/ville6000/tfs/internal/domain"
	"github.com/ville6000/tfs/internal/ui"
)

var (
	keyCheckout   = key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "checkout"))
	keyPRWorktree = key.NewBinding(key.WithKeys("w"), key.WithHelp("w", "worktree"))
	keyNewPR      = key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "new PR from current branch"))
)

type pullRequestsLoadedMsg struct {
	screen int64
	prs    []domain.PullRequest
	note   string
	err    error
}

// PullRequestList lists pull requests.
type PullRequestList struct {
	id    int64
	title string
	act   *Actions
	load  func(context.Context) ([]domain.PullRequest, string, error)
	prs   map[int]domain.PullRequest
	table Table

	// Picked receives the chosen id in picker mode.
	Picked *int
}

// NewPullRequestList creates a pull request list. load returns the pull requests and a note on
// what they may leave out, shown in the status line.
func NewPullRequestList(title string, act *Actions, load func(context.Context) ([]domain.PullRequest, string, error)) *PullRequestList {
	t := NewTable([]Column{
		{Title: "ID", Max: 8}, {Title: "REPO", Max: 24}, {Title: "AUTHOR", Max: 22},
		{Title: "APPROVAL", Max: 24}, {Title: "TARGET", Max: 20}, {Title: "TITLE", Flex: true},
	})
	t.SetEmptyText("Loading…")
	return &PullRequestList{id: nextID(), title: title, act: act, load: load, table: t, prs: map[int]domain.PullRequest{}}
}

// NewPullRequestPicker creates a list that quits with the chosen id stored in *picked.
func NewPullRequestPicker(title string, act *Actions, load func(context.Context) ([]domain.PullRequest, string, error), picked *int) *PullRequestList {
	l := NewPullRequestList(title, act, load)
	l.Picked = picked
	return l
}

func pullRequestRow(p domain.PullRequest) Row {
	title, style := ui.PullRequestTitle(p)
	return Row{
		Key:    p.ID,
		Cells:  []string{strconv.Itoa(p.ID), p.Repository, p.CreatedBy, p.Approval.String(), p.TargetBranch, title},
		Styles: []lipgloss.Style{ui.ID, ui.Accent, ui.Muted, ui.ApprovalStyle(p.Approval), ui.Muted, style},
	}
}

func (l *PullRequestList) reload() tea.Cmd {
	return Busy("loading pull requests", func() tea.Msg {
		prs, note, err := l.load(context.Background())
		return pullRequestsLoadedMsg{screen: l.id, prs: prs, note: note, err: err}
	})
}

func (l *PullRequestList) Init() tea.Cmd    { return l.reload() }
func (l *PullRequestList) Title() string    { return l.title }
func (l *PullRequestList) Capturing() bool  { return l.table.Filtering() }
func (l *PullRequestList) SetSize(w, h int) { l.table.SetSize(w, h) }
func (l *PullRequestList) View() string     { return l.table.View() }

func (l *PullRequestList) Help() []key.Binding {
	if l.Picked != nil {
		return append([]key.Binding{keyPick}, l.table.Help()[:3]...)
	}
	return append([]key.Binding{keyEnter, keyOpen, keyApprove, keyApproveComplete, keyAutoComplete, keyCheckout, keyPRWorktree, keyNewPR, keyCopy, keyRefresh}, l.table.Help()...)
}

func (l *PullRequestList) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case pullRequestsLoadedMsg:
		if msg.screen != l.id {
			return l, nil
		}
		if msg.err != nil {
			l.table.SetEmptyText("Failed to load.")
			return l, StatusErr(msg.err)
		}
		l.table.SetEmptyText("No pull requests match.")
		l.prs = map[int]domain.PullRequest{}
		rows := make([]Row, len(msg.prs))
		for i, p := range msg.prs {
			l.prs[p.ID] = p
			rows[i] = pullRequestRow(p)
		}
		l.table.SetRows(rows)
		if msg.note != "" {
			return l, Status(msg.note)
		}
		return l, nil
	case pullRequestChangedMsg:
		if _, ok := l.prs[msg.pr.ID]; ok {
			l.prs[msg.pr.ID] = msg.pr
			l.table.UpdateRow(pullRequestRow(msg.pr))
		}
		return l, nil
	case pullRequestCreatedMsg:
		if l.Picked != nil {
			return l, nil
		}
		return l, l.reload()
	case tea.KeyPressMsg:
		if l.table.Filtering() {
			break
		}
		var pr domain.PullRequest
		r, ok := l.table.Selected()
		if ok {
			pr = l.prs[r.Key]
		}
		if l.Picked != nil {
			if key.Matches(msg, keyPick) && ok {
				*l.Picked = pr.ID
				return l, tea.Quit
			}
			break
		}
		switch {
		case key.Matches(msg, keyRefresh):
			return l, l.reload()
		case key.Matches(msg, keyNewPR):
			return l, l.act.newPR()
		case !ok:
		case key.Matches(msg, keyEnter):
			return l, Push(NewPullRequestDetail(l.act, pr))
		case key.Matches(msg, keyOpen):
			return l, openURL(l.act.Open, pr.URL)
		case key.Matches(msg, keyCopy):
			return l, copyURL(pr.URL)
		case key.Matches(msg, keyCheckout):
			return l, l.act.checkout(pr, false)
		case key.Matches(msg, keyPRWorktree):
			return l, l.act.checkout(pr, true)
		default:
			if cmd, ok := l.act.reviewKey(msg, pr); ok {
				return l, cmd
			}
		}
	}
	var cmd tea.Cmd
	l.table, cmd = l.table.Update(msg)
	return l, cmd
}

var keyResolved = key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "show resolved"))

type threadsLoadedMsg struct {
	screen int64
	// seq identifies the load that produced this message; only the newest load is applied.
	seq int
	pr  domain.PullRequest
	// prErr means the pull request could not be read again (pr is the one the load started with);
	// err that the threads could not be loaded (pr still carries the resolved description
	// mentions); mentionErr that not every mentioned user could be named.
	prErr, err, mentionErr error
}

// PullRequestDetail shows one pull request with its comment threads. When the screen opens it
// loads them and reads the pull request again, because the server cuts the descriptions in lists
// to 400 characters. Resolved threads start collapsed.
type PullRequestDetail struct {
	sid          int64
	act          *Actions
	pr           domain.PullRequest
	vp           viewport.Model
	width        int
	prErr        error
	loadErr      error
	showResolved bool
	// loadSeq counts loads started; results of an older load are dropped, because two loads in
	// flight (open, then r) can finish in either order.
	loadSeq int
	// changed means pr was replaced (approved, set to auto-complete) since the newest load began,
	// so what that load read of it may be older.
	changed bool
}

// NewPullRequestDetail creates a pull request detail screen.
func NewPullRequestDetail(act *Actions, pr domain.PullRequest) *PullRequestDetail {
	return &PullRequestDetail{sid: nextID(), act: act, pr: pr, vp: viewport.New()}
}

func (d *PullRequestDetail) load() tea.Cmd {
	d.loadSeq++
	d.changed = false
	pr, seq := d.pr, d.loadSeq
	return Busy(fmt.Sprintf("loading !%d", pr.ID), func() tea.Msg { return d.fetch(pr, seq) })
}

// fetch reads pr again and its threads, and names the users its description and comments mention.
// Mentions are resolved even when the threads fail, so the description is not left showing raw
// GUIDs.
func (d *PullRequestDetail) fetch(pr domain.PullRequest, seq int) tea.Msg {
	ctx := context.Background()
	var fresh domain.PullRequest
	var prErr error
	var wg sync.WaitGroup
	wg.Go(func() { fresh, prErr = d.act.Client.GetPullRequest(ctx, pr.ID) })
	threads, err := d.act.Client.PullRequestThreads(ctx, pr.Project, pr.Repository, pr.ID)
	wg.Wait()
	if prErr == nil {
		pr = fresh
	}
	// Replaced even on failure: pr is a copy sharing the threads on screen, which ResolveMentions
	// would otherwise write into while the UI reads them.
	pr.Threads = threads
	mentionErr := d.act.Client.ResolveMentions(ctx, &pr)
	return threadsLoadedMsg{screen: d.sid, seq: seq, pr: pr, prErr: prErr, err: err, mentionErr: mentionErr}
}

func (d *PullRequestDetail) render() {
	content := ui.RenderPullRequest(d.pr, d.width, true, !d.showResolved)
	if d.prErr != nil {
		content += "\n\n" + ui.Danger.Render("The pull request could not be read again, so its description may be cut short: "+d.prErr.Error())
	}
	switch {
	case d.loadErr != nil:
		content += "\n\n" + ui.Danger.Render("Comments could not be loaded: "+d.loadErr.Error())
	case d.pr.Threads == nil:
		content += "\n\n" + ui.Muted.Render("Loading comments…")
	}
	d.vp.SetContent(content)
}

func (d *PullRequestDetail) Init() tea.Cmd {
	d.render()
	if d.pr.Threads != nil {
		return nil
	}
	return d.load()
}

func (d *PullRequestDetail) Title() string   { return fmt.Sprintf("!%d", d.pr.ID) }
func (d *PullRequestDetail) Capturing() bool { return false }
func (d *PullRequestDetail) View() string    { return d.vp.View() }
func (d *PullRequestDetail) Help() []key.Binding {
	toggle := keyResolved
	if d.showResolved {
		toggle.SetHelp("e", "hide resolved")
	}
	return []key.Binding{keyOpen, keyApprove, keyApproveComplete, keyAutoComplete, keyCheckout, keyPRWorktree, keyCopy, toggle, keyRefresh, keyUp, keyDown}
}

func (d *PullRequestDetail) SetSize(w, h int) {
	d.vp.SetWidth(w)
	d.vp.SetHeight(h)
	if w != d.width {
		d.width = w
		d.render()
	}
}

func (d *PullRequestDetail) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case pullRequestChangedMsg:
		if msg.pr.ID == d.pr.ID {
			// The pull request is read again without its threads; keep the ones loaded.
			msg.pr.Threads, msg.pr.Mentions = d.pr.Threads, d.pr.Mentions
			d.pr, d.changed = msg.pr, true
			d.render()
		}
		return d, nil
	case threadsLoadedMsg:
		if msg.screen != d.sid || msg.seq != d.loadSeq {
			return d, nil
		}
		if msg.err != nil {
			msg.pr.Threads = d.pr.Threads // keep the threads already shown
		}
		if d.changed || msg.prErr != nil {
			d.pr.Threads, d.pr.Mentions = msg.pr.Threads, msg.pr.Mentions
		} else {
			d.pr = msg.pr
		}
		d.prErr, d.loadErr = msg.prErr, msg.err
		d.render()
		for _, err := range []error{msg.prErr, msg.err, msg.mentionErr} {
			if err != nil {
				return d, StatusErr(err)
			}
		}
		return d, nil
	case tea.KeyPressMsg:
		if cmd, ok := d.act.reviewKey(msg, d.pr); ok {
			return d, cmd
		}
		switch {
		case key.Matches(msg, keyOpen):
			return d, openURL(d.act.Open, d.pr.URL)
		case key.Matches(msg, keyCopy):
			return d, copyURL(d.pr.URL)
		case key.Matches(msg, keyCheckout):
			return d, d.act.checkout(d.pr, false)
		case key.Matches(msg, keyPRWorktree):
			return d, d.act.checkout(d.pr, true)
		case key.Matches(msg, keyResolved):
			d.showResolved = !d.showResolved
			d.render()
			return d, nil
		case key.Matches(msg, keyRefresh):
			return d, d.load()
		}
	}
	var cmd tea.Cmd
	d.vp, cmd = d.vp.Update(msg)
	return d, cmd
}

// reviewKey runs the approve and auto-complete keys on pr, reporting whether msg was one.
func (a *Actions) reviewKey(msg tea.KeyPressMsg, pr domain.PullRequest) (tea.Cmd, bool) {
	switch {
	case key.Matches(msg, keyApprove):
		return a.approvePR(pr), true
	case key.Matches(msg, keyApproveComplete):
		return a.autoComplete(pr, true), true
	case key.Matches(msg, keyAutoComplete):
		return a.autoComplete(pr, false), true
	}
	return nil, false
}
