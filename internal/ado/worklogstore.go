package ado

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ville6000/tfs/internal/domain"
)

// WorklogCache is what is known of a user's worklogs in one 7pace. Its maps and lists are never
// changed, only replaced, so copies can share them.
type WorklogCache struct {
	// User is the Windows user the worklogs belong to.
	User      string               `json:"user"`
	Types     []domain.WorklogType `json:"types,omitempty"`
	TypesRead time.Time            `json:"typesRead,omitzero"`
	// Months holds the worklogs by calendar month, such as "2026-12". A month is there with all
	// of its worklogs, or not at all.
	Months map[string]WorklogMonth `json:"months,omitempty"`
	// Items are the work items the worklogs are on, by their number.
	Items map[int]WorklogItem `json:"items,omitempty"`
}

// WorklogMonth is the worklogs of a month as they were when it was read. Note says when 7pace
// left some out.
type WorklogMonth struct {
	Read     time.Time        `json:"read"`
	Note     string           `json:"note,omitempty"`
	Worklogs []domain.Worklog `json:"worklogs,omitempty"`
}

// WorklogItem is the part of a work item that is shown with a worklog.
type WorklogItem struct {
	Title   string `json:"title"`
	Project string `json:"project"`
	URL     string `json:"url"`
}

// typesFor is how long worklog types are used without asking for them again.
const typesFor = 24 * time.Hour

// WorklogStore reads and changes the user's worklogs, and remembers them.
type WorklogStore struct {
	sevenPace *SevenPace
	client    *Client
	user      string
	// Now is time.Now, also for the screens that show the store; tests replace it.
	Now func() time.Time
	// save keeps the cache between runs. It calls its function with what is stored and stores the
	// result, as one step. It is nil without such a place, or once that failed.
	save func(func(WorklogCache) WorklogCache) error

	// op is held for a whole operation, from the request to the change of the cache. So a refresh
	// that began before a worklog was deleted cannot bring it back.
	op    sync.Mutex
	fresh map[string]bool // the months read by this store; guarded by op

	// mu guards cache, and is never held during a request. Lock order is op, then mu.
	mu    sync.Mutex
	cache WorklogCache
}

// NewWorklogStore creates a store for the worklogs of user. client reads their work items. load
// and save keep the cache between runs (see WorklogStore.save); nil keeps it in memory only.
func NewWorklogStore(sevenPace *SevenPace, client *Client, user string, load func() WorklogCache, save func(func(WorklogCache) WorklogCache) error) *WorklogStore {
	s := &WorklogStore{sevenPace: sevenPace, client: client, user: user, Now: time.Now, save: save, fresh: map[string]bool{}}
	s.cache = s.own(WorklogCache{})
	if load != nil {
		s.cache = s.own(load())
	}
	return s
}

// own returns the cache if it is the user's, or else an empty one. The times in it are clock
// times, whatever time zone they were stored in.
func (s *WorklogStore) own(c WorklogCache) WorklogCache {
	if !strings.EqualFold(c.User, s.user) {
		return WorklogCache{User: s.user}
	}
	months := make(map[string]WorklogMonth, len(c.Months))
	for k, m := range c.Months {
		m.Worklogs = slices.Clone(m.Worklogs)
		for i, w := range m.Worklogs {
			t := w.Start
			m.Worklogs[i].Start = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.Local)
		}
		months[k] = m
	}
	c.Months = months
	return c
}

