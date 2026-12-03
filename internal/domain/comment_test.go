package domain

import (
	"strings"
	"testing"
)

func TestVisibleThreads(t *testing.T) {
	text := Comment{ID: 1, Text: "looks good", Type: "text"}
	code := Comment{ID: 2, Text: "suggestion", Type: "codeChange"}
	system := Comment{ID: 3, Text: "voted", Type: "system"}
	deleted := Comment{ID: 4, Text: "gone", Type: "text", IsDeleted: true}
	threads := []CommentThread{
		{ID: 1, Comments: []Comment{text, system, deleted}},
		{ID: 2, Comments: []Comment{system}},
		{ID: 3, Comments: []Comment{deleted}},
		{ID: 4, IsDeleted: true, Comments: []Comment{text}},
		{ID: 5},
		{ID: 6, Comments: []Comment{code}},
	}
	got := VisibleThreads(threads)
	if len(got) != 2 || got[0].ID != 1 || got[1].ID != 6 {
		t.Fatalf("threads: %+v", got)
	}
	if len(got[0].Comments) != 1 || got[0].Comments[0].ID != 1 {
		t.Errorf("thread 1 comments: %+v", got[0].Comments)
	}
	if len(threads[0].Comments) != 3 {
		t.Errorf("input mutated: %+v", threads[0].Comments)
	}
}

func TestMentions(t *testing.T) {
	const a, b = "ae5d2e8c-1a2b-4c3d-9e8f-0123456789ab", "6e5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
	text := "@<AE5D2E8C-1A2B-4C3D-9E8F-0123456789AB> and @<" + b + ">, again @<" + a + ">; not @<nope> or a@b"
	ids := MentionIDs(text)
	if len(ids) != 2 || ids[0] != a || ids[1] != b {
		t.Fatalf("ids: %v", ids)
	}
	users := Mentions(text, map[string]string{a: "Alice"})
	// The GUID is kept as the text first writes it (uppercase here), and the lowercase repeat is
	// the same user.
	if len(users) != 2 || users[0] != (User{GUID: "AE5D2E8C-1A2B-4C3D-9E8F-0123456789AB", DisplayName: "Alice"}) || users[1] != (User{GUID: b}) {
		t.Fatalf("users: %+v", users)
	}
	for _, u := range users {
		if !strings.Contains(text, "@<"+u.GUID+">") {
			t.Errorf("mention GUID %q is not findable in the text", u.GUID)
		}
	}
	want := "@Alice and @" + b + ", again @Alice; not @<nope> or a@b"
	if got := ReplaceMentions(text, users); got != want {
		t.Errorf("replace:\n got %s\nwant %s", got, want)
	}
	if Mentions("no mentions", nil) != nil {
		t.Error("no mentions should give nil")
	}
}

func TestThreadResolved(t *testing.T) {
	for status, want := range map[string]bool{"fixed": true, "wontFix": true, "closed": true, "byDesign": true, "active": false, "pending": false, "unknown": false, "": false} {
		if got := ThreadResolved(status); got != want {
			t.Errorf("%q: got %v", status, got)
		}
	}
}
