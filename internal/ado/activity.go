package ado

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ville6000/tfs/internal/domain"
)

// How many work items and pull requests the activity queries look through, and the page size of
// a work item's revisions.
const (
	activityWorkItems    = 200
	activityPullRequests = 200
	updatesPage          = 200
)

const (
	fieldHistory     = "System.History" // a comment, in the revision that added it
	fieldChangedDate = "System.ChangedDate"
)

type fieldChange struct {
	OldValue json.RawMessage `json:"oldValue"`
	NewValue json.RawMessage `json:"newValue"`
}

// workItemUpdate is one revision of a work item: who made it and the fields it changed.
type workItemUpdate struct {
	Rev       int                    `json:"rev"`
	RevisedBy identityRef            `json:"revisedBy"`
	Fields    map[string]fieldChange `json:"fields"`
	// Relations are the links added, removed or updated, by "added", "removed" and "updated".
	Relations map[string][]struct {
		Rel string `json:"rel"`
	} `json:"relations"`
}

// bookkeeping are the fields the server keeps up on every revision, or when a link is added,
// and the one a build sets on the items it integrates.
var bookkeeping = map[string]bool{
	"System.Rev": true, "System.AuthorizedDate": true, "System.RevisedDate": true, fieldChangedDate: true,
	"System.ChangedBy": true, "System.AuthorizedAs": true, "System.PersonId": true, "System.Watermark": true,
	"System.CommentCount": true, "System.ExternalLinkCount": true, "System.HyperLinkCount": true,
	"System.RelatedLinkCount": true, "System.RemoteLinkCount": true, "Microsoft.VSTS.Build.IntegrationBuild": true,
}

// own reports whether the revision is the user's own work rather than a tool's: it changed a
// field other than the bookkeeping ones, or a link other than an artifact link (a commit, branch,
// pull request, build or deployment), which tools add for you.
func (u workItemUpdate) own() bool {
	for f := range u.Fields {
		if !bookkeeping[f] {
			return true
		}
	}
	for _, links := range u.Relations {
		for _, l := range links {
			if l.Rel != "ArtifactLink" {
				return true
			}
		}
	}
	return false
}

// changed is when the revision was made. Its revisedDate is not: that is when the next revision
// replaced it.
func (u workItemUpdate) changed() time.Time {
	var t apiTime
	_ = json.Unmarshal(u.Fields[fieldChangedDate].NewValue, &t)
	return t.Time
}

// changes says what the revision did: created the item, moved its state, assigned it or added a
// comment; "edited" for anything else, and nothing when it was not the user's own work.
func (u workItemUpdate) changes() []string {
	if u.Rev == 1 {
		return []string{"created"}
	}
	if !u.own() {
		return nil
	}
	var out []string
	if f, ok := u.Fields[fieldState]; ok {
		out = append(out, rawString(f.OldValue)+" → "+rawString(f.NewValue))
	}
	if f, ok := u.Fields[fieldAssigned]; ok {
		if name := identityName(f.NewValue); name != "" {
			out = append(out, "assigned to "+name)
		} else {
			out = append(out, "unassigned")
		}
	}
	if rawString(u.Fields[fieldHistory].NewValue) != "" {
		out = append(out, "commented")
	}
	if len(out) == 0 {
		out = append(out, "edited")
	}
	return out
}

// userActivity gathers what the user with identity id me did in the revisions made from since
// up to until, each kind of change once.
func userActivity(ups []workItemUpdate, me string, since, until time.Time) domain.WorkItemActivity {
	var a domain.WorkItemActivity
	for _, u := range ups {
		at := u.changed()
		if !strings.EqualFold(u.RevisedBy.ID, me) || at.Before(since) || !at.Before(until) {
			continue
		}
		for _, ch := range u.changes() {
			if !slices.Contains(a.Changes, ch) {
				a.Changes = append(a.Changes, ch)
			}
		}
		if at.After(a.Last) {
			a.Last = at
		}
	}
	return a
}

func (c *Client) myID(ctx context.Context) (string, error) {
	who, err := c.whoAmI(ctx)
	if err == nil && who.ID == "" {
		err = errors.New("server did not return an id for the authenticated user")
	}
	return who.ID, err
}

