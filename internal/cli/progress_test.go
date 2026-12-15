package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// progressServer serves an Agile project: Epic 1 with Feature 2 open and Feature 7 closed,
// Feature 2 with stories 10 (closed) and 11 (active), and Feature 3 without an epic or stories.
// It returns the flat WIQL queries it was sent.
func progressServer(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var flat []string
	items := map[int]map[string]any{
		1: {"System.WorkItemType": "Epic", "System.State": "Active", "System.Title": "Login", "Microsoft.VSTS.Common.StackRank": 1},
		2: {"System.WorkItemType": "Feature", "System.State": "Active", "System.Title": "SSO", "System.Parent": 1},
		3: {"System.WorkItemType": "Feature", "System.State": "New", "System.Title": "Lonely"},
	}
	links := map[int][]int{1: {2, 7}, 2: {10, 11}}
	doneLinks := map[int][]int{1: {7}, 2: {10}}
	states := []map[string]string{
		{"name": "New", "category": "Proposed"}, {"name": "Active", "category": "InProgress"},
		{"name": "Resolved", "category": "Resolved"}, {"name": "Closed", "category": "Completed"},
		{"name": "Removed", "category": "Removed"},
	}
	source := regexp.MustCompile(`\[Source\]\.\[System\.Id\] IN \(([^)]*)\)`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		p := r.URL.Path
		switch {
		case strings.HasSuffix(p, "/workitemtypecategories"):
			reply(map[string]any{"value": []map[string]any{
				{"referenceName": "Microsoft.EpicCategory", "defaultWorkItemType": map[string]string{"name": "Epic"}, "workItemTypes": []map[string]string{{"name": "Epic"}}},
				{"referenceName": "Microsoft.FeatureCategory", "defaultWorkItemType": map[string]string{"name": "Feature"}, "workItemTypes": []map[string]string{{"name": "Feature"}}},
				{"referenceName": "Microsoft.RequirementCategory", "defaultWorkItemType": map[string]string{"name": "User Story"}, "workItemTypes": []map[string]string{{"name": "User Story"}}},
			}})
		case strings.HasSuffix(p, "/states"):
			reply(map[string]any{"value": states})
		case strings.HasSuffix(p, "/backlogconfiguration"):
			reply(map[string]any{"backlogFields": map[string]any{"typeFields": map[string]string{"Order": "Microsoft.VSTS.Common.StackRank"}}})
		case strings.HasSuffix(p, "/wiql"):
			b, _ := io.ReadAll(r.Body)
			var q struct{ Query string }
			_ = json.Unmarshal(b, &q)
			if !strings.Contains(q.Query, "FROM WorkItemLinks") {
				mu.Lock()
				flat = append(flat, q.Query)
				mu.Unlock()
				reply(map[string]any{"workItems": []map[string]int{{"id": 1}, {"id": 2}, {"id": 3}}})
				return
			}
			children := links
			if strings.Contains(q.Query, "[System.State] IN") {
				children = doneLinks
			}
			var rels []map[string]any
			for _, s := range strings.Split(source.FindStringSubmatch(q.Query)[1], ", ") {
				id, _ := strconv.Atoi(s)
				for _, c := range children[id] {
					rels = append(rels, map[string]any{"rel": "System.LinkTypes.Hierarchy-Forward", "source": map[string]int{"id": id}, "target": map[string]int{"id": c}})
				}
			}
			reply(map[string]any{"workItemRelations": rels})
		case strings.HasSuffix(p, "/_apis/wit/workitems"):
			var value []map[string]any
			for _, s := range strings.Split(r.URL.Query().Get("ids"), ",") {
				id, _ := strconv.Atoi(s)
				if f, ok := items[id]; ok {
					fields := map[string]any{"System.TeamProject": "P"}
					for k, v := range f {
						fields[k] = v
					}
					value = append(value, map[string]any{"id": id, "fields": fields})
				}
			}
			reply(map[string]any{"value": value})
		default:
			w.WriteHeader(http.StatusNotFound)
			reply(map[string]string{"message": "unexpected " + p})
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), flat...)
	}
}

