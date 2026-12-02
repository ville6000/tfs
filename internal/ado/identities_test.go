package ado

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ville6000/tfs/internal/domain"
)

func TestDescriptorForms(t *testing.T) {
	var got []descriptor
	in := `["Microsoft.TeamFoundation.Identity;S-1-9-1", {"identityType": "Microsoft.TeamFoundation.Identity", "identifier": "S-1-9-2"}, null]`
	if err := json.Unmarshal([]byte(in), &got); err != nil {
		t.Fatal(err)
	}
	want := []descriptor{"microsoft.teamfoundation.identity;s-1-9-1", "microsoft.teamfoundation.identity;s-1-9-2", ""}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("descriptor %d: %q, want %q", i, got[i], want[i])
		}
	}
}

// pullRequestServer fakes the calls behind MyPullRequests: the user is "me", a member of the
// "Web Team" group (through another group, which expanded membership includes) and not of "Ops".
// identities answers the identities calls; nil serves the memberships above.
func pullRequestServer(t *testing.T, prs []map[string]any, identities func(q url.Values) (int, any)) (*Client, *[]recorded) {
	t.Helper()
	return server(t, func(r *http.Request, _ string) (int, any) {
		q := r.URL.Query()
		switch {
		case strings.HasSuffix(r.URL.Path, "/_apis/connectionData"):
			return 200, map[string]any{"authenticatedUser": map[string]string{"id": "ME-ID", "providerDisplayName": "Me"}}
		case strings.HasSuffix(r.URL.Path, "/P/_apis/git/pullrequests"):
			skip, _ := strconv.Atoi(q.Get("$skip"))
			top, _ := strconv.Atoi(q.Get("$top"))
			page := prs[min(skip, len(prs)):min(skip+top, len(prs))]
			return 200, map[string]any{"value": page}
		case strings.HasSuffix(r.URL.Path, "/_apis/identities"):
			if identities != nil {
				return identities(q)
			}
			if q.Get("queryMembership") == "expanded" {
				return 200, map[string]any{"value": []any{map[string]any{"id": "me-id", "memberOf": []string{
					"Microsoft.TeamFoundation.Identity;S-WEB", "Microsoft.TeamFoundation.Identity;S-ENG"}}}}
			}
			var out []any
			for _, id := range strings.Split(q.Get("identityIds"), ",") {
				switch id {
				case "g-web":
					out = append(out, map[string]any{"id": "G-WEB", "descriptor": "Microsoft.TeamFoundation.Identity;S-WEB"})
				case "g-ops":
					out = append(out, map[string]any{"id": "g-ops", "descriptor": map[string]string{
						"identityType": "Microsoft.TeamFoundation.Identity", "identifier": "S-OPS"}})
				}
			}
			return 200, map[string]any{"value": out}
		}
		return 404, map[string]string{"message": "unexpected " + r.URL.Path}
	})
}

func reviewer(id, name string, vote int) map[string]any {
	return map[string]any{"id": id, "displayName": name, "vote": vote}
}

func samplePullRequests() []map[string]any {
	pr := func(id int, author string, reviewers ...map[string]any) map[string]any {
		return map[string]any{"pullRequestId": id, "status": "active", "title": "PR " + strconv.Itoa(id),
			"createdBy": map[string]string{"id": author, "displayName": author}, "repository": map[string]string{"name": "web"},
			"reviewers": reviewers}
	}
	return []map[string]any{
		pr(5, "ME-ID", reviewer("g-web", "Web Team", 0)),
		pr(4, "bob", reviewer("g-web", "Web Team", 0), reviewer("carol", "Carol", 10)),
		pr(3, "bob", reviewer("g-ops", "Ops", 0)),
		pr(2, "bob", reviewer("me-id", "Me", 0)),
		pr(1, "bob", reviewer("g-web", "Web Team", 10)),
	}
}