// change applies fn to the cache, in memory and in the file. fn gets a cache whose maps are its
// own to change. The error is about the file only, which is not used again after one.
func (s *WorklogStore) change(fn func(*WorklogCache)) error {
	var result WorklogCache
	apply := func(c WorklogCache) WorklogCache {
		c.Months, c.Items = maps.Clone(c.Months), maps.Clone(c.Items)
		if c.Months == nil {
			c.Months = map[string]WorklogMonth{}
		}
		if c.Items == nil {
			c.Items = map[int]WorklogItem{}
		}
		fn(&c)
		s.prune(&c)
		result = c
		return c
	}
	var err error
	if s.save != nil {
		if err = s.save(func(stored WorklogCache) WorklogCache { return apply(s.own(stored)) }); err != nil {
			err = fmt.Errorf("could not save the worklogs for the next time: %w", err)
			s.save = nil
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.save == nil {
		apply(s.cache)
	}
	s.cache = result
	return err
}

// prune forgets months before last year, which no timeframe reaches, and work items without
// worklogs.
func (s *WorklogStore) prune(c *WorklogCache) {
	oldest := monthOf(time.Date(s.Now().Year()-1, 1, 1, 0, 0, 0, 0, time.Local))
	used := map[int]bool{}
	for k, m := range c.Months {
		if k < oldest {
			delete(c.Months, k)
			continue
		}
		for _, w := range m.Worklogs {
			used[w.WorkItemID] = true
		}
	}
	maps.DeleteFunc(c.Items, func(id int, _ WorklogItem) bool { return !used[id] })
}

func monthOf(t time.Time) string { return t.Format("2006-01") }

// monthsOf returns the months that from up to to touches, as the first day of each.
func monthsOf(from, to time.Time) []time.Time {
	var months []time.Time
	for m := time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, from.Location()); m.Before(to); m = m.AddDate(0, 1, 0) {
		months = append(months, m)
	}
	return months
}

// WorklogView is what the store knows of a stretch of time.
type WorklogView struct {
	Entries []domain.WorklogEntry // the newest first
	// Read is when the oldest part of it was read, or zero when part of it never was.
	Read time.Time
	// Note says when entries may be missing.
	Note string
}

// Entries returns what is known of the worklogs from from up to, not including, to. It asks no
// server and never waits for one.
func (s *WorklogStore) Entries(from, to time.Time) WorklogView {
	s.mu.Lock()
	c := s.cache
	s.mu.Unlock()
	var v WorklogView
	missing := false
	for _, month := range monthsOf(from, to) {
		m, ok := c.Months[monthOf(month)]
		if !ok {
			missing = true
			continue
		}
		if v.Read.IsZero() || m.Read.Before(v.Read) {
			v.Read = m.Read
		}
		v.Note = cmp.Or(v.Note, m.Note)
		for _, w := range m.Worklogs {
			if !w.Start.Before(from) && w.Start.Before(to) {
				item := c.Items[w.WorkItemID]
				v.Entries = append(v.Entries, domain.WorklogEntry{Worklog: w, Title: item.Title, Project: item.Project, URL: item.URL})
			}
		}
	}
	if missing {
		v.Read = time.Time{}
	}
	slices.SortStableFunc(v.Entries, func(a, b domain.WorklogEntry) int { return b.Start.Compare(a.Start) })
	return v
}

// RecentItems returns the work items of the worklogs that are known, the one logged on last first,
// with their number, title, project and address. It asks no server.
func (s *WorklogStore) RecentItems() []domain.WorkItem {
	s.mu.Lock()
	c := s.cache
	s.mu.Unlock()
	last := map[int]time.Time{}
	for _, m := range c.Months {
		for _, w := range m.Worklogs {
			if _, ok := c.Items[w.WorkItemID]; ok && w.Start.After(last[w.WorkItemID]) {
				last[w.WorkItemID] = w.Start
			}
		}
	}
	ids := slices.SortedFunc(maps.Keys(last), func(a, b int) int {
		return cmp.Or(last[b].Compare(last[a]), cmp.Compare(b, a))
	})
	items := make([]domain.WorkItem, len(ids))
	for i, id := range ids {
		item := c.Items[id]
		items[i] = domain.WorkItem{ID: id, Title: item.Title, Project: item.Project, URL: item.URL}
	}
	return items
}

// Refresh reads the months that from up to to touches, and the work items in them. Without force
// it leaves out the months this store read already. note says what could not be read or saved,
// though the worklogs were.
func (s *WorklogStore) Refresh(ctx context.Context, from, to time.Time, force bool) (note string, err error) {
	s.op.Lock()
	defer s.op.Unlock()
	months := monthsOf(from, to)
	if !force {
		// Read ones between two that were not are read again: one request is better than two.
		for len(months) > 0 && s.fresh[monthOf(months[0])] {
			months = months[1:]
		}
		for len(months) > 0 && s.fresh[monthOf(months[len(months)-1])] {
			months = months[:len(months)-1]
		}
	}
	if len(months) == 0 {
		return "", nil
	}
	logs, missing, err := s.sevenPace.Worklogs(ctx, months[0], months[len(months)-1].AddDate(0, 1, 0))
	if err != nil {
		return "", err
	}
	read := make(map[string]WorklogMonth, len(months))
	for _, m := range months {
		read[monthOf(m)] = WorklogMonth{Read: s.Now(), Note: missing}
	}
	var ids []int
	for _, w := range logs {
		k := monthOf(w.Start)
		m := read[k]
		m.Worklogs = append(m.Worklogs, w)
		read[k] = m
		if w.WorkItemID > 0 && !slices.Contains(ids, w.WorkItemID) {
			ids = append(ids, w.WorkItemID)
		}
	}
	items, itemsErr := s.client.WorkItemsByID(ctx, ids)
	saveErr := s.change(func(c *WorklogCache) {
		maps.Copy(c.Months, read)
		for _, item := range items {
			c.Items[item.ID] = worklogItem(item)
		}
	})
	for k := range read {
		s.fresh[k] = true
	}
	switch {
	case itemsErr != nil:
		note = "could not read the work items' titles: " + itemsErr.Error()
	case saveErr != nil:
		note = saveErr.Error()
	}
	return note, nil
}

func worklogItem(w domain.WorkItem) WorklogItem {
	return WorklogItem{Title: w.Title, Project: w.Project, URL: w.URL}
}

// Types returns the types time can be logged as, or none when 7pace has them turned off.
func (s *WorklogStore) Types(ctx context.Context) ([]domain.WorklogType, error) {
	s.mu.Lock()
	types, read := s.cache.Types, s.cache.TypesRead
	s.mu.Unlock()
	if age := s.Now().Sub(read); age >= 0 && age < typesFor {
		return types, nil
	}
	s.op.Lock()
	defer s.op.Unlock()
	types, err := s.sevenPace.WorklogTypes(ctx)
	if err != nil {
		return nil, err
	}
	_ = s.change(func(c *WorklogCache) { c.Types, c.TypesRead = types, s.Now() })
	return types, nil
}

// ForgetTypes makes Types ask the server the next time.
func (s *WorklogStore) ForgetTypes() {
	s.op.Lock()
	defer s.op.Unlock()
	_ = s.change(func(c *WorklogCache) { c.TypesRead = time.Time{} })
}

// Check reads one worklog again. One that is gone is forgotten, and the error is ErrNoWorklog.
func (s *WorklogStore) Check(ctx context.Context, id string) (domain.Worklog, error) {
	s.op.Lock()
	defer s.op.Unlock()
	w, err := s.sevenPace.Worklog(ctx, id)
	switch {
	case errors.Is(err, ErrNoWorklog):
		_ = s.change(func(c *WorklogCache) { c.remove(id) })
	case err == nil:
		_ = s.change(func(c *WorklogCache) { c.put(w) })
	}
	return w, err
}

// Add logs time, on a work item that exists. After a MaybeSavedError the worklogs of the time
// must be read again to know what 7pace has; the same goes for Change.
func (s *WorklogStore) Add(ctx context.Context, w domain.Worklog) (domain.Worklog, error) {
	s.op.Lock()
	defer s.op.Unlock()
	// 7pace may accept any number, so make sure that the work item exists.
	item, err := s.client.GetWorkItem(ctx, w.WorkItemID)
	if err != nil {
		return domain.Worklog{}, err
	}
	saved, err := s.sevenPace.CreateWorklog(ctx, w)
	if err != nil {
		return saved, err
	}
	_ = s.change(func(c *WorklogCache) {
		c.Items[item.ID] = worklogItem(item)
		c.put(saved)
	})
	return saved, nil
}

// Change changes the length, type and comment of the worklog before to those of after.
func (s *WorklogStore) Change(ctx context.Context, before, after domain.Worklog) (domain.Worklog, error) {
	s.op.Lock()
	defer s.op.Unlock()
	saved, err := s.sevenPace.UpdateWorklog(ctx, before, after)
	if err != nil {
		return saved, err
	}
	_ = s.change(func(c *WorklogCache) { c.put(saved) })
	return saved, nil
}

// Delete removes a worklog.
func (s *WorklogStore) Delete(ctx context.Context, id string) error {
	s.op.Lock()
	defer s.op.Unlock()
	if err := s.sevenPace.DeleteWorklog(ctx, id); err != nil {
		return err
	}
	_ = s.change(func(c *WorklogCache) { c.remove(id) })
	return nil
}

// put adds a worklog or replaces the one with its id. A month that was not read stays unknown.
func (c *WorklogCache) put(w domain.Worklog) {
	c.remove(w.ID)
	if m, ok := c.Months[monthOf(w.Start)]; ok {
		m.Worklogs = append(slices.Clone(m.Worklogs), w)
		c.Months[monthOf(w.Start)] = m
	}
}

func (c *WorklogCache) remove(id string) {
	is := func(w domain.Worklog) bool { return strings.EqualFold(w.ID, id) }
	for k, m := range c.Months {
		if slices.ContainsFunc(m.Worklogs, is) {
			m.Worklogs = slices.DeleteFunc(slices.Clone(m.Worklogs), is)
			c.Months[k] = m
		}
	}
}
