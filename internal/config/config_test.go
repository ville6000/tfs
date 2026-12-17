package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ville6000/tfs/internal/keychain"
)

func envMap(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestGlobalCandidates(t *testing.T) {
	xdg, home := t.TempDir(), t.TempDir() // absolute on every OS
	got := GlobalCandidates(envMap(map[string]string{EnvXDGConfigHome: xdg}), home)
	want := []string{filepath.Join(xdg, "tfs", "config.json"), filepath.Join(home, ".config", "tfs", "config.json")}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %v, want %v", got, want)
	}
	got = GlobalCandidates(envMap(map[string]string{EnvXDGConfigHome: "rel"}), home)
	if len(got) != 1 {
		t.Errorf("relative XDG must be ignored: %v", got)
	}
}

func setup(t *testing.T) (home, repo, sub string) {
	t.Helper()
	tmp := t.TempDir()
	home = filepath.Join(tmp, "home")
	repo = filepath.Join(tmp, "repo")
	sub = filepath.Join(repo, "a", "b")
	for _, d := range []string{home, filepath.Join(repo, ".git"), sub} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return
}

func TestLayeringAndWrites(t *testing.T) {
	home, repo, sub := setup(t)
	env := envMap(map[string]string{EnvPAT: "secret"})

	c, err := LoadFrom(sub, home, env)
	if err != nil {
		t.Fatal(err)
	}
	if c.ProjectRoot != repo {
		t.Fatalf("root = %q", c.ProjectRoot)
	}
	if _, err := c.Set("collectionUrl", "https://global.example.com/Col", ScopeGlobal); err != nil {
		t.Fatal(err)
	}
	path, err := c.Set("apiVersion", "7.0", ScopeAuto)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(repo, ".config", "tfs.json") {
		t.Errorf("auto write went to %s", path)
	}
	if p, _ := c.Set("userIdentity", "me@example.com", ScopeAuto); p != c.GlobalPath {
		t.Errorf("userIdentity must be global, went to %s", p)
	}

	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no Unix permission bits.
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", st.Mode().Perm())
	}

	c, err = LoadFrom(sub, home, env)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := c.Get("apiVersion"); v.Value != "7.0" || v.Source != path {
		t.Errorf("apiVersion = %+v", v)
	}
	if v, _ := c.Get("collectionUrl"); v.Source != c.GlobalPath {
		t.Errorf("collectionUrl = %+v", v)
	}
	if v, _ := c.Get("remote"); v.Value != "origin" || v.Source != "default" {
		t.Errorf("remote = %+v", v)
	}
	conn, err := c.Connection()
	if err != nil || conn.APIVersion != "7.0" || conn.PAT != "secret" {
		t.Errorf("conn = %+v, %v", conn, err)
	}

	// clearing removes the project override
	if _, err := c.Set("apiVersion", "", ScopeAuto); err != nil {
		t.Fatal(err)
	}
	if v, _ := c.Get("apiVersion"); v.Value != DefaultAPIVersion {
		t.Errorf("after unset: %+v", v)
	}
}

