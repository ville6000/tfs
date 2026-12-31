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

	"github.com/spf13/cobra"
)

// mentionsWorklogs returns the paragraphs of text that show worklogs or 7pace. Those about
// sevenPaceUrl do not count: it is how the feature is turned on.
func mentionsWorklogs(text string) []string {
	var found []string
	for p := range strings.SplitSeq(text, "\n\n") {
		parts := []string{p}
		if strings.HasPrefix(p, "Keys:") {
			parts = strings.Split(p, "\n")
		}
		for _, part := range parts {
			low := strings.ToLower(part)
			if (strings.Contains(low, "7pace") || strings.Contains(low, "worklog")) && !strings.Contains(part, "sevenPaceUrl") {
				found = append(found, part)
			}
		}
	}
	return found
}

// help returns what a user can see of cmd and the commands under it.
func help(cmd *cobra.Command) string {
	if cmd.Hidden {
		return ""
	}
	text := cmd.Short + "\n\n" + cmd.Long + "\n\n" + strings.ReplaceAll(cmd.UsageString(), "\n", "\n\n") + "\n\n"
	for _, c := range cmd.Commands() {
		text += help(c)
	}
	return text
}

// Without 7pace, nothing shows that tfs can log hours, and asking for it only says how to turn
// it on. The test's name is part of the paths it prints, so it must not name the feature.
func TestFeatureHiddenUntilSetUp(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(404)
	}))
	defer srv.Close()
	for _, tc := range []struct{ name, address, want string }{
		{"not set up", "", "tfs config wizard --global"},
		{"checked and not there", "none", "has no 7pace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sevenPaceEnv(t, srv.URL, tc.address)
			shown := help((&App{out: io.Discard, errOut: io.Discard}).rootCmd("test"))
			for _, args := range [][]string{{"--help"}, {"config", "list"}, {"config", "list", "--json"}, {"auth", "status"}, {"__complete", ""}, {"__complete", "auth", "login", "--"}} {
				out, err := runCLI(t, args...)
				if err != nil {
					t.Fatal(args, err)
				}
				shown += "\n\n" + strings.ReplaceAll(out, "\n", "\n\n")
			}
			_, err := runCLI(t, "config", "get", "nope")
			if found := mentionsWorklogs(shown + "\n\n" + strings.ReplaceAll(err.Error(), "sevenPaceUrl", "")); len(found) > 0 {
				t.Errorf("shown:\n%s", strings.Join(found, "\n---\n"))
			}
			for _, args := range [][]string{{"worklog"}, {"worklog", "add", "42", "1h", "-t", "development"}, {"worklog", "list", "--json"}, {"worklogs", "--help"},
				{"config", "get", "defaultWorklogType"}, {"config", "set", "worklogItemTypes", "1=Meeting"}, {"auth", "login", "--7pace", "--user", "me"}} {
				if out, err := runCLI(t, args...); err == nil || !strings.Contains(err.Error(), tc.want) || out != "" {
					t.Errorf("%v: %q, %v", args, out, err)
				}
			}
			if requests != 0 {
				t.Errorf("%d requests were sent", requests)
			}
		})
	}

	// With it, the same places show it, so the checks above can fail.
	sevenPaceEnv(t, srv.URL, srv.URL+"/api/Col/rest")
	if n := len(mentionsWorklogs(help((&App{out: io.Discard, errOut: io.Discard}).rootCmd("test")))); n < 10 {
		t.Errorf("only %d mentions with 7pace", n)
	}
	if out, err := runCLI(t, "config", "list"); err != nil || !strings.Contains(out, "defaultWorklogType") || !strings.Contains(out, "worklogItemTypes") {
		t.Errorf("config list: %v\n%s", err, out)
	}
}

// Finding out which features are on must not get in the way of the commands that fix a config.
func TestHelpWithBrokenConfig(t *testing.T) {
	home := sevenPaceEnv(t, "https://ado.example.com", "")
	if err := os.WriteFile(filepath.Join(home, ".config", "tfs", "config.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--help"}, {"config", "--help"}, {"--version"}} {
		if out, errOut, err := runCLIWith(t, nil, args...); err != nil || out == "" || errOut != "" {
			t.Errorf("%v: %q, %q, %v", args, out, errOut, err)
		}
	}
	if _, err := runCLI(t, "worklog", "list"); err == nil || !strings.Contains(err.Error(), "could not parse config file") {
		t.Errorf("worklog: %v", err)
	}
}

// A warning about the config is printed once, and only by commands that use the config.
func TestConfigWarningPrintedOnce(t *testing.T) {
	sevenPaceEnv(t, "https://ado.example.com", "")
	if err := os.Mkdir(".git", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".tfs.json", []byte(`{"userIdentity":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errOut, err := runCLIWith(t, nil, "--help"); err != nil || errOut != "" {
		t.Errorf("--help: %q, %v", errOut, err)
	}
	if _, errOut, err := runCLIWith(t, nil, "config", "list"); err != nil || strings.Count(errOut, "ignoring userIdentity") != 1 {
		t.Errorf("config list: %q, %v", errOut, err)
	}
}

// First set-up: the wizard runs before there is a token, so storing one checks for 7pace.
func TestAuthLoginChecksSevenPace(t *testing.T) {
	checks := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/connectionData"):
			_, _ = io.WriteString(w, `{"authenticatedUser":{"id":"1","providerDisplayName":"Me"}}`)
		case strings.HasSuffix(r.URL.Path, "/InstalledApps"):
			checks++
			if _, pat, _ := r.BasicAuth(); pat != "new token" {
				t.Errorf("checked with %q", pat)
			}
			_, _ = io.WriteString(w, `{"value":[{"extensionId":"TimetrackerOnPremises","baseUri":"`+srv.URL+`"}]}`)
		default:
			_, _ = io.WriteString(w, `{"data":{}}`)
		}
	}))
	defer srv.Close()
	for _, tc := range []struct {
		name   string
		args   []string
		checks int
		after  string
	}{
		{"another collection", []string{"--url", srv.URL + "/Other"}, 0, ""},
		{"without contacting the server", []string{"--no-verify"}, 0, ""},
		{"the global collection", nil, 1, srv.URL + "/api/Col/rest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checks = 0
			sevenPaceEnv(t, srv.URL, "")
			t.Setenv("TFS_PAT", "")
			var out, errOut bytes.Buffer
			app := &App{in: strings.NewReader("new token\n"), out: &out, errOut: &errOut, storeSecret: func(_, _ string) error { return nil }}
			root := app.rootCmd("test")
			root.SetArgs(append([]string{"auth", "login"}, tc.args...))
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			if checks != tc.checks || strings.Contains(errOut.String(), "tfs auth login --7pace") != (tc.checks > 0) {
				t.Errorf("%d checks, stderr %q", checks, errOut.String())
			}
			if got, err := runCLI(t, "config", "get", "sevenPaceUrl"); err != nil || strings.TrimSpace(got) != tc.after {
				t.Errorf("sevenPaceUrl = %q, %v", got, err)
			}
		})
	}
}
