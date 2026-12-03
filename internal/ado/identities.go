package ado

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ville6000/tfs/internal/domain"
)

// descriptor is an identity descriptor in the lower-cased "type;identifier" form. The server
// sends descriptors as such strings, though its schema describes an object with the two parts,
// so both are accepted.
type descriptor string

func (d *descriptor) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*d = descriptor(strings.ToLower(s))
		return nil
	}
	var o struct {
		IdentityType string `json:"identityType"`
		Identifier   string `json:"identifier"`
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return err
	}
	*d = ""
	if o.IdentityType != "" || o.Identifier != "" {
		*d = descriptor(strings.ToLower(o.IdentityType + ";" + o.Identifier))
	}
	return nil
}

type identityResponse struct {
	ID                  string       `json:"id"`
	Descriptor          descriptor   `json:"descriptor"`
	MemberOf            []descriptor `json:"memberOf"`
	ProviderDisplayName string       `json:"providerDisplayName"`
	CustomDisplayName   string       `json:"customDisplayName"`
}

// identityChunk is how many identities one lookup asks for, keeping the query string well
// below the 2048 bytes IIS allows by default.
const identityChunk = 40

func (c *Client) readIdentities(ctx context.Context, ids []string, membership string) ([]identityResponse, error) {
	q := url.Values{"identityIds": {strings.Join(ids, ",")}}
	if membership != "" {
		q.Set("queryMembership", membership)
	}
	var payload struct {
		Value []*identityResponse `json:"value"`
	}
	if err := c.get(ctx, c.url("/_apis/identities", q), &payload); err != nil {
		return nil, err
	}
	out := make([]identityResponse, 0, len(payload.Value))
	for _, r := range payload.Value {
		if r != nil && r.ID != "" {
			out = append(out, *r)
		}
	}
	return out, nil
}

// MemberGroups returns the lower-cased ids among ids of the groups the authenticated user belongs
// to, directly or through other groups. Reading memberships needs the Identity "Read" scope.
// Answers are cached, so repeated calls only look up identities not seen before.
func (c *Client) MemberGroups(ctx context.Context, ids []string) (map[string]bool, error) {
	who, err := c.whoAmI(ctx)
	if err != nil {
		return nil, err
	}
	if who.ID == "" {
		return nil, errors.New("server did not return an id for the authenticated user")
	}
	c.groupsMu.Lock()
	defer c.groupsMu.Unlock()
	if c.memberOf == nil {
		me, err := c.readIdentities(ctx, []string{who.ID}, "expanded")
		if err != nil {
			return nil, err
		}
		memberOf := map[string]bool{}
		for _, r := range me {
			if strings.EqualFold(r.ID, who.ID) {
				for _, d := range r.MemberOf {
					memberOf[string(d)] = true
				}
			}
		}
		c.memberOf, c.inGroup = memberOf, map[string]bool{}
	}
	var unknown []string
	for _, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		if _, ok := c.inGroup[id]; !ok && id != "" && !slices.Contains(unknown, id) {
			unknown = append(unknown, id)
		}
	}
	for chunk := range slices.Chunk(unknown, identityChunk) {
		found, err := c.readIdentities(ctx, chunk, "")
		if err != nil {
			return nil, err
		}
		for _, id := range chunk {
			c.inGroup[id] = false
		}
		for _, r := range found {
			c.inGroup[strings.ToLower(r.ID)] = r.Descriptor != "" && c.memberOf[string(r.Descriptor)]
		}
	}
	out := map[string]bool{}
	for _, id := range ids {
		if id = strings.ToLower(strings.TrimSpace(id)); c.inGroup[id] {
			out[id] = true
		}
	}
	return out, nil
}

// User cache lifetimes. A cached name is asked for again once older than userTTL, because a
// user renamed on the server who is only ever mentioned would otherwise keep the old name
// forever; an id the server could not resolve is retried after unknownTTL rather than on every
// view; an entry not seen for userEviction is dropped so the store stays bounded; and confirming
// an unchanged name saves the cache at most once per seenRefresh.
const (
	userTTL      = 30 * 24 * time.Hour
	unknownTTL   = 24 * time.Hour
	userEviction = 180 * 24 * time.Hour
	seenRefresh  = 12 * time.Hour
)