func TestWorkItemProgress(t *testing.T) {
	srv, flat := progressServer(t)
	t.Chdir(t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("TFS_PAT", "x")
	t.Setenv("TFS_ALLOW_INSECURE", "1")
	if _, err := runCLI(t, "config", "set", "collectionUrl", srv.URL+"/Col"); err != nil {
		t.Fatal(err)
	}

	out, err := runCLI(t, "wi", "progress", "-p", "P", "--no-tui")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	want := []struct{ line, progress string }{
		{"#1 Epic [Active] Login", "█████░░░░░ 1/2 features"},
		{"└── #2 Feature [Active] SSO", "█████░░░░░ 1/2 stories"},
		{"No parent", ""},
		{"└── #3 Feature [New] Lonely", "no stories"},
	}
	if len(lines) != len(want) {
		t.Fatalf("output:\n%s", out)
	}
	for i, w := range want {
		if !strings.HasPrefix(lines[i], w.line) || !strings.HasSuffix(lines[i], w.progress) {
			t.Errorf("line %d: %q, want %q … %q", i, lines[i], w.line, w.progress)
		}
	}
	q := flat()[0]
	if !strings.Contains(q, "[System.WorkItemType] IN ('Epic', 'Feature')") || !strings.Contains(q, "[System.State] NOT IN ('Closed', 'Removed')") {
		t.Errorf("finished epics and features should be hidden: %s", q)
	}

	out, err = runCLI(t, "wi", "progress", "-p", "P", "--all", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var tree struct {
		Roots []struct {
			Item struct {
				ID int `json:"id"`
			} `json:"item"`
			Progress struct {
				Done  int    `json:"done"`
				Total int    `json:"total"`
				Unit  string `json:"unit"`
			} `json:"progress"`
		} `json:"roots"`
	}
	if err := json.Unmarshal([]byte(out), &tree); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(tree.Roots) != 1 || tree.Roots[0].Progress.Done != 1 || tree.Roots[0].Progress.Total != 2 || tree.Roots[0].Progress.Unit != "features" {
		t.Errorf("json:\n%s", out)
	}
	if q := flat()[1]; strings.Contains(q, "[System.State]") {
		t.Errorf("--all should show every state: %s", q)
	}
}

// A tree whose query stopped at --top says so: older items are not in it.
func TestWorkItemTreeTopNote(t *testing.T) {
	srv, _ := progressServer(t) // its queries match items 1, 2 and 3
	t.Chdir(t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("TFS_PAT", "x")
	t.Setenv("TFS_ALLOW_INSECURE", "1")
	if _, err := runCLI(t, "config", "set", "collectionUrl", srv.URL+"/Col"); err != nil {
		t.Fatal(err)
	}

	note := "note: only the 3 most recently changed items were loaded (--top); older ones are not shown"
	_, errOut, err := runCLIWith(t, nil, "wi", "tree", "-p", "P", "-n", "3", "--no-tui")
	if err != nil || !strings.Contains(errOut, note) {
		t.Errorf("tree -n 3: %v\n%s", err, errOut)
	}
	if _, errOut, err = runCLIWith(t, nil, "wi", "tree", "-p", "P", "-n", "4", "--no-tui"); err != nil || errOut != "" {
		t.Errorf("tree -n 4: %v\n%s", err, errOut)
	}
	out, err := runCLI(t, "wi", "progress", "-p", "P", "-n", "3", "--json")
	if err != nil || !strings.Contains(out, `"note": "only the 3 most recently changed items`) {
		t.Errorf("progress json: %v\n%s", err, out)
	}
}

// The tree around an item reads the backlog order of the team asked for, whose backlog it
// also reorders.
func TestWorkItemTreeOfItemUsesTeamBacklog(t *testing.T) {
	var mu sync.Mutex
	var backlogs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		p := r.URL.Path
		switch {
		case strings.HasSuffix(p, "/_apis/wit/workitems/1"):
			reply(map[string]any{"id": 1, "fields": map[string]any{"System.TeamProject": "P", "System.WorkItemType": "Epic", "System.State": "Active"}})
		case strings.HasSuffix(p, "/backlogconfiguration"):
			mu.Lock()
			backlogs = append(backlogs, p)
			mu.Unlock()
			reply(map[string]any{"backlogFields": map[string]any{"typeFields": map[string]string{"Order": "Microsoft.VSTS.Common.StackRank"}}})
		case strings.HasSuffix(p, "/wiql"):
			reply(map[string]any{"workItemRelations": []any{map[string]any{"target": map[string]int{"id": 1}}}})
		default:
			w.WriteHeader(http.StatusNotFound)
			reply(map[string]string{"message": "unexpected " + p})
		}
	}))
	t.Cleanup(srv.Close)
	t.Chdir(t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("TFS_PAT", "x")
	t.Setenv("TFS_ALLOW_INSECURE", "1")
	if _, err := runCLI(t, "config", "set", "collectionUrl", srv.URL+"/Col"); err != nil {
		t.Fatal(err)
	}
	if _, errOut, err := runCLIWith(t, nil, "wi", "tree", "1", "--team", "Team A", "--no-tui"); err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(backlogs) != 1 || backlogs[0] != "/Col/P/Team A/_apis/work/backlogconfiguration" {
		t.Errorf("backlog configuration read from %v", backlogs)
	}
}
