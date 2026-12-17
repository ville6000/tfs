// Package config loads and writes the tfs configuration: a global file (XDG / ~/.config/tfs)
// merged field-by-field under an optional per-project file found at the git repository root.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ville6000/tfs/internal/keychain"
)

// Environment variables.
const (
	EnvPAT           = "TFS_PAT"
	EnvAllowInsecure = "TFS_ALLOW_INSECURE"
	EnvCollection    = "TFS_COLLECTION_URL"
	EnvXDGConfigHome = "XDG_CONFIG_HOME"
)

// DefaultAPIVersion is the REST API version used when none is configured. 6.0 is supported by
// Azure DevOps Server 2020 and later.
const DefaultAPIVersion = "6.0"

const (
	toolDir     = "tfs"
	fileName    = "config.json"
	projectName = "tfs.json"
)

// File is the on-disk configuration format. All fields are optional.
type File struct {
	CollectionURL    string   `json:"collectionUrl,omitempty"`
	DefaultProject   string   `json:"defaultProject,omitempty"`
	Team             string   `json:"team,omitempty"`
	APIVersion       string   `json:"apiVersion,omitempty"`
	UserIdentity     string   `json:"userIdentity,omitempty"`
	DefaultType      string   `json:"defaultType,omitempty"`
	BranchTemplate   string   `json:"branchTemplate,omitempty"`
	Remote           string   `json:"remote,omitempty"`
	RequireParentFor []string `json:"requireParentFor,omitempty"`
	ReleasePipelines []string `json:"releasePipelines,omitempty"`
	BuildPipelines   []string `json:"buildPipelines,omitempty"`
}

// Config is the loaded global and project configuration.
type Config struct {
	GlobalPath string
	// ProjectRoot is the enclosing git repository root, or "" outside a repository.
	ProjectRoot string
	// ProjectPath is the existing project config file, or "" if there is none.
	ProjectPath string
	Global      File
	Project     File
	Warnings    []string
	// Token returns the stored token for a server origin (see Origin); nil disables the lookup.
	Token func(origin string) (string, error)

	env func(string) string
}

