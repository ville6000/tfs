package config

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// WorklogDefaults are the worklog types offered first in one collection, by name.
type WorklogDefaults struct {
	Type string `json:"type,omitempty"`
	// Items are the types of single work items, by their number.
	Items map[int]string `json:"items,omitempty"`
}

// For returns the names of the types to offer first for a work item, best first.
func (d WorklogDefaults) For(item int) []string { return []string{d.Items[item], d.Type} }

// WorklogDefaults returns the default worklog types of the global collection.
func (c *Config) WorklogDefaults() WorklogDefaults {
	if !c.Enabled(Worklogs) {
		return WorklogDefaults{}
	}
	return c.Global.worklogDefaults()
}

// worklogDefaults returns the defaults of the file's own collection.
func (f *File) worklogDefaults() WorklogDefaults {
	key, err := collectionKey(f.CollectionURL)
	if err != nil {
		return WorklogDefaults{}
	}
	return f.WorklogDefaults[key]
}

// setWorklogDefaults replaces the defaults of the file's own collection. The map is copied, as
// copies of the file share it.
func (f *File) setWorklogDefaults(d WorklogDefaults) {
	key, err := collectionKey(f.CollectionURL)
	if err != nil {
		return
	}
	all := maps.Clone(f.WorklogDefaults)
	if d.Type == "" && len(d.Items) == 0 {
		delete(all, key)
	} else {
		if all == nil {
			all = map[string]WorklogDefaults{}
		}
		all[key] = d
	}
	f.WorklogDefaults = all
}

// ParseItemTypes parses the worklog types of work items, such as "1234=Meeting, 5678=Support",
// with commas or line breaks between them.
func ParseItemTypes(s string) (map[int]string, error) {
	types := map[int]string{}
	for part := range strings.FieldsFuncSeq(s, func(r rune) bool { return r == ',' || r == '\n' }) {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		item, name, _ := strings.Cut(part, "=")
		id, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(item), "#"))
		if name = strings.TrimSpace(name); err != nil || id <= 0 || name == "" {
			return nil, fmt.Errorf("invalid worklog type of a work item %q: write it like 1234=Meeting; a type with a comma in its name cannot be used", part)
		}
		types[id] = name
	}
	return types, nil
}

// FormatItemTypes is the opposite of ParseItemTypes.
func FormatItemTypes(types map[int]string) string {
	parts := make([]string, 0, len(types))
	for _, id := range slices.Sorted(maps.Keys(types)) {
		parts = append(parts, fmt.Sprintf("%d=%s", id, types[id]))
	}
	return strings.Join(parts, ", ")
}