func TestMyPullRequests(t *testing.T) {
	c, reqs := pullRequestServer(t, samplePullRequests(), nil)
	got, err := c.MyPullRequests(context.Background(), "P")
	if err != nil {
		t.Fatal(err)
	}
	if got.Note != "" {
		t.Errorf("note %q", got.Note)
	}
	if len(got.Created) != 1 || got.Created[0].ID != 5 {
		t.Errorf("created %+v", got.Created)
	}
	if len(got.ToReview) != 2 || got.ToReview[0].ID != 4 || got.ToReview[0].Via != "Web Team" ||
		got.ToReview[1].ID != 2 || got.ToReview[1].Via != "" {
		t.Errorf("to review %+v", got.ToReview)
	}

	// Memberships are read once; identities already looked up are not asked for again.
	var lookups []string
	for _, r := range *reqs {
		if strings.HasSuffix(r.Path, "/_apis/identities") {
			lookups = append(lookups, r.Query)
		}
	}
	if len(lookups) != 2 || !strings.Contains(lookups[0], "identityIds=ME-ID") || !strings.Contains(lookups[0], "queryMembership=expanded") {
		t.Fatalf("identity lookups %v", lookups)
	}
	if q, _ := url.ParseQuery(lookups[1]); q.Get("identityIds") != "g-web,carol,g-ops" {
		t.Errorf("reviewers looked up: %q", q.Get("identityIds"))
	}
	if _, err := c.MyPullRequests(context.Background(), "P"); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range *reqs {
		if strings.HasSuffix(r.Path, "/_apis/identities") {
			n++
		}
	}
	if n != 2 {
		t.Errorf("a second load looked up identities again: %d lookups", n)
	}
}

func TestMyPullRequestsPages(t *testing.T) {
	var prs []map[string]any
	for i := range activePage + 3 {
		prs = append(prs, map[string]any{"pullRequestId": i + 1, "status": "active",
			"createdBy": map[string]string{"id": "bob"}, "reviewers": []any{reviewer("me-id", "Me", 0)}})
	}
	c, reqs := pullRequestServer(t, prs, nil)
	got, err := c.MyPullRequests(context.Background(), "P")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ToReview) != activePage+3 {
		t.Errorf("%d to review, want %d", len(got.ToReview), activePage+3)
	}
	var pages []string
	for _, r := range *reqs {
		if strings.HasSuffix(r.Path, "/pullrequests") {
			q, _ := url.ParseQuery(r.Query)
			pages = append(pages, q.Get("searchCriteria.status")+" "+q.Get("$skip"))
		}
	}
	if len(pages) != 2 || pages[0] != "active 0" || pages[1] != "active 500" {
		t.Errorf("pages %v", pages)
	}
}

func TestMyPullRequestsWithoutIdentityScope(t *testing.T) {
	c, _ := pullRequestServer(t, samplePullRequests(), func(url.Values) (int, any) {
		return 401, map[string]string{"message": "TF400813: not authorized"}
	})
	got, err := c.MyPullRequests(context.Background(), "P")
	if err != nil {
		t.Fatal(err)
	}
	// Direct requests still show; the note says what is missing and why.
	if len(got.ToReview) != 1 || got.ToReview[0].ID != 2 {
		t.Errorf("to review %+v", got.ToReview)
	}
	if !strings.Contains(got.Note, `Identity "Read" scope`) {
		t.Errorf("note %q", got.Note)
	}
}

// cached returns a user cache entry last confirmed age ago.
func cached(id, name string, age time.Duration) domain.User {
	return domain.User{GUID: id, DisplayName: name, Seen: time.Now().Add(-age)}
}

// memStore is an in-memory user cache store. saves counts completed UpdateUsers calls; fail makes
// UpdateUsers return that error without calling fn, as a store whose lock is held elsewhere does.
type memStore struct {
	users []domain.User
	saves int
	fail  error
}

func (m *memStore) attach(c *Client) *memStore {
	c.LoadUsers = func() []domain.User { return slices.Clone(m.users) }
	c.UpdateUsers = func(fn func([]domain.User) []domain.User) error {
		if m.fail != nil {
			return m.fail
		}
		m.users = fn(slices.Clone(m.users))
		m.saves++
		return nil
	}
	return m
}