// ResolveMentions fills in the users @-mentioned in a pull request's description and comments,
// naming them from the user cache or the server. Every mention is listed; one whose name is
// unknown has an empty DisplayName, and the error is set only when a lookup or cache save failed.
func (c *Client) ResolveMentions(ctx context.Context, pr *domain.PullRequest) error {
	ids := domain.MentionIDs(pr.Description)
	for _, t := range pr.Threads {
		for _, cm := range t.Comments {
			ids = append(ids, domain.MentionIDs(cm.Text)...)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	names, err := c.userNames(ctx, ids)
	pr.Mentions = domain.Mentions(pr.Description, names)
	for i := range pr.Threads {
		for j := range pr.Threads[i].Comments {
			cm := &pr.Threads[i].Comments[j]
			cm.Mentions = domain.Mentions(cm.Text, names)
		}
	}
	return err
}

// userNames maps identity ids to display names, asking the server for ids missing from the user
// cache or whose entry is stale, and saving what it learns. On error the map still holds every
// name already known. Every server response also adds and corrects names (observeIdentities),
// so most lookups hit.
func (c *Client) userNames(ctx context.Context, ids []string) (map[string]string, error) {
	now := time.Now()
	c.usersMu.Lock()
	c.loadUsersLocked()
	var missing []string
	for _, id := range ids {
		if u, ok := c.users[id]; (!ok || stale(u, now)) && !slices.Contains(missing, id) {
			missing = append(missing, id)
		}
	}
	c.usersMu.Unlock()

	var found []domain.User
	var err error
	if len(missing) > 0 {
		// Unlocked: this response passes through observeIdentities, which takes the lock.
		found, err = c.identities(ctx, missing)
	}

	c.usersMu.Lock()
	defer c.usersMu.Unlock()
	if err != nil {
		return c.namesLocked(), fmt.Errorf("could not resolve mentioned users: %w", err)
	}
	learned := make([]domain.User, 0, len(missing))
	for _, id := range missing {
		name := c.users[id].DisplayName
		if i := slices.IndexFunc(found, func(u domain.User) bool { return u.GUID == id }); i >= 0 {
			name = found[i].DisplayName
		}
		// An id the server returned nothing for keeps a name it used to resolve to, or is recorded
		// as unresolvable (empty name) so it is not asked for again until unknownTTL passes.
		learned = append(learned, domain.User{GUID: id, DisplayName: name, Seen: now})
	}
	if err := c.storeUsersLocked(learned); err != nil {
		return c.namesLocked(), err
	}
	return c.namesLocked(), nil
}

// stale reports whether a cached entry is due to be asked for again. Entries saved before the
// cache recorded Seen have a zero time and are always stale.
func stale(u domain.User, now time.Time) bool {
	ttl := userTTL
	if u.DisplayName == "" {
		ttl = unknownTTL
	}
	return now.Sub(u.Seen) > ttl
}

// namesLocked returns the known display names by id. The caller holds usersMu.
func (c *Client) namesLocked() map[string]string {
	names := make(map[string]string, len(c.users))
	for id, u := range c.users {
		if u.DisplayName != "" {
			names[id] = u.DisplayName
		}
	}
	return names
}

// observeIdentities keeps the user cache current from a server response: every identity it
// carries (an object with a GUID id and a display name) is added to the cache, a cached name the
// server now reports differently is corrected, and an unchanged one has its Seen time renewed.
// The cache is saved only when something changed; a renewal counts once per seenRefresh.
func (c *Client) observeIdentities(body []byte) {
	// Cheap pre-check: matches displayName, customDisplayName and providerDisplayName keys.
	if !bytes.Contains(body, []byte(`isplayName"`)) {
		return
	}
	var v any
	if json.Unmarshal(body, &v) != nil {
		return
	}
	now := time.Now()
	var seen []domain.User
	walkIdentities(v, func(u domain.User) {
		u.Seen = now
		seen = append(seen, u)
	})
	if len(seen) == 0 {
		return
	}
	c.usersMu.Lock()
	defer c.usersMu.Unlock()
	c.loadUsersLocked()
	_ = c.storeUsersLocked(seen) // Best effort: if the save fails, the next response retries it.
}

var guidPattern = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

// walkIdentities calls fn for every object in v that has a GUID id and a display name. The name
// prefers customDisplayName, as the identities endpoint does.
func walkIdentities(v any, fn func(domain.User)) {
	switch v := v.(type) {
	case map[string]any:
		id, _ := v["id"].(string)
		custom, _ := v["customDisplayName"].(string)
		display, _ := v["displayName"].(string)
		provider, _ := v["providerDisplayName"].(string)
		if name := cmp.Or(custom, display, provider); name != "" && guidPattern.MatchString(id) {
			fn(domain.User{GUID: strings.ToLower(id), DisplayName: name})
		}
		for _, x := range v {
			walkIdentities(x, fn)
		}
	case []any:
		for _, x := range v {
			walkIdentities(x, fn)
		}
	}
}

// loadUsersLocked reads the stored cache on first use. The caller holds usersMu.
func (c *Client) loadUsersLocked() {
	if c.users != nil {
		return
	}
	var stored []domain.User
	if c.LoadUsers != nil {
		stored = c.LoadUsers()
	}
	c.users = byGUID(stored)
}

// storeUsersLocked records entries (each carrying its Seen time) and saves the cache when a name
// is new or changed, or an unchanged one was last confirmed more than seenRefresh ago. The save
// merges with what is stored — another tfs process may have saved newer names — keeping
// whichever copy of each entry was seen last, and drops entries not seen for userEviction.
// UpdateUsers runs that merge and the write as one step, so two processes cannot both start from
// the old contents and overwrite each other. After a failed save, the next call with entries saves
// even if they change nothing, because memory already holds what the file lacks. The caller holds
// usersMu; lock order is usersMu, then whatever UpdateUsers holds.
func (c *Client) storeUsersLocked(users []domain.User) error {
	changed := c.usersUnsaved
	for _, u := range users {
		if old, ok := c.users[u.GUID]; !ok || old.DisplayName != u.DisplayName || u.Seen.Sub(old.Seen) > seenRefresh {
			c.users[u.GUID] = u
			changed = true
		}
	}
	if len(users) == 0 || !changed || c.UpdateUsers == nil {
		return nil
	}
	var merged map[string]domain.User
	err := c.UpdateUsers(func(stored []domain.User) []domain.User {
		merged = byGUID(stored)
		for id, u := range c.users {
			if old, ok := merged[id]; !ok || u.Seen.After(old.Seen) {
				merged[id] = u
			}
		}
		cutoff := time.Now().Add(-userEviction)
		maps.DeleteFunc(merged, func(_ string, u domain.User) bool {
			return !u.Seen.IsZero() && u.Seen.Before(cutoff)
		})
		return sortedUsers(merged)
	})
	if merged != nil {
		c.users = merged
	}
	c.usersUnsaved = err != nil
	if err != nil {
		return fmt.Errorf("could not save the user cache: %w", err)
	}
	return nil
}

// identities looks up display names for identity ids, identityChunk at a time; ids the server
// does not know are left out.
func (c *Client) identities(ctx context.Context, ids []string) ([]domain.User, error) {
	var users []domain.User
	for chunk := range slices.Chunk(ids, identityChunk) {
		found, err := c.readIdentities(ctx, chunk, "")
		if err != nil {
			return nil, err
		}
		for _, r := range found {
			if name := cmp.Or(r.CustomDisplayName, r.ProviderDisplayName); name != "" {
				users = append(users, domain.User{GUID: strings.ToLower(r.ID), DisplayName: name})
			}
		}
	}
	return users, nil
}

// byGUID indexes cache entries by lowercase GUID, skipping entries without one.
func byGUID(list []domain.User) map[string]domain.User {
	users := make(map[string]domain.User, len(list))
	for _, u := range list {
		if u.GUID != "" {
			u.GUID = strings.ToLower(u.GUID)
			users[u.GUID] = u
		}
	}
	return users
}

// sortedUsers lists cache entries ordered by GUID, so the stored file diffs cleanly.
func sortedUsers(users map[string]domain.User) []domain.User {
	list := make([]domain.User, 0, len(users))
	for _, id := range slices.Sorted(maps.Keys(users)) {
		list = append(list, users[id])
	}
	return list
}
