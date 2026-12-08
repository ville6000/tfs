package ado

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ville6000/tfs/internal/domain"
)

func TestBuildChildLinksWIQL(t *testing.T) {
	got := BuildChildLinksWIQL([]int{1, 2}, []domain.TypeStates{
		{Type: "User Story", States: []string{"Removed"}, Exclude: true},
		{Type: "O'Type", Exclude: true},
		{Type: "Skipped"}, // no states and not excluded: matches nothing
	})
	want := "SELECT [System.Id] FROM WorkItemLinks WHERE [Source].[System.Id] IN (1, 2) AND " +
		"[System.Links.LinkType] = 'System.LinkTypes.Hierarchy-Forward' AND " +
		"(([Target].[System.WorkItemType] = 'User Story' AND [Target].[System.State] NOT IN ('Removed')) OR " +
		"[Target].[System.WorkItemType] = 'O''Type') MODE (MustContain)"
	if got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
	done := BuildChildLinksWIQL([]int{3}, []domain.TypeStates{{Type: "Feature", States: []string{"Closed", "Done"}}})
	if !strings.Contains(done, "([Target].[System.WorkItemType] = 'Feature' AND [Target].[System.State] IN ('Closed', 'Done'))") {
		t.Errorf("done query %s", done)
	}
	if BuildChildLinksWIQL(nil, []domain.TypeStates{{Type: "Feature", Exclude: true}}) != "" ||
		BuildChildLinksWIQL([]int{1}, []domain.TypeStates{{Type: "Feature"}}) != "" {
		t.Error("no parents or no matching child type should give no query")
	}
}

// linkReply answers a child link query from children (parent → child ids), listing each
// matching parent on its own first as the server does.
func linkReply(body string, children map[int][]int) any {
	var q struct{ Query string }
	_ = json.Unmarshal([]byte(body), &q)
	m := regexp.MustCompile(`\[Source\]\.\[System\.Id\] IN \(([^)]*)\)`).FindStringSubmatch(q.Query)
	var rels []map[string]any
	if m == nil {
		return map[string]any{"workItemRelations": rels}
	}
	for _, s := range strings.Split(m[1], ", ") {
		id, _ := strconv.Atoi(s)
		if len(children[id]) == 0 {
			continue
		}
		rels = append(rels, map[string]any{"rel": nil, "source": nil, "target": map[string]int{"id": id}})
		for _, c := range children[id] {
			rels = append(rels, map[string]any{"rel": "System.LinkTypes.Hierarchy-Forward", "source": map[string]int{"id": id}, "target": map[string]int{"id": c}})
		}
	}
	return map[string]any{"queryType": "oneHop", "workItemRelations": rels}
}

func TestCountChildren(t *testing.T) {
	c, reqs := server(t, func(_ *http.Request, body string) (int, any) {
		return 200, linkReply(body, map[int][]int{1: {10, 11, 11}, 150: {20}})
	})
	parents := make([]int, 0, 150)
	for i := 1; i <= 150; i++ {
		parents = append(parents, i)
	}
	counts, err := c.CountChildren(context.Background(), "P", parents, []domain.TypeStates{{Type: "Feature", Exclude: true}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(counts, map[int]int{1: 2, 150: 1}) {
		t.Errorf("counts %v (a link listed twice counts once)", counts)
	}
	if len(*reqs) != 2 {
		t.Fatalf("150 parents should take two queries, got %d", len(*reqs))
	}
	if r := (*reqs)[0]; r.Method != "POST" || r.Path != "/Col/P/_apis/wit/wiql" || strings.Contains(r.Query, "$top") {
		t.Errorf("request %+v", r)
	}

	c, reqs = server(t, func(*http.Request, string) (int, any) { return 200, nil })
	if counts, err := c.CountChildren(context.Background(), "P", []int{1}, []domain.TypeStates{{Type: "Feature"}}); err != nil || len(counts) != 0 || len(*reqs) != 0 {
		t.Errorf("nothing to match should not query: %v %v %d", counts, err, len(*reqs))
	}
}

func TestStateCategories(t *testing.T) {
	c, reqs := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"value": []map[string]string{
			{"name": "New", "category": "Proposed"}, {"name": "Closed", "category": "Completed"}, {"name": "Odd"},
		}}
	})
	cats, err := c.StateCategories(context.Background(), "P", "User Story")
	if err != nil || !reflect.DeepEqual(cats, map[string]string{"New": "Proposed", "Closed": "Completed"}) {
		t.Errorf("categories %v %v", cats, err)
	}
	if r := (*reqs)[0]; r.Path != "/Col/P/_apis/wit/workitemtypes/User Story/states" || !strings.Contains(r.Query, "api-version=6.0-preview.1") {
		t.Errorf("request %+v", r)
	}
	if states, err := c.TypeStates(context.Background(), "P", "User Story"); err != nil || strings.Join(states, ",") != "New,Closed,Odd" {
		t.Errorf("TypeStates %v %v", states, err)
	}
}

func TestBacklogProgress(t *testing.T) {
	// Epic 1 has features 2 (done) and 3 (open); feature 3 has stories 4 (done) and 5 (open);
	// feature 6 has none. Feature states cannot be read, so the standard names are used.
	var queries []string
	c, _ := server(t, func(r *http.Request, body string) (int, any) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/User Story/states"):
			return 200, map[string]any{"value": []map[string]string{
				{"name": "Active", "category": "InProgress"}, {"name": "Shipped", "category": "Completed"}, {"name": "Cut", "category": "Removed"},
			}}
		case strings.HasSuffix(r.URL.Path, "/states"):
			return 404, map[string]string{"message": "not found"}
		case strings.HasSuffix(r.URL.Path, "/wiql"):
			var q struct{ Query string }
			_ = json.Unmarshal([]byte(body), &q)
			queries = append(queries, q.Query)
			if strings.Contains(q.Query, "[System.State] IN") { // done children
				return 200, linkReply(body, map[int][]int{1: {2}, 3: {4}})
			}
			return 200, linkReply(body, map[int][]int{1: {2, 3}, 3: {4, 5}})
		}
		return 500, nil
	})
	ctx := context.Background()
	levels := domain.ProgressLevels(nil)
	levels[1].ChildTypes = []string{"User Story"}
	states := c.SplitStates(ctx, "P", domain.ProgressTypes(levels, true))
	if got := states.Of("User Story"); !reflect.DeepEqual(got, domain.StateSplit{Done: []string{"Shipped"}, Removed: []string{"Cut"}}) {
		t.Errorf("story states %+v", got)
	}
	if got := states.Of("Feature"); !reflect.DeepEqual(got, domain.SplitStates(nil)) {
		t.Errorf("unreadable states should fall back: %+v", got)
	}
	items := []domain.WorkItem{{ID: 1, Type: "Epic"}, {ID: 3, Type: "Feature"}, {ID: 6, Type: "Feature"}, {ID: 9, Type: "Task"}}
	got, err := c.BacklogProgress(ctx, "P", items, levels, states)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]domain.Progress{
		1: {Done: 1, Total: 2, Unit: "features"},
		3: {Done: 1, Total: 2, Unit: "stories"},
		6: {Done: 0, Total: 0, Unit: "stories"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("\n got %v\nwant %v", got, want)
	}
	if len(queries) != 4 || !strings.Contains(queries[2], "[Source].[System.Id] IN (3, 6)") ||
		!strings.Contains(queries[2], "[Target].[System.State] NOT IN ('Cut')") || !strings.Contains(queries[3], "[Target].[System.State] IN ('Shipped')") {
		t.Errorf("queries:\n%s", strings.Join(queries, "\n"))
	}
}