// workItemUpdates reads every revision of a work item, oldest first.
func (c *Client) workItemUpdates(ctx context.Context, id int) ([]workItemUpdate, error) {
	var all []workItemUpdate
	for skip := 0; ; skip += updatesPage {
		var payload struct {
			Value []workItemUpdate `json:"value"`
		}
		u := c.url(fmt.Sprintf("/_apis/wit/workitems/%d/updates", id), url.Values{
			"$top": {strconv.Itoa(updatesPage)}, "$skip": {strconv.Itoa(skip)},
		})
		if err := c.get(ctx, u, &payload); err != nil {
			return nil, err
		}
		all = append(all, payload.Value...)
		if len(payload.Value) < updatesPage {
			return all, nil
		}
	}
}

// MyWorkItemActivity lists the project's work items the authenticated user changed from since up
// to until, with what they did to each, the most recently changed first. It looks through the
// activityWorkItems most recently changed items that they ever changed; note says when there
// may be more.
func (c *Client) MyWorkItemActivity(ctx context.Context, project string, since, until time.Time) ([]domain.WorkItemActivity, string, error) {
	me, err := c.myID(ctx)
	if err != nil {
		return nil, "", err
	}
	// WIQL compares dates by whole days in the time zone of the user's profile, so this asks
	// from a day early; the revisions decide what falls in the range.
	query := fmt.Sprintf("SELECT [System.Id] FROM WorkItems WHERE [System.TeamProject] = '%s' AND "+
		"[System.ChangedBy] EVER @Me AND [System.ChangedDate] >= '%s' ORDER BY [System.ChangedDate] DESC",
		esc(project), since.AddDate(0, 0, -1).Format(time.DateOnly))
	ids, err := c.wiqlIDs(ctx, project, query, activityWorkItems)
	if err != nil {
		return nil, "", err
	}
	var note string
	if len(ids) == activityWorkItems {
		note = fmt.Sprintf("only the %d work items changed most recently were checked", activityWorkItems)
	}
	acts := make([]domain.WorkItemActivity, len(ids))
	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, id := range ids {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			ups, err := c.workItemUpdates(ctx, id)
			if err != nil {
				errs[i] = fmt.Errorf("#%d: %w", id, err)
				return
			}
			acts[i] = userActivity(ups, me, since, until)
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, note, err
	}
	byID := map[int]domain.WorkItemActivity{}
	var touched []int
	for i, a := range acts {
		if len(a.Changes) > 0 {
			byID[ids[i]] = a
			touched = append(touched, ids[i])
		}
	}
	items, err := c.workItems(ctx, touched, "")
	if err != nil {
		return nil, note, err
	}
	out := make([]domain.WorkItemActivity, len(items))
	for i, w := range items {
		out[i] = byID[w.ID]
		out[i].WorkItem = w
	}
	slices.SortStableFunc(out, func(a, b domain.WorkItemActivity) int { return b.Last.Compare(a.Last) })
	return out, note, nil
}

// MyPullRequestActivity lists the authenticated user's pull requests in the project that they
// created, or that were completed or abandoned, from since up to until, the most recent first.
// It looks through their activityPullRequests newest pull requests; note says when there may be
// more.
func (c *Client) MyPullRequestActivity(ctx context.Context, project string, since, until time.Time) ([]domain.PullRequestActivity, string, error) {
	me, err := c.myID(ctx)
	if err != nil {
		return nil, "", err
	}
	var payload struct {
		Value []pullRequestResponse `json:"value"`
	}
	u := c.url("/"+seg(project)+"/_apis/git/pullrequests", url.Values{
		"searchCriteria.status":    {"all"},
		"searchCriteria.creatorId": {me},
		"$top":                     {strconv.Itoa(activityPullRequests)},
	})
	if err := c.get(ctx, u, &payload); err != nil {
		return nil, "", err
	}
	prs := make([]domain.PullRequest, len(payload.Value))
	for i, r := range payload.Value {
		prs[i] = c.mapPullRequest(r, project)
	}
	var note string
	if len(prs) == activityPullRequests {
		note = fmt.Sprintf("only your newest %d pull requests were checked", activityPullRequests)
	}
	return domain.PullRequestActivities(prs, since, until), note, nil
}
