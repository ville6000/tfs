package output

import (
	"io"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/ville6000/tfs/internal/domain"
	"github.com/ville6000/tfs/internal/ui"
)

// Worklogs prints a worklog table and the total time.
func Worklogs(w io.Writer, logs []domain.Worklog, width int) {
	rows := make([][]Cell, len(logs))
	total := 0
	for i, l := range logs {
		total += l.Seconds
		item := ""
		if l.WorkItemID != 0 {
			item = strconv.Itoa(l.WorkItemID)
		}
		rows[i] = []Cell{
			{Text: l.Start.Format(time.DateOnly), Style: ui.Muted},
			{Text: l.Start.Format("15:04"), Style: ui.Muted},
			{Text: domain.FormatWorklogLength(l.Seconds), Style: ui.Bold},
			{Text: ui.OrDash(item), Style: ui.ID},
			{Text: ui.OrDash(l.Type), Style: ui.Accent},
			{Text: l.ID, Style: ui.Muted},
			{Text: strings.Join(strings.Fields(l.Comment), " ")}, // comments can have line breaks
		}
	}
	Table(w, []string{"DATE", "START", "TIME", "ITEM", "TYPE", "ID", "COMMENT"}, rows, width)
	lipgloss.Fprintln(w, ui.Bold.Render("Total "+domain.FormatWorklogLength(total)))
}
