package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const globalCollection = "https://ado.example.com/Col"

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRequireWorklogs(t *testing.T) {
	for _, tc := range []struct {
		name, address, project, env string
		collection                  string
		want                        string // in the error; "" when the feature is on
	}{
		{name: "on", collection: globalCollection, address: sevenPace},
		{name: "not set up", collection: globalCollection, want: "tfs config wizard --global"},
		{name: "server without 7pace", collection: globalCollection, address: NoSevenPace, want: "has no 7pace"},
		{name: "no collection", address: sevenPace, want: "no collection URL"},
		{name: "same collection from the environment", collection: globalCollection, address: sevenPace, env: "https://ADO.example.com:443/col/"},
		{name: "another collection from the environment", collection: globalCollection, address: sevenPace, env: "https://ado.example.com/Other", want: "only used with the global collectionUrl"},
		{name: "another collection from the repository", collection: globalCollection, address: sevenPace, project: "https://ado.example.com/Other", want: "only used with the global collectionUrl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, repo, sub := setup(t)
			c, err := LoadFrom(sub, home, envMap(map[string]string{EnvCollection: tc.env}))
			if err != nil {
				t.Fatal(err)
			}
			for key, v := range map[string]string{"collectionUrl": tc.collection, "sevenPaceUrl": tc.address} {
				c.Global.CollectionURL = tc.collection // so that setting it does not clear the address
				if v != "" {
					if _, err := c.Set(key, v, ScopeGlobal); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc.project != "" {
				writeFile(t, filepath.Join(repo, ".tfs.json"), `{"collectionUrl":"`+tc.project+`"}`)
			}
			if c, err = LoadFrom(sub, home, envMap(map[string]string{EnvCollection: tc.env})); err != nil {
				t.Fatal(err)
			}
			err = c.Require(Worklogs)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("Require = %v, want %q", err, tc.want)
			}
			if c.Enabled(Worklogs) != (err == nil) || !c.Enabled("") {
				t.Error("Enabled disagrees with Require")
			}
			// The keys of the feature follow it, and are not named while it is off.
			_, getErr := c.Get("defaultWorklogType")
			_, setErr := c.Set("worklogItemTypes", "1=Meeting", ScopeGlobal)
			if (getErr == nil) != (err == nil) || (setErr == nil) != (err == nil) {
				t.Errorf("get: %v, set: %v", getErr, setErr)
			}
			if _, unknown := c.Get("nope"); strings.Contains(unknown.Error(), "defaultWorklogType") != (err == nil) || !strings.Contains(unknown.Error(), "sevenPaceUrl") {
				t.Errorf("unknown key: %v", unknown)
			}
		})
	}
}

func TestWorklogDefaults(t *testing.T) {
	home, repo, sub := setup(t)
	path := filepath.Join(home, ".config", "tfs", "config.json")
	writeFile(t, path, `{"collectionUrl":"`+globalCollection+`","sevenPaceUrl":"`+sevenPace+`"}`)
	load := func(dir string) *Config {
		t.Helper()
		c, err := LoadFrom(dir, home, envMap(nil))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := load(sub)
	set := func(name, value string) {
		t.Helper()
		if p, err := c.Set(name, value, ScopeAuto); err != nil || p != path {
			t.Fatalf("Set(%s) wrote %s, %v", name, p, err)
		}
	}
	set("defaultWorklogType", "Development")
	set("worklogItemTypes", " 5678=Support,\n#1234 = Daily meeting ")
	c = load(sub)
	if got := c.String("worklogItemTypes"); got != "1234=Daily meeting, 5678=Support" {
		t.Errorf("worklogItemTypes = %q", got)
	}
	d := c.WorklogDefaults()
	if got := d.For(1234); !slices.Equal(got, []string{"Daily meeting", "Development"}) {
		t.Errorf("For(1234) = %q", got)
	}
	if got := d.For(1); !slices.Equal(got, []string{"", "Development"}) {
		t.Errorf("For(1) = %q", got)
	}

	for _, bad := range []string{"x=Meeting", "12=", "=Meeting", "12", "0=Meeting", "1=Meeting, internal"} {
		if _, err := c.Set("worklogItemTypes", bad, ScopeAuto); err == nil || !strings.Contains(err.Error(), "1234=Meeting") {
			t.Errorf("%q: %v", bad, err)
		}
	}

	// A repository cannot set them.
	writeFile(t, filepath.Join(repo, ".tfs.json"), `{"collectionUrl":"`+globalCollection+`","worklogDefaults":{"https://ado.example.com/col":{"type":"Evil"}}}`)
	c = load(sub)
	if v := c.String("defaultWorklogType"); v != "Development" || len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "defaultWorklogType") {
		t.Errorf("defaultWorklogType = %q, warnings %q", v, c.Warnings)
	}
	if err := os.Remove(filepath.Join(repo, ".tfs.json")); err != nil {
		t.Fatal(err)
	}

	// They belong to their collection: another one has its own, and coming back finds them again.
	c = load(sub)
	move := func(collection string) {
		t.Helper()
		for _, kv := range [][2]string{{"collectionUrl", collection}, {"sevenPaceUrl", sevenPace}} {
			if _, err := c.Set(kv[0], kv[1], ScopeGlobal); err != nil {
				t.Fatal(err)
			}
		}
	}
	move("https://ado.example.com/Other")
	if v := c.String("defaultWorklogType") + c.String("worklogItemTypes"); v != "" {
		t.Errorf("another collection has %q", v)
	}
	set("defaultWorklogType", "Testing")
	move("https://ADO.example.com/col/")
	if v := c.String("defaultWorklogType"); v != "Development" {
		t.Errorf("back in the first collection: %q", v)
	}

	// Removing the last value leaves nothing behind.
	set("defaultWorklogType", "")
	set("worklogItemTypes", "")
	if b, err := os.ReadFile(path); err != nil || strings.Contains(string(b), "col\"") || !strings.Contains(string(b), "Testing") {
		t.Errorf("config = %s, %v", b, err)
	}
	move("https://ado.example.com/Other")
	set("defaultWorklogType", "")
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "worklogDefaults") {
		t.Errorf("config = %s", b)
	}
}

// A long-running tfs must not undo what was changed in the file meanwhile.
func TestSetKeepsChangesMadeMeanwhile(t *testing.T) {
	home, _, sub := setup(t)
	env := envMap(nil)
	old, err := LoadFrom(sub, home, env)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := LoadFrom(sub, home, env)
	if _, err := other.Set("remote", "upstream", ScopeGlobal); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Set("team", "Web", ScopeGlobal); err != nil {
		t.Fatal(err)
	}
	c, _ := LoadFrom(sub, home, env)
	if c.String("remote") != "upstream" || c.String("team") != "Web" || old.String("remote") != "upstream" {
		t.Errorf("remote %q, team %q, in memory %q", c.String("remote"), c.String("team"), old.String("remote"))
	}
	writeFile(t, c.GlobalPath, "{broken")
	if _, err := old.Set("team", "App", ScopeGlobal); err == nil {
		t.Error("a file that cannot be read must not be overwritten")
	}
}