// Load reads configuration for the current working directory.
func Load() (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("cannot determine home directory: %w", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	c, err := LoadFrom(cwd, home, os.Getenv)
	if err != nil {
		return nil, err
	}
	c.Token = keychain.Get
	return c, nil
}

// LoadFrom reads configuration for the given directory, home and environment (for tests).
func LoadFrom(cwd, home string, env func(string) string) (*Config, error) {
	c := &Config{env: env, GlobalPath: ResolveGlobalPath(env, home, fileExists)}
	if err := readFile(c.GlobalPath, &c.Global); err != nil {
		return nil, err
	}
	if root := FindProjectRoot(cwd); root != "" {
		c.ProjectRoot = root
		for _, p := range ProjectCandidates(root) {
			if fileExists(p) {
				c.ProjectPath = p
				break
			}
		}
		if c.ProjectPath != "" {
			if err := readFile(c.ProjectPath, &c.Project); err != nil {
				return nil, err
			}
			if c.Project.UserIdentity != "" {
				c.Warnings = append(c.Warnings, fmt.Sprintf(
					"ignoring userIdentity in project config %s; it is user-specific and belongs in the global config", c.ProjectPath))
				c.Project.UserIdentity = ""
			}
		}
	}
	return c, nil
}

// GlobalCandidates lists global config locations in priority order.
func GlobalCandidates(env func(string) string, home string) []string {
	var out []string
	if xdg := env(EnvXDGConfigHome); xdg != "" && filepath.IsAbs(xdg) {
		out = append(out, filepath.Join(xdg, toolDir, fileName))
	}
	return append(out, filepath.Join(home, ".config", toolDir, fileName))
}

// ResolveGlobalPath returns the first existing global config, or the preferred location.
func ResolveGlobalPath(env func(string) string, home string, exists func(string) bool) string {
	c := GlobalCandidates(env, home)
	for _, p := range c {
		if exists(p) {
			return p
		}
	}
	return c[0]
}

// FindProjectRoot walks up from dir to the nearest directory containing .git.
func FindProjectRoot(dir string) string {
	dir, _ = filepath.Abs(dir)
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// ProjectCandidates lists project config locations under a root in priority order. The first
// one is where a new project config is created.
func ProjectCandidates(root string) []string {
	return []string{
		filepath.Join(root, ".config", projectName),
		filepath.Join(root, "."+projectName),
	}
}

// Scope selects which file a write goes to.
type Scope int

// Write scopes.
const (
	// ScopeAuto writes to the project file inside a repository, otherwise to the global file.
	ScopeAuto Scope = iota
	ScopeGlobal
	ScopeProject
)

// Value is an effective configuration value and the file it came from.
type Value struct {
	Value  string
	Source string // file path, "env", "default", or "" when unset
}

// Get returns the effective value of a key.
func (c *Config) Get(name string) (Value, error) {
	k, err := LookupKey(name)
	if err != nil {
		return Value{}, err
	}
	if k.Name == "collectionUrl" {
		if v := c.getenv(EnvCollection); v != "" {
			return Value{v, "env " + EnvCollection}, nil
		}
	}
	if !k.GlobalOnly {
		if v := k.get(&c.Project); v != "" {
			return Value{v, c.ProjectPath}, nil
		}
	}
	if v := k.get(&c.Global); v != "" {
		return Value{v, c.GlobalPath}, nil
	}
	if k.Default != "" {
		return Value{k.Default, "default"}, nil
	}
	return Value{}, nil
}

// String returns the effective value of a key, or "".
func (c *Config) String(name string) string {
	v, _ := c.Get(name)
	return v.Value
}

// List returns the effective value of a list key.
func (c *Config) List(name string) []string { return splitList(c.String(name)) }

// TargetPath returns the file a write with the given scope would modify.
func (c *Config) TargetPath(name string, scope Scope) (string, error) {
	k, err := LookupKey(name)
	if err != nil {
		return "", err
	}
	if k.GlobalOnly || scope == ScopeGlobal {
		return c.GlobalPath, nil
	}
	if c.ProjectRoot == "" {
		if scope == ScopeProject {
			return "", errors.New("not inside a git repository; cannot write a project config")
		}
		return c.GlobalPath, nil
	}
	if c.ProjectPath != "" {
		return c.ProjectPath, nil
	}
	return ProjectCandidates(c.ProjectRoot)[0], nil
}

// Own returns what the file a write with the given scope would modify sets a key to, or "" when
// that file doesn't set it.
func (c *Config) Own(name string, scope Scope) (string, error) {
	k, f, _, err := c.file(name, scope)
	if err != nil {
		return "", err
	}
	return k.get(f), nil
}

// Inherited returns what a key falls back to when the file a write with the given scope would
// modify doesn't set it: the global value or else the built-in default under a project file, the
// built-in default under the global file. Environment overrides are left out.
func (c *Config) Inherited(name string, scope Scope) (Value, error) {
	k, _, path, err := c.file(name, scope)
	if err != nil {
		return Value{}, err
	}
	if path != c.GlobalPath {
		if v := k.get(&c.Global); v != "" {
			return Value{v, c.GlobalPath}, nil
		}
	}
	if k.Default != "" {
		return Value{k.Default, "default"}, nil
	}
	return Value{}, nil
}

// file returns the key, the loaded file a write with the given scope would modify, and its path.
func (c *Config) file(name string, scope Scope) (Key, *File, string, error) {
	k, err := LookupKey(name)
	if err != nil {
		return Key{}, nil, "", err
	}
	path, err := c.TargetPath(name, scope)
	if err != nil {
		return Key{}, nil, "", err
	}
	if path == c.GlobalPath {
		return k, &c.Global, path, nil
	}
	return k, &c.Project, path, nil
}

// Set writes a key and returns the path written. An empty value removes the key.
func (c *Config) Set(name, value string, scope Scope) (string, error) {
	k, f, path, err := c.file(name, scope)
	if err != nil {
		return "", err
	}
	value = strings.TrimSpace(value)
	if value != "" && k.Validate != nil {
		if err := k.Validate(value); err != nil {
			return "", err
		}
	}
	if f == &c.Project {
		c.ProjectPath = path
	}
	k.set(f, value)
	return path, WriteJSON(path, f)
}

// Connection is everything needed to talk to the server.
type Connection struct {
	CollectionURL string
	// Origin is the normalized scheme://host[:port] of CollectionURL; stored tokens are keyed by it.
	Origin     string
	APIVersion string
	PAT        string
}

// Origin returns the normalized scheme://host[:port] of a URL, which is what a stored token is
// bound to: pointing collectionUrl at another server never sends it the token.
func Origin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("invalid collection URL %q", raw)
	}
	if u.User != nil {
		return "", fmt.Errorf("collection URL %q must not contain credentials", raw)
	}
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host, nil
}