func (m *memStore) get(id string) (domain.User, bool) {
	i := slices.IndexFunc(m.users, func(u domain.User) bool { return u.GUID == id })
	if i < 0 {
		return domain.User{}, false
	}
	return m.users[i], true
}

func TestResolveMentions(t *testing.T) {
	const (
		alice = "ae5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
		bob   = "6e5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
		ghost = "00000000-0000-0000-0000-000000000001"
		other = "00000000-0000-0000-0000-000000000002"
	)
	ctx := context.Background()
	c, reqs := server(t, func(*http.Request, string) (int, any) {
		// The server names Bob and returns null for an id it does not know.
		return 200, map[string]any{"count": 2, "value": []any{
			map[string]any{"id": strings.ToUpper(bob), "providerDisplayName": "Bob Provider", "customDisplayName": "Bobby"},
			nil,
		}}
	})
	store := (&memStore{users: []domain.User{cached(alice, "Alice", time.Hour)}}).attach(c)

	pr := domain.PullRequest{Description: "cc @<" + strings.ToUpper(alice) + ">", Threads: []domain.CommentThread{{Comments: []domain.Comment{
		{Text: "@<" + bob + "> and @<" + ghost + ">"},
		{Text: "plain"},
	}}}}
	if err := c.ResolveMentions(ctx, &pr); err != nil {
		t.Fatal(err)
	}
	if len(*reqs) != 1 || (*reqs)[0].Path != "/Col/_apis/identities" || (*reqs)[0].Query != "api-version=6.0&identityIds="+bob+","+ghost {
		t.Errorf("requests: %+v", *reqs)
	}
	// A mention keeps its GUID as the text writes it, so "@<"+GUID+">" is findable in the text.
	if len(pr.Mentions) != 1 || pr.Mentions[0] != (domain.User{GUID: strings.ToUpper(alice), DisplayName: "Alice"}) ||
		!strings.Contains(pr.Description, "@<"+pr.Mentions[0].GUID+">") {
		t.Errorf("description mentions: %+v", pr.Mentions)
	}
	if got := pr.Threads[0].Comments[0].Mentions; len(got) != 2 || got[0] != (domain.User{GUID: bob, DisplayName: "Bobby"}) || got[1] != (domain.User{GUID: ghost}) {
		t.Errorf("comment mentions: %+v", got)
	}
	if got := pr.Threads[0].Comments[1].Mentions; got != nil {
		t.Errorf("comment without mentions: %+v", got)
	}
	if a, _ := store.get(alice); a.DisplayName != "Alice" {
		t.Errorf("stored alice: %+v", a)
	}
	if b, _ := store.get(bob); b.DisplayName != "Bobby" || b.Seen.IsZero() {
		t.Errorf("stored bob: %+v", b)
	}
	// The id the server could not resolve is remembered as such, so it is not asked for again.
	if g, ok := store.get(ghost); !ok || g.DisplayName != "" || g.Seen.IsZero() {
		t.Errorf("unresolvable id not cached: %+v (present %v)", g, ok)
	}

	// A new client answers from the stored cache, unresolvable id included, without the server.
	c2, reqs2 := server(t, func(*http.Request, string) (int, any) { return 500, map[string]any{"message": "boom"} })
	(&memStore{users: store.users}).attach(c2)
	pr2 := domain.PullRequest{Description: "@<" + alice + "> @<" + bob + "> @<" + ghost + ">"}
	if err := c2.ResolveMentions(ctx, &pr2); err != nil || len(*reqs2) != 0 || len(pr2.Mentions) != 3 ||
		pr2.Mentions[1].DisplayName != "Bobby" || pr2.Mentions[2].DisplayName != "" {
		t.Errorf("cached lookup: %v, %d requests, %+v", err, len(*reqs2), pr2.Mentions)
	}

	// A failed lookup still lists the mention, unnamed, and says why.
	pr3 := domain.PullRequest{Description: "@<" + other + ">"}
	if err := c2.ResolveMentions(ctx, &pr3); err == nil || !strings.Contains(err.Error(), "could not resolve mentioned users") ||
		len(pr3.Mentions) != 1 || pr3.Mentions[0].DisplayName != "" {
		t.Errorf("failed lookup: %v %+v", err, pr3.Mentions)
	}

	// Nothing mentioned, nothing asked.
	before := len(*reqs2)
	if err := c2.ResolveMentions(ctx, &domain.PullRequest{Description: "plain"}); err != nil || len(*reqs2) != before {
		t.Errorf("no mentions: %v, %d requests", err, len(*reqs2)-before)
	}
}

