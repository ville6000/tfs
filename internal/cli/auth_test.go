package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// sevenPaceEnv configures a home directory whose global config has the server's collection and,
// unless address is empty, that sevenPaceUrl.
func sevenPaceEnv(t *testing.T, serverURL, address string) (home string) {
	t.Helper()
	t.Chdir(t.TempDir())
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("LocalAppData", home) // os.UserCacheDir on Windows
	t.Setenv("TFS_COLLECTION_URL", "")
	t.Setenv("TFS_PAT", "pat")
	t.Setenv("TFS_ALLOW_INSECURE", "1")
	t.Setenv("TFS_7PACE_USER", "")
	t.Setenv("TFS_7PACE_PASSWORD", "")
	if _, err := runCLI(t, "config", "set", "collectionUrl", serverURL+"/Col", "--global"); err != nil {
		t.Fatal(err)
	}
	if address != "" {
		if _, err := runCLI(t, "config", "set", "sevenPaceUrl", address); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func TestAuthLoginSevenPace(t *testing.T) {
	status, requests := 200, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"data":{"activityTypes":[]}}`)
	}))
	defer srv.Close()
	sevenPaceEnv(t, srv.URL, srv.URL+"/api/Col/rest")

	stored := map[string]string{}
	login := func(password string, args ...string) (string, error) {
		var out bytes.Buffer
		app := &App{in: strings.NewReader(password), out: &out, errOut: &out,
			storeSecret: func(account, secret string) error { stored[account] = secret; return nil }}
		root := app.rootCmd("test")
		root.SetArgs(append([]string{"auth", "login"}, args...))
		err := root.Execute()
		return out.String(), err
	}

	for _, tc := range []struct {
		name, password string
		args           []string
		status         int
		err            string
	}{
		{"rejected", "hunter2\n", []string{"--7pace", "--user", `CORP\me`}, 401, "the login was not stored"},
		{"no user", "hunter2\n", []string{"--7pace"}, 200, "--user is required"},
		{"no password", "\n", []string{"--7pace", "--user", `CORP\me`}, 200, "no password given"},
		{"user without --7pace", "hunter2\n", []string{"--user", `CORP\me`}, 200, "--user needs --7pace"},
		{"--7pace with --url", "hunter2\n", []string{"--7pace", "--url", srv.URL + "/Col"}, 200, "none of the others can be"},
	} {
		status = tc.status
		out, err := login(tc.password, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.err)
		}
		if len(stored) != 0 || strings.Contains(out, "hunter2") || (err != nil && strings.Contains(err.Error(), "hunter2")) {
			t.Errorf("%s: stored %v, output %q", tc.name, stored, out)
		}
	}

	// Spaces belong to the password, the line break does not.
	status = 200
	out, err := login(" hunter2 \r\n", "--7pace", "--user", ` CORP\me `)
	if err != nil || strings.Contains(out, "hunter2") || !strings.Contains(out, `Stored the 7pace login of CORP\me`) {
		t.Errorf("login: %q, %v", out, err)
	}
	if got := stored["7pace:"+srv.URL]; got != "CORP\\me\n hunter2 " || len(stored) != 1 {
		t.Errorf("stored = %q", stored)
	}
	before := requests
	if _, err := login("x", "--7pace", "--user", "me@example.com", "--no-verify"); err != nil || requests != before {
		t.Errorf("--no-verify: %v, %d requests", err, requests-before)
	}
}

func TestAuthStatusSevenPace(t *testing.T) {
	sevenPaceEnv(t, "https://ado.example.com", "https://ado.example.com:8090/api/Col/rest")
	t.Setenv("TFS_7PACE_USER", "me")
	out, err := runCLI(t, "auth", "status")
	if err != nil || !strings.Contains(out, "7pace:  https://ado.example.com:8090/api/Col/rest\nlogin:  TFS_7PACE_USER environment variable\n") {
		t.Errorf("status: %v\n%s", err, out)
	}
	if _, err := runCLI(t, "config", "set", "sevenPaceUrl", "none"); err != nil {
		t.Fatal(err)
	}
	if out, err := runCLI(t, "auth", "status"); err != nil || strings.Contains(out, "7pace") || strings.Contains(out, "login:") {
		t.Errorf("status without 7pace: %v\n%s", err, out)
	}
	if _, err := runCLI(t, "auth", "logout", "--7pace"); err == nil || !strings.Contains(err.Error(), "no 7pace address") {
		t.Errorf("logout without 7pace: %v", err)
	}
}
