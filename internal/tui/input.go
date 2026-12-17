package tui

import (
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"

	"github.com/ville6000/tfs/internal/ui"
)

var (
	keySubmit = key.NewBinding(key.WithKeys("ctrl+s"), key.WithHelp("ctrl+s", "submit"))
	keyCancel = key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel"))
)

// Input is a multi-line text entry screen. It stays open while the text is submitted, and keeps
// the text when that fails.
type Input struct {
	id         int64
	title      string
	label      string // shown while submitting
	area       textarea.Model
	submit     func(string) (tea.Cmd, error)
	submitting bool
}

// inputSubmittedMsg is the outcome of submitting the text of the input with id input.
type inputSubmittedMsg struct {
	input int64
	done  tea.Cmd
	err   error
}

// NewInput creates an input screen. submit runs in the background, with a spinner showing label;
// the command it returns runs once the screen has closed.
func NewInput(title, label string, submit func(string) (tea.Cmd, error)) *Input {
	ta := textarea.New()
	ta.Placeholder = "Write here…"
	ta.ShowLineNumbers = false
	ta.SetStyles(textarea.DefaultStyles(ui.IsDark()))
	return &Input{id: nextID(), title: title, label: label, area: ta, submit: submit}
}

func (i *Input) Init() tea.Cmd   { return i.area.Focus() }
func (i *Input) Title() string   { return i.title }
func (i *Input) Capturing() bool { return true }
func (i *Input) View() string    { return i.area.View() }
func (i *Input) Help() []key.Binding {
	if i.submitting {
		return nil
	}
	return []key.Binding{keySubmit, keyCancel}
}
func (i *Input) SetSize(w, h int) {
	i.area.SetWidth(max(10, w-2))
	i.area.SetHeight(max(3, h-1))
}

func (i *Input) Update(msg tea.Msg) (Screen, tea.Cmd) {
	if done, ok := msg.(inputSubmittedMsg); ok && done.input == i.id {
		i.submitting = false
		if done.err != nil {
			return i, tea.Batch(i.area.Focus(), StatusErr(done.err))
		}
		return i, tea.Sequence(Pop(), done.done)
	}
	if i.submitting {
		return i, nil // the screen closes, or takes input again, when the server answers
	}
	if km, ok := msg.(tea.KeyPressMsg); ok {
		switch {
		case key.Matches(km, keyCancel):
			return i, Pop()
		case key.Matches(km, keySubmit):
			text := strings.TrimSpace(i.area.Value())
			if text == "" {
				return i, Status("nothing to submit")
			}
			i.submitting = true
			return i, Busy(i.label, func() tea.Msg {
				done, err := i.submit(text)
				return inputSubmittedMsg{input: i.id, done: done, err: err}
			})
		}
	}
	var cmd tea.Cmd
	i.area, cmd = i.area.Update(msg)
	return i, cmd
}