func TestStaleEntriesAreLookedUpAgain(t *testing.T) {
	const (
		jane  = "ae5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
		gone  = "00000000-0000-0000-0000-000000000001"
		left  = "00000000-0000-0000-0000-000000000002"
		fresh = "6e5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
	)
	c, reqs := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"value": []any{map[string]any{"id": jane, "providerDisplayName": "Jane Smith"}, nil, nil}}
	})
	store := (&memStore{users: []domain.User{
		cached(jane, "Jane Doe", 31*24*time.Hour), // renamed on the server since, older than userTTL
		cached(gone, "", 25*time.Hour),            // unresolvable, older than unknownTTL
		cached(left, "Old Name", 31*24*time.Hour), // the server no longer resolves it
		cached(fresh, "Fresh", time.Hour),
	}}).attach(c)
	pr := domain.PullRequest{Description: "@<" + jane + "> @<" + gone + "> @<" + left + "> @<" + fresh + ">"}
	if err := c.ResolveMentions(context.Background(), &pr); err != nil {
		t.Fatal(err)
	}
	if len(*reqs) != 1 || !strings.HasSuffix((*reqs)[0].Query, "identityIds="+jane+","+gone+","+left) {
		t.Errorf("only the stale entries should be asked for: %+v", *reqs)
	}
	if got := pr.Mentions; got[0].DisplayName != "Jane Smith" || got[1].DisplayName != "" || got[2].DisplayName != "Old Name" || got[3].DisplayName != "Fresh" {
		t.Errorf("mentions: %+v", got)
	}
	if j, _ := store.get(jane); j.DisplayName != "Jane Smith" || time.Since(j.Seen) > time.Minute {
		t.Errorf("renamed entry not refreshed: %+v", j)
	}
	if l, _ := store.get(left); l.DisplayName != "Old Name" || time.Since(l.Seen) > time.Minute {
		t.Errorf("a name the server stopped resolving should be kept and renewed: %+v", l)
	}
}

