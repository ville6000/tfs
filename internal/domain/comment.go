package domain

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

// User is an identity and its display name: a mention in JSON, and an entry in the user cache.
type User struct {
	GUID        string `json:"guid"`
	DisplayName string `json:"displayName"`
	// Seen is when the user cache last confirmed this entry; zero outside the cache. An empty
	// DisplayName with a Seen time records an id the server could not resolve.
	Seen time.Time `json:"seen,omitzero"`
}

// Comment is a single discussion entry on a work item or pull request. Only ID, Author, Created
// and Text are always set; the rest depend on what the source API reports.
type Comment struct {
	ID      int       `json:"id"`
	Author  string    `json:"author"`
	Created time.Time `json:"created"`
	Text    string    `json:"text"`
	// ParentID is the comment this one replies to (pull request threads); 0 for a top-level comment.
	ParentID int `json:"parentId,omitempty"`
	// Type is the pull request comment type: text, codeChange or system.
	Type           string    `json:"type,omitempty"`
	Updated        time.Time `json:"updated,omitzero"`
	ContentUpdated time.Time `json:"contentUpdated,omitzero"`
	ModifiedBy     string    `json:"modifiedBy,omitempty"`
	Version        int       `json:"version,omitempty"`
	IsDeleted      bool      `json:"isDeleted,omitempty"`
	LikedBy        []string  `json:"likedBy,omitempty"`
	URL            string    `json:"url,omitempty"`
	// Mentions are the users @-mentioned in Text; DisplayName is empty when it could not be resolved.
	Mentions []User `json:"mentions,omitempty"`
}

// CommentThread is a pull request discussion thread, optionally anchored to a file line.
type CommentThread struct {
	ID     int    `json:"id"`
	Status string `json:"status,omitempty"`
	// Resolved reports that Status closes the discussion (see ThreadResolved).
	Resolved  bool      `json:"resolved"`
	FilePath  string    `json:"filePath,omitempty"`
	Line      int       `json:"line,omitempty"`
	Published time.Time `json:"published,omitzero"`
	Updated   time.Time `json:"updated,omitzero"`
	IsDeleted bool      `json:"isDeleted,omitempty"`
	Comments  []Comment `json:"comments"`
}

// ThreadResolved reports whether a thread status closes the discussion: fixed (shown as
// Resolved), wontFix, closed or byDesign.
func ThreadResolved(status string) bool {
	switch status {
	case "fixed", "wontFix", "closed", "byDesign":
		return true
	}
	return false
}

// VisibleThreads returns the threads worth showing a reader: deleted threads, deleted and
// system comments are dropped, and so are threads left without comments. The input is not modified.
func VisibleThreads(threads []CommentThread) []CommentThread {
	var out []CommentThread
	for _, t := range threads {
		if t.IsDeleted {
			continue
		}
		var comments []Comment
		for _, c := range t.Comments {
			if !c.IsDeleted && c.Type != "system" {
				comments = append(comments, c)
			}
		}
		if len(comments) > 0 {
			t.Comments = comments
			out = append(out, t)
		}
	}
	return out
}

// mentionPattern matches an identity mention as Azure DevOps stores it in Markdown: @<GUID>.
var mentionPattern = regexp.MustCompile(`@<([0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12})>`)

// MentionIDs returns the distinct identity ids mentioned in text, lowercased, in order of appearance.
func MentionIDs(text string) []string {
	var ids []string
	for _, m := range mentionPattern.FindAllStringSubmatch(text, -1) {
		if id := strings.ToLower(m[1]); !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// Mentions lists the users mentioned in text, named from names (lowercase id → display name).
// Each GUID is kept exactly as the text writes it — Azure DevOps stores them uppercase — so a
// consumer can find "@<"+GUID+">" in the text; duplicates are matched case-insensitively.
func Mentions(text string, names map[string]string) []User {
	var users []User
	for _, m := range mentionPattern.FindAllStringSubmatch(text, -1) {
		if slices.ContainsFunc(users, func(u User) bool { return strings.EqualFold(u.GUID, m[1]) }) {
			continue
		}
		users = append(users, User{GUID: m[1], DisplayName: names[strings.ToLower(m[1])]})
	}
	return users
}

// ReplaceMentions rewrites each @<GUID> in text as @DisplayName, or as @GUID when the name is
// unknown. GUIDs compare case-insensitively.
func ReplaceMentions(text string, users []User) string {
	return mentionPattern.ReplaceAllStringFunc(text, func(m string) string {
		id := m[2 : len(m)-1]
		for _, u := range users {
			if strings.EqualFold(u.GUID, id) && u.DisplayName != "" {
				return "@" + u.DisplayName
			}
		}
		return "@" + id
	})
}
