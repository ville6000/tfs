package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ville6000/tfs/internal/tui"
)

// wizardRun runs `tfs config wizard` with the scope question and the form replaced: ask answers
// the question (nil fails the test if it is asked) and edit changes the form's values.
func wizardRun(t *testing.T, ask func(project *bool) error, edit func(*tui.WizardValues, tui.WizardOptions), args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	app := &App{out: &out, errOut: &errOut,
		askWizardScope: func(project *bool, _, _ string) error {
			if ask == nil {
				t.Fatal("the wizard asked where to save")
			}
			return ask(project)
		},
		runWizard: func(v *tui.WizardValues, opts tui.WizardOptions) error {
			edit(v, opts)
			return nil
		},
	}
	root := app.rootCmd("test")
	root.SetArgs(append([]string{"config", "wizard"}, args...))
	err := root.Execute()
	return out.String(), err
}

func readJSON(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(b)), "")
}

// The wizard checks the server for 7pace after setting up the global config, and saves only an
// answer it is sure of.
func TestConfigWizardChecksSevenPace(t *testing.T) {
	const manual = "https://time.example.com/api/Col/rest"
	for _, tc := range []struct {
		name, before string
		extension    string // the one the server lists
		status       int
		args         []string
		after        string // SERVER stands for the server's address
		errOut       string
		checks       int
	}{
		{name: "found", extension: "TimetrackerOnPremises", status: 200, after: "SERVER/api/Col/rest", errOut: "Found 7pace at SERVER/api/Col/rest", checks: 1},
		{name: "not installed", extension: "boards", status: 200, after: "none", errOut: "The server has no 7pace", checks: 1},
		{name: "installed since", before: "none", extension: "TimetrackerOnPremises", status: 200, after: "SERVER/api/Col/rest", checks: 1},
		{name: "could not tell", status: 403, errOut: "warning: could not check whether the server has 7pace", checks: 1},
		{name: "could not tell again", before: "none", status: 500, after: "none", errOut: "warning: could not check", checks: 1},
		{name: "set by hand", before: manual, extension: "boards", status: 200, after: manual},
		{name: "repository config", extension: "TimetrackerOnPremises", status: 200, args: []string{"--local"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checks := 0
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/Col/rest/activityTypes" {
					_, _ = io.WriteString(w, `{"data":{}}`)
					return
				}
				checks++
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"value":[{"extensionId":"`+tc.extension+`","baseUri":"`+srv.URL+`"}]}`)
			}))
			defer srv.Close()
			sevenPaceEnv(t, srv.URL, tc.before)
			args := []string{"config", "wizard", "--global"}
			if tc.args != nil {
				if err := os.Mkdir(".git", 0o755); err != nil {
					t.Fatal(err)
				}
				args = append(args[:2], tc.args...)
			}
			var out, errOut bytes.Buffer
			app := &App{out: &out, errOut: &errOut, runWizard: func(v *tui.WizardValues, _ tui.WizardOptions) error {
				v.DefaultProject = "P"
				return nil
			}}
			root := app.rootCmd("test")
			root.SetArgs(args)
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			server := func(s string) string { return strings.ReplaceAll(s, "SERVER", srv.URL) }
			if !strings.Contains(errOut.String(), server(tc.errOut)) || checks != tc.checks {
				t.Errorf("%d checks, want %d; stderr %q, want %q", checks, tc.checks, errOut.String(), server(tc.errOut))
			}
			got, _, err := runCLIWith(t, nil, "config", "get", "sevenPaceUrl")
			if err != nil || strings.TrimSpace(got) != server(tc.after) {
				t.Errorf("sevenPaceUrl = %q, %v; want %q", got, err, server(tc.after))
			}
		})
	}
}

func TestConfigWizardProjectOverride(t *testing.T) {
	// The server is not asked about 7pace successfully, so the wizard saves nothing about it.
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	collection := srv.URL + "/Col"
	t.Setenv("TFS_ALLOW_INSECURE", "1")
	home, repo := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("TFS_COLLECTION_URL", "")
	t.Setenv("TFS_PAT", "x")
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	globalPath := filepath.Join(home, ".config", "tfs", "config.json")
	projectPath := filepath.Join(repo, ".config", "tfs.json")
	global := `{"collectionUrl":"` + collection + `","defaultProject":"Global","apiVersion":"6.0"}`

	// First run inside the repository, before any project config: set up the global config.
	out, err := wizardRun(t, func(project *bool) error {
		if *project {
			t.Error("without a global config the wizard should preselect it")
		}
		return nil
	}, func(v *tui.WizardValues, opts tui.WizardOptions) {
		if opts.Project || opts.Path != globalPath || opts.Fallback.APIVersion != "6.0" || v.APIVersion != "" {
			t.Errorf("global form = %+v, %+v", v, opts)
		}
		v.CollectionURL, v.DefaultProject, v.APIVersion = collection, "Global", " 6.0 "
	})
	if err != nil || !strings.Contains(out, "Saved "+globalPath) {
		t.Fatalf("global run: %v\n%s", err, out)
	}
	if got := readJSON(t, globalPath); got != global {
		t.Errorf("global config = %s", got)
	}

	// Now the repository is preselected, and only the value changed lands in its config.
	out, err = wizardRun(t, func(project *bool) error {
		if !*project {
			t.Error("with a global config the wizard should preselect the repository")
		}
		return nil
	}, func(v *tui.WizardValues, opts tui.WizardOptions) {
		if !opts.Project || opts.Path != projectPath || *v != (tui.WizardValues{UserIdentity: v.UserIdentity}) {
			t.Errorf("project form = %+v, %+v", v, opts)
		}
		if f := opts.Fallback; f.CollectionURL != collection || f.DefaultProject != "Global" || f.BranchTemplate != "feature/{id}-{slug}" {
			t.Errorf("fallbacks = %+v", f)
		}
		v.DefaultProject = "Repo"
	})
	if err != nil || !strings.Contains(out, "Saved "+projectPath) || strings.Contains(out, globalPath) {
		t.Fatalf("project run: %v\n%s", err, out)
	}
	if got := readJSON(t, projectPath); got != `{"defaultProject":"Repo"}` {
		t.Errorf("project config = %s", got)
	}
	if got := readJSON(t, globalPath); got != global {
		t.Errorf("global config changed to %s", got)
	}
	if out, err := runCLI(t, "config", "get", "defaultProject"); err != nil || out != "Repo\n" {
		t.Errorf("defaultProject = %q, %v", out, err)
	}

	// An existing project config is preselected and prefilled; leaving it alone writes nothing.
	out, err = wizardRun(t, func(project *bool) error {
		if !*project {
			t.Error("an existing project config should be preselected")
		}
		return nil
	}, func(v *tui.WizardValues, _ tui.WizardOptions) {
		if v.DefaultProject != "Repo" {
			t.Errorf("prefilled defaultProject = %q", v.DefaultProject)
		}
	})
	if err != nil || !strings.Contains(out, "No changes") {
		t.Errorf("unchanged run: %v\n%s", err, out)
	}

	// --local skips the question; clearing a field removes the override.
	if _, err := wizardRun(t, nil, func(v *tui.WizardValues, _ tui.WizardOptions) {
		v.DefaultProject, v.BranchTemplate = "", "{type}/{id}"
	}, "--local"); err != nil {
		t.Fatal(err)
	}
	if got := readJSON(t, projectPath); got != `{"branchTemplate":"{type}/{id}"}` {
		t.Errorf("project config = %s", got)
	}

	// --global edits the global file's own values, whatever the repository overrides.
	if _, err := wizardRun(t, nil, func(v *tui.WizardValues, opts tui.WizardOptions) {
		if opts.Project || v.BranchTemplate != "" || v.DefaultProject != "Global" {
			t.Errorf("global form = %+v, %+v", v, opts)
		}
		v.UserIdentity = "me@example.com"
	}, "--global"); err != nil {
		t.Fatal(err)
	}
	if got := readJSON(t, globalPath); !strings.Contains(got, `"userIdentity":"me@example.com"`) {
		t.Errorf("global config = %s", got)
	}

	// --local needs a repository.
	t.Chdir(home)
	if _, err := wizardRun(t, nil, func(*tui.WizardValues, tui.WizardOptions) {
		t.Error("the form must not open outside a repository with --local")
	}, "--local"); err == nil {
		t.Error("--local outside a repository should fail")
	}
}