func TestCacheLearnsFromResponses(t *testing.T) {
	const (
		bob      = "6e5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
		carol    = "7e5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
		stranger = "8e5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
	)
	ctx := context.Background()
	var body any
	c, reqs := server(t, func(*http.Request, string) (int, any) { return 200, body })
	store := (&memStore{users: []domain.User{cached(bob, "Bob", time.Hour), cached(carol, "Carol", time.Hour)}}).attach(c)

	// Bob was renamed, Carol is unchanged and the stranger is new. Objects whose id is not a GUID
	// are not identities and stay out, even in fields the typed decode ignores.
	body = map[string]any{"pullRequestId": 7, "repository": map[string]any{"name": "R"},
		"createdBy": map[string]any{"id": strings.ToUpper(bob), "displayName": "Robert"},
		"reviewers": []any{
			map[string]any{"id": carol, "displayName": "Carol", "vote": 10},
			map[string]any{"id": stranger, "displayName": "Stranger"},
			map[string]any{"id": "not-a-guid", "displayName": "Odd"},
		},
		"labels": []any{map[string]any{"id": 42, "displayName": "Numeric"}}}
	if _, err := c.GetPullRequest(ctx, 7); err != nil {
		t.Fatal(err)
	}
	b, _ := store.get(bob)
	cl, _ := store.get(carol)
	s, _ := store.get(stranger)
	if len(store.users) != 3 || b.DisplayName != "Robert" || cl.DisplayName != "Carol" || s.DisplayName != "Stranger" {
		t.Errorf("after pull request: %+v", store.users)
	}

	// The same response again changes nothing, so the cache is not saved again.
	saves := store.saves
	if _, err := c.GetPullRequest(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if store.saves != saves {
		t.Errorf("unchanged names saved the cache again (%d saves)", store.saves-saves)
	}

	// A seeded name answers a mention without asking the server.
	before := len(*reqs)
	pr := domain.PullRequest{Description: "@<" + stranger + ">"}
	if err := c.ResolveMentions(ctx, &pr); err != nil || len(*reqs) != before || pr.Mentions[0].DisplayName != "Stranger" {
		t.Errorf("seeded mention: %v, %d requests, %+v", err, len(*reqs)-before, pr.Mentions)
	}

	// connectionData has no displayName; the custom name wins over the provider's, as in lookups.
	// The store lost its entries meanwhile; the names still in memory are written back with the change.
	store.users = nil
	body = map[string]any{"authenticatedUser": map[string]any{"id": carol, "providerDisplayName": "C. Provider", "customDisplayName": "Caz", "uniqueName": "DOMAIN\\carol"}}
	if _, err := c.CurrentUser(ctx); err != nil {
		t.Fatal(err)
	}
	b, _ = store.get(bob)
	cl, _ = store.get(carol)
	s, _ = store.get(stranger)
	if len(store.users) != 3 || cl.DisplayName != "Caz" || b.DisplayName != "Robert" || s.DisplayName != "Stranger" {
		t.Errorf("after connectionData: %+v", store.users)
	}

	// A client starting from an empty store fills it from the first identity it sees.
	fresh, _ := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"pullRequestId": 7, "createdBy": map[string]any{"id": bob, "displayName": "Robert"}}
	})
	freshStore := (&memStore{}).attach(fresh)
	if _, err := fresh.GetPullRequest(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if f, _ := freshStore.get(bob); len(freshStore.users) != 1 || f.DisplayName != "Robert" {
		t.Errorf("fresh store: %+v", freshStore.users)
	}

	// Without a store the cache lives in memory only.
	bare, _ := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"pullRequestId": 7, "createdBy": map[string]any{"id": bob, "displayName": "Robert"}}
	})
	if _, err := bare.GetPullRequest(ctx, 7); err != nil {
		t.Fatal(err)
	}
}

func TestCacheMergeKeepsNewestEntry(t *testing.T) {
	const (
		bob   = "6e5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
		carol = "7e5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
		dave  = "8e5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
	)
	ctx := context.Background()
	var body any
	c, reqs := server(t, func(*http.Request, string) (int, any) { return 200, body })
	store := (&memStore{users: []domain.User{cached(bob, "Bob", time.Hour)}}).attach(c)
	body = map[string]any{"pullRequestId": 7, "createdBy": map[string]any{"id": carol, "displayName": "Carol"}}
	if _, err := c.GetPullRequest(ctx, 7); err != nil {
		t.Fatal(err)
	}

	// Another tfs process saves a newer name for Bob after this client loaded the cache.
	store.users = []domain.User{cached(bob, "Robert", time.Minute)}
	body = map[string]any{"pullRequestId": 7, "createdBy": map[string]any{"id": dave, "displayName": "Dave"}}
	if _, err := c.GetPullRequest(ctx, 7); err != nil {
		t.Fatal(err)
	}
	b, _ := store.get(bob)
	_, hasCarol := store.get(carol)
	_, hasDave := store.get(dave)
	if b.DisplayName != "Robert" || !hasCarol || !hasDave {
		t.Errorf("merge should keep the newer stored name and add ours: %+v", store.users)
	}
	before := len(*reqs)
	pr := domain.PullRequest{Description: "@<" + bob + ">"}
	if err := c.ResolveMentions(ctx, &pr); err != nil || len(*reqs) != before || pr.Mentions[0].DisplayName != "Robert" {
		t.Errorf("memory should take the merged name: %v, %+v", err, pr.Mentions)
	}
}