// Connection validates and returns the server connection settings. The token comes from
// TFS_PAT, or else from the token stored for the collection's origin. TFS_PAT is refused when a
// project config picks a server other than the global collectionUrl's.
func (c *Config) Connection() (Connection, error) {
	collection, _ := c.Get("collectionUrl")
	raw := collection.Value
	if raw == "" {
		return Connection{}, fmt.Errorf("no collection URL configured; run `tfs config wizard` or `tfs config set collectionUrl <url>`")
	}
	origin, err := Origin(raw)
	if err != nil {
		return Connection{}, err
	}
	u, _ := url.Parse(strings.TrimSpace(raw))
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !c.AllowInsecure() {
			return Connection{}, fmt.Errorf("refusing to send the personal access token over http; use https, or set %s=1 (development only)", EnvAllowInsecure)
		}
	default:
		return Connection{}, fmt.Errorf("unsupported collection URL scheme %q; only https is supported", u.Scheme)
	}
	pat := strings.TrimSpace(c.getenv(EnvPAT))
	if pat != "" && collection.Source == c.ProjectPath {
		// Unlike a stored token, TFS_PAT is not bound to a server, and anyone can put a project
		// config in a repository you clone.
		if global, err := Origin(c.Global.CollectionURL); err != nil || global != origin {
			return Connection{}, fmt.Errorf("refusing to send %s to %s: that server comes from this repository's %s, not from you; "+
				"if you trust it, set %s=<url>, or run `tfs config set collectionUrl <url> --global`", EnvPAT, origin, c.ProjectPath, EnvCollection)
		}
	}
	if pat == "" && c.Token != nil {
		stored, err := c.Token(origin)
		switch {
		case err == nil:
			pat = strings.TrimSpace(stored)
		case !errors.Is(err, keychain.ErrNotFound) && !errors.Is(err, keychain.ErrUnsupported):
			return Connection{}, fmt.Errorf("could not read the token for %s: %w", origin, err)
		}
	}
	if pat == "" {
		return Connection{}, fmt.Errorf("no personal access token for %s; run `tfs auth login`, or set the %s environment variable", origin, EnvPAT)
	}
	return Connection{
		CollectionURL: strings.TrimRight(strings.TrimSpace(raw), "/"),
		Origin:        origin,
		APIVersion:    c.String("apiVersion"),
		PAT:           pat,
	}, nil
}

// AllowInsecure reports whether TFS_ALLOW_INSECURE permits sending the token over http.
func (c *Config) AllowInsecure() bool { return truthy(c.getenv(EnvAllowInsecure)) }

func (c *Config) getenv(k string) string {
	if c.env == nil {
		return os.Getenv(k)
	}
	return c.env(k)
}

// ValidateCollectionURL checks that a collection URL is an absolute http(s) URL.
func ValidateCollectionURL(v string) error {
	u, err := url.Parse(strings.TrimSpace(v))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("collection URL must be an absolute https URL, e.g. https://ado.example.com/DefaultCollection")
	}
	return nil
}

func truthy(v string) bool {
	return slices.Contains([]string{"1", "true", "yes"}, strings.ToLower(strings.TrimSpace(v)))
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func readFile(path string, into *File) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("could not parse config file %s: %w", path, err)
	}
	return nil
}

// WriteJSON atomically writes v as indented JSON to path with mode 0600 (Unix; Windows only has a
// read-only bit). A missing parent directory is created 0700; an existing one keeps its mode.
func WriteJSON(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tfs-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func splitList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
