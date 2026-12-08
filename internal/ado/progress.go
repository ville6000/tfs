package ado

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/ville6000/tfs/internal/domain"
)

const relChild = "System.LinkTypes.Hierarchy-Forward"

// childLinkChunk is how many parents one link query asks about, which keeps the query short
// and its result well under the server's 20,000 link limit.
const childLinkChunk = 100

// BuildChildLinksWIQL renders a link query for the children of parents that match any of
// children. It returns "" when no child can match.
func BuildChildLinksWIQL(parents []int, children []domain.TypeStates) string {
	var alts []string
	for _, c := range children {
		if c.Type == "" || (!c.Exclude && len(c.States) == 0) {
			continue
		}
		clause := fmt.Sprintf("[Target].[System.WorkItemType] = '%s'", esc(c.Type))
		if len(c.States) > 0 {
			op := "IN"
			if c.Exclude {
				op = "NOT IN"
			}
			clause = fmt.Sprintf("(%s AND [Target].[System.State] %s (%s))", clause, op, quoteList(c.States))
		}
		alts = append(alts, clause)
	}
	if len(parents) == 0 || len(alts) == 0 {
		return ""
	}
	ids := make([]string, len(parents))
	for i, id := range parents {
		ids[i] = strconv.Itoa(id)
	}
	return "SELECT [System.Id] FROM WorkItemLinks WHERE " +
		"[Source].[System.Id] IN (" + strings.Join(ids, ", ") + ") AND " +
		"[System.Links.LinkType] = '" + relChild + "' AND " +
		"(" + strings.Join(alts, " OR ") + ") MODE (MustContain)"
}

// CountChildren returns how many children of each parent match any of children. Parents
// without such children are absent from the result.
func (c *Client) CountChildren(ctx context.Context, project string, parents []int, children []domain.TypeStates) (map[int]int, error) {
	counts := map[int]int{}
	for chunk := range slices.Chunk(parents, childLinkChunk) {
		query := BuildChildLinksWIQL(chunk, children)
		if query == "" {
			return counts, nil
		}
		var payload struct {
			WorkItemRelations []struct {
				Rel    string `json:"rel"`
				Source *struct {
					ID int `json:"id"`
				} `json:"source"`
				Target *struct {
					ID int `json:"id"`
				} `json:"target"`
			} `json:"workItemRelations"`
		}
		u := c.url("/"+seg(project)+"/_apis/wit/wiql", nil)
		if err := c.postJSON(ctx, u, map[string]string{"query": query}, &payload); err != nil {
			return nil, err
		}
		// The result lists each matching parent on its own (without rel or source), then one
		// entry per link.
		seen := map[[2]int]bool{}
		for _, r := range payload.WorkItemRelations {
			if r.Rel != relChild || r.Source == nil || r.Target == nil {
				continue
			}
			link := [2]int{r.Source.ID, r.Target.ID}
			if !seen[link] {
				seen[link] = true
				counts[r.Source.ID]++
			}
		}
	}
	return counts, nil
}

// SplitStates reads, for each of types, which of its states count as done and which are
// removed. A type whose state categories cannot be read falls back to the standard processes'
// state names.
func (c *Client) SplitStates(ctx context.Context, project string, types []string) domain.StateSplits {
	out := domain.StateSplits{}
	for _, t := range types {
		k := strings.ToLower(t)
		if _, ok := out[k]; ok {
			continue
		}
		cats, err := c.StateCategories(ctx, project, t)
		if err != nil {
			cats = nil
		}
		out[k] = domain.SplitStates(cats)
	}
	return out
}

// BacklogProgress counts, for each of items whose type is one of a level's types, how many of
// its children of the level below are done, leaving removed children out.
func (c *Client) BacklogProgress(ctx context.Context, project string, items []domain.WorkItem, levels []domain.ProgressLevel, states domain.StateSplits) (map[int]domain.Progress, error) {
	out := map[int]domain.Progress{}
	for _, l := range levels {
		var parents []int
		for _, w := range items {
			if l.Has(w.Type) && !slices.Contains(parents, w.ID) {
				parents = append(parents, w.ID)
			}
		}
		if len(parents) == 0 {
			continue
		}
		var all, done []domain.TypeStates
		for _, t := range l.ChildTypes {
			s := states.Of(t)
			all = append(all, domain.TypeStates{Type: t, States: s.Removed, Exclude: true})
			if len(s.Done) > 0 {
				done = append(done, domain.TypeStates{Type: t, States: s.Done})
			}
		}
		total, err := c.CountChildren(ctx, project, parents, all)
		if err != nil {
			return nil, err
		}
		finished, err := c.CountChildren(ctx, project, parents, done)
		if err != nil {
			return nil, err
		}
		for _, id := range parents {
			out[id] = domain.Progress{Done: finished[id], Total: total[id], Unit: l.Unit}
		}
	}
	return out, nil
}