func TestCacheEvictsLongUnseenUsers(t *testing.T) {
	const (
		old    = "6e5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
		recent = "7e5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
		legacy = "8e5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
	)
	c, _ := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"pullRequestId": 7, "createdBy": map[string]any{"id": recent, "displayName": "Recent Renamed"}}
	})
	store := (&memStore{users: []domain.User{
		cached(old, "Old", 200*24*time.Hour),
		cached(recent, "Recent", time.Hour),
		{GUID: legacy, DisplayName: "Legacy"}, // saved before entries recorded Seen
	}}).attach(c)
	if _, err := c.GetPullRequest(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	_, hasOld := store.get(old)
	r, _ := store.get(recent)
	l, _ := store.get(legacy)
	if hasOld || r.DisplayName != "Recent Renamed" || l.DisplayName != "Legacy" {
		t.Errorf("after save: %+v", store.users)
	}
}

func TestCacheSaveFailureKeepsNames(t *testing.T) {
	const ghost = "00000000-0000-0000-0000-000000000001"
	c, reqs := server(t, func(*http.Request, string) (int, any) { return 200, map[string]any{"value": []any{nil}} })
	(&memStore{fail: errors.New("held by another tfs process")}).attach(c)
	pr := domain.PullRequest{Description: "@<" + ghost + ">"}
	err := c.ResolveMentions(context.Background(), &pr)
	if err == nil || !strings.Contains(err.Error(), "could not save the user cache: held by another tfs process") || len(pr.Mentions) != 1 {
		t.Fatalf("save failure: %v %+v", err, pr.Mentions)
	}
	// The unsaved entry is still known in memory, so the next view asks the server nothing.
	before := len(*reqs)
	if err := c.ResolveMentions(context.Background(), &pr); err != nil || len(*reqs) != before {
		t.Errorf("second resolve: %v, %d requests", err, len(*reqs)-before)
	}
}

func TestCacheSaveFailureIsRetried(t *testing.T) {
	const (
		bob  = "6e5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
		dana = "7e5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
	)
	ctx := context.Background()
	c, _ := server(t, func(r *http.Request, _ string) (int, any) {
		if strings.HasSuffix(r.URL.Path, "/_apis/identities") {
			return 200, map[string]any{"value": []any{map[string]any{"id": dana, "providerDisplayName": "Dana"}}}
		}
		return 200, map[string]any{"pullRequestId": 7, "createdBy": map[string]any{"id": bob, "displayName": "Bob"}}
	})
	store := (&memStore{fail: errors.New("held by another tfs process")}).attach(c)
	if _, err := c.GetPullRequest(ctx, 7); err != nil {
		t.Fatal(err)
	}
	// The same name in the next response is no change, but the save that failed is tried again.
	store.fail = nil
	if _, err := c.GetPullRequest(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if b, ok := store.get(bob); !ok || b.DisplayName != "Bob" {
		t.Errorf("failed save not retried: %+v", store.users)
	}

	// The lookup response is learned from first, and that save's error is discarded; the lookup
	// itself must still report it.
	store.fail = errors.New("held by another tfs process")
	pr := domain.PullRequest{Description: "@<" + dana + ">"}
	if err := c.ResolveMentions(ctx, &pr); err == nil || !strings.Contains(err.Error(), "could not save the user cache") || pr.Mentions[0].DisplayName != "Dana" {
		t.Errorf("save failure hidden: %v %+v", err, pr.Mentions)
	}
}

func TestResolveMentionsLooksUpInChunks(t *testing.T) {
	var desc strings.Builder
	for i := range identityChunk + 1 {
		fmt.Fprintf(&desc, "@<00000000-0000-0000-0000-%012d> ", i)
	}
	c, reqs := server(t, func(*http.Request, string) (int, any) { return 200, map[string]any{"value": []any{}} })
	pr := domain.PullRequest{Description: desc.String()}
	if err := c.ResolveMentions(context.Background(), &pr); err != nil {
		t.Fatal(err)
	}
	if len(*reqs) != 2 || len(pr.Mentions) != identityChunk+1 {
		t.Fatalf("%d requests, %d mentions", len(*reqs), len(pr.Mentions))
	}
	if q, _ := url.ParseQuery((*reqs)[0].Query); len(strings.Split(q.Get("identityIds"), ",")) != identityChunk {
		t.Errorf("first lookup asked for %q", q.Get("identityIds"))
	}
}
