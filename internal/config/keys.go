package config

import (
	"fmt"
	"strings"
)

// Key describes a configuration key.
type Key struct {
	Name        string
	Description string
	Default     string
	// GlobalOnly keys are user-specific and never read from or written to a project file.
	GlobalOnly bool
	// Feature is the feature the key is about; it cannot be used while that is off.
	Feature  Feature
	Validate func(string) error

	get func(*File) string
	set func(*File, string)
}

// Keys lists every supported configuration key.
var Keys = []Key{
	{
		Name: "collectionUrl", Description: "Collection URL, e.g. https://ado.example.com/DefaultCollection",
		Validate: ValidateCollectionURL,
		get:      func(f *File) string { return f.CollectionURL },
		set:      func(f *File, v string) { f.CollectionURL = v },
	},
	{
		Name: "defaultProject", Description: "Project used when --project is omitted",
		get: func(f *File) string { return f.DefaultProject },
		set: func(f *File, v string) { f.DefaultProject = v },
	},
	{
		Name: "team", Description: "Team whose board `wi list`/`wi tree` show and whose backlog order the tree changes (default: the whole project, ordered by the default team)",
		get: func(f *File) string { return f.Team },
		set: func(f *File, v string) { f.Team = v },
	},
	{
		Name: "apiVersion", Description: "REST API version sent with every request", Default: DefaultAPIVersion,
		get: func(f *File) string { return f.APIVersion },
		set: func(f *File, v string) { f.APIVersion = v },
	},
	{
		Name: "userIdentity", Description: "Identity '@me' resolves to (skips the server lookup)", GlobalOnly: true,
		get: func(f *File) string { return f.UserIdentity },
		set: func(f *File, v string) { f.UserIdentity = v },
	},
	{
		Name: "sevenPaceUrl", Description: "7pace Timetracker address `worklog` uses, or 'none' when the server has no 7pace; `config wizard` finds it", GlobalOnly: true,
		Validate: func(v string) error {
			if v == NoSevenPace {
				return nil
			}
			return validateSevenPaceURL(v)
		},
		get: func(f *File) string { return f.SevenPaceURL },
		set: func(f *File, v string) { f.SevenPaceURL = v },
	},
	{
		Name: "defaultWorklogType", Description: "Type `worklog` offers first, such as Development; kept per collection", GlobalOnly: true, Feature: Worklogs,
		get: func(f *File) string { return f.worklogDefaults().Type },
		set: func(f *File, v string) {
			d := f.worklogDefaults()
			d.Type = v
			f.setWorklogDefaults(d)
		},
	},
	{
		Name: "worklogItemTypes", Description: "Types `worklog` offers first for single work items, such as '1234=Meeting, 5678=Support'; kept per collection", GlobalOnly: true, Feature: Worklogs,
		Validate: func(v string) error {
			_, err := ParseItemTypes(v)
			return err
		},
		get: func(f *File) string { return FormatItemTypes(f.worklogDefaults().Items) },
		set: func(f *File, v string) {
			d := f.worklogDefaults()
			d.Items, _ = ParseItemTypes(v) // validated before
			f.setWorklogDefaults(d)
		},
	},
	{
		Name: "defaultType", Description: "Work item type for `wi create` when --type is omitted", Default: "Task",
		get: func(f *File) string { return f.DefaultType },
		set: func(f *File, v string) { f.DefaultType = v },
	},
	{
		Name: "branchTemplate", Description: "Branch name for `wi worktree`; placeholders {id} {slug} {type}", Default: "feature/{id}-{slug}",
		Validate: func(v string) error {
			if !strings.Contains(v, "{id}") {
				return fmt.Errorf("branchTemplate must contain {id}")
			}
			return nil
		},
		get: func(f *File) string { return f.BranchTemplate },
		set: func(f *File, v string) { f.BranchTemplate = v },
	},
	{
		Name: "remote", Description: "Git remote used for fetch and `pr create`", Default: "origin",
		get: func(f *File) string { return f.Remote },
		set: func(f *File, v string) { f.Remote = v },
	},
	{
		Name: "requireParentFor", Description: "Comma-separated work item types that `wi create` requires a --parent for",
		get: func(f *File) string { return strings.Join(f.RequireParentFor, ", ") },
		set: func(f *File, v string) { f.RequireParentFor = splitList(v) },
	},
	{
		Name: "releasePipelines", Description: "Comma-separated release pipelines `tfs release` shows (names, \\folder\\name, * wildcards)",
		get: func(f *File) string { return strings.Join(f.ReleasePipelines, ", ") },
		set: func(f *File, v string) { f.ReleasePipelines = splitList(v) },
	},
	{
		Name: "buildPipelines", Description: "Comma-separated build pipelines `tfs build` shows (names, \\folder\\name, * wildcards)",
		get: func(f *File) string { return strings.Join(f.BuildPipelines, ", ") },
		set: func(f *File, v string) { f.BuildPipelines = splitList(v) },
	},
}

// key finds a key by name (case-insensitive). The key of a feature that is off is an error.
func (c *Config) key(name string) (Key, error) {
	for _, k := range Keys {
		if strings.EqualFold(k.Name, name) {
			return k, c.Require(k.Feature)
		}
	}
	var names []string
	for _, k := range Keys {
		if c.Enabled(k.Feature) {
			names = append(names, k.Name)
		}
	}
	return Key{}, fmt.Errorf("unknown config key %q (valid: %s)", name, strings.Join(names, ", "))
}