func TestOwnAndInherited(t *testing.T) {
	home, _, sub := setup(t)
	c, err := LoadFrom(sub, home, envMap(map[string]string{EnvCollection: "https://env.example.com/Col"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{{"collectionUrl", "https://global.example.com/Col"}, {"defaultProject", "Global"}} {
		if _, err := c.Set(kv[0], kv[1], ScopeGlobal); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Set("defaultProject", "Repo", ScopeProject); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		key        string
		scope      Scope
		own, value string
		source     string
	}{
		{"defaultProject", ScopeProject, "Repo", "Global", c.GlobalPath},
		{"defaultProject", ScopeGlobal, "Global", "", ""},
		// the environment override is never what a file falls back to
		{"collectionUrl", ScopeProject, "", "https://global.example.com/Col", c.GlobalPath},
		{"apiVersion", ScopeProject, "", DefaultAPIVersion, "default"},
		{"apiVersion", ScopeGlobal, "", DefaultAPIVersion, "default"},
		// userIdentity is global only, so it never inherits from the global file
		{"userIdentity", ScopeProject, "", "", ""},
	} {
		own, err := c.Own(tc.key, tc.scope)
		if err != nil || own != tc.own {
			t.Errorf("Own(%s, %d) = %q, %v; want %q", tc.key, tc.scope, own, err, tc.own)
		}
		v, err := c.Inherited(tc.key, tc.scope)
		if err != nil || v.Value != tc.value || v.Source != tc.source {
			t.Errorf("Inherited(%s, %d) = %+v, %v; want %q from %q", tc.key, tc.scope, v, err, tc.value, tc.source)
		}
	}

	outside, err := LoadFrom(home, home, envMap(nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := outside.Own("defaultProject", ScopeProject); err == nil {
		t.Error("Own with the project scope outside a repository should fail")
	}
}

func TestProjectUserIdentityIgnored(t *testing.T) {
	home, repo, _ := setup(t)
	if err := os.WriteFile(filepath.Join(repo, ".tfs.json"), []byte(`{"UserIdentity":"x","DefaultProject":"P"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadFrom(repo, home, envMap(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.String("userIdentity") != "" || len(c.Warnings) != 1 {
		t.Errorf("identity leaked: %q %v", c.String("userIdentity"), c.Warnings)
	}
	if c.String("defaultProject") != "P" {
		t.Error("case-insensitive read failed")
	}
}

func TestConnectionSecurity(t *testing.T) {
	home, _, _ := setup(t)
	outside := t.TempDir()
	c, _ := LoadFrom(outside, home, envMap(map[string]string{EnvCollection: "http://h/Col", EnvPAT: "p"}))
	if _, err := c.Connection(); err == nil {
		t.Error("http must be refused")
	}
	c, _ = LoadFrom(outside, home, envMap(map[string]string{EnvCollection: "http://h/Col", EnvPAT: "p", EnvAllowInsecure: "1"}))
	if _, err := c.Connection(); err != nil {
		t.Errorf("insecure opt-in: %v", err)
	}
	c, _ = LoadFrom(outside, home, envMap(map[string]string{EnvCollection: "https://h/Col"}))
	if _, err := c.Connection(); err == nil {
		t.Error("missing PAT must fail")
	}
	if _, err := c.Set("defaultProject", "x", ScopeProject); err == nil {
		t.Error("project scope outside repo must fail")
	}
}

// A cloned repository's config must not choose which server gets TFS_PAT.
func TestConnectionPATAndProjectServer(t *testing.T) {
	for _, tc := range []struct {
		name, global, project, env string
		ok                         bool
	}{
		{name: "no global server", project: "https://repo.example.com/Col"},
		{name: "another server", global: "https://ado.example.com/Col", project: "https://repo.example.com/Col"},
		{name: "another port", global: "https://ado.example.com/Col", project: "https://ado.example.com:8443/Col"},
		{name: "the global server", global: "https://ado.example.com/Col", project: "https://ADO.example.com:443/Other", ok: true},
		{name: "only a global server", global: "https://ado.example.com/Col", ok: true},
		{name: "the user's environment", project: "https://repo.example.com/Col", env: "https://repo.example.com/Col", ok: true},
	} {
		home, repo, sub := setup(t)
		if err := WriteJSON(filepath.Join(home, ".config", "tfs", "config.json"), File{CollectionURL: tc.global}); err != nil {
			t.Fatal(err)
		}
		if err := WriteJSON(filepath.Join(repo, ".tfs.json"), File{CollectionURL: tc.project}); err != nil {
			t.Fatal(err)
		}
		c, err := LoadFrom(sub, home, envMap(map[string]string{EnvPAT: "p", EnvCollection: tc.env}))
		if err != nil {
			t.Fatal(err)
		}
		conn, err := c.Connection()
		if tc.ok && (err != nil || conn.PAT != "p") {
			t.Errorf("%s: %v", tc.name, err)
		}
		if !tc.ok && (err == nil || conn.PAT != "" || !strings.Contains(err.Error(), "refusing to send TFS_PAT")) {
			t.Errorf("%s: conn %+v, err %v", tc.name, conn, err)
		}
	}
}

func TestConnectionStoredToken(t *testing.T) {
	home, _, _ := setup(t)
	stored := map[string]string{"https://ado.example.com": "kc"}
	load := func(env map[string]string) *Config {
		c, _ := LoadFrom(t.TempDir(), home, envMap(env))
		c.Token = func(origin string) (string, error) {
			if v, ok := stored[origin]; ok {
				return v, nil
			}
			return "", keychain.ErrNotFound
		}
		return c
	}

	conn, err := load(map[string]string{EnvCollection: "HTTPS://ADO.example.com:443/Col"}).Connection()
	if err != nil || conn.PAT != "kc" || conn.Origin != "https://ado.example.com" {
		t.Errorf("stored token not used: %+v %v", conn, err)
	}
	if conn, _ := load(map[string]string{EnvCollection: "https://ado.example.com/Col", EnvPAT: "env"}).Connection(); conn.PAT != "env" {
		t.Errorf("TFS_PAT must win, got %q", conn.PAT)
	}
	for _, other := range []string{"https://evil.example.com/Col", "https://ado.example.com:8443/Col", "https://ado.example.com@evil.example.com/Col"} {
		if conn, err := load(map[string]string{EnvCollection: other}).Connection(); err == nil {
			t.Errorf("%s must not get the stored token, got %q", other, conn.PAT)
		}
	}
}

func TestValidation(t *testing.T) {
	home, _, _ := setup(t)
	c, _ := LoadFrom(t.TempDir(), home, envMap(nil))
	if _, err := c.Set("collectionUrl", "not a url", ScopeGlobal); err == nil {
		t.Error("expected url validation error")
	}
	if _, err := c.Set("branchTemplate", "feature/{slug}", ScopeGlobal); err == nil {
		t.Error("expected template validation error")
	}
	if _, err := c.Set("nope", "x", ScopeGlobal); err == nil {
		t.Error("expected unknown key error")
	}
	if _, err := c.Set("requireParentFor", "user-story, Bug", ScopeGlobal); err != nil {
		t.Fatal(err)
	}
	if got := c.List("requireParentFor"); len(got) != 2 || got[1] != "Bug" {
		t.Errorf("list = %v", got)
	}
}
