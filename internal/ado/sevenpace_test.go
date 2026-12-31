package ado

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ville6000/tfs/internal/domain"
)

const (
	worklogA = "3fa85f64-5717-4562-b3fc-2c963f66afa6"
	worklogB = "4fa85f64-5717-4562-b3fc-2c963f66afa6"
	devType  = "5fa85f64-5717-4562-b3fc-2c963f66afa6"
)

// ntlmMessage returns the type of the NTLM message in an Authorization header: 1 negotiate,
// 3 sign-in, 0 for no header and -1 for anything else.
func ntlmMessage(auth string) int {
	if auth == "" {
		return 0
	}
	_, token, _ := strings.Cut(auth, " ")
	raw, err := base64.StdEncoding.DecodeString(token)
	if err != nil || len(raw) < 12 || string(raw[:8]) != "NTLMSSP\x00" {
		return -1
	}
	return int(binary.LittleEndian.Uint32(raw[8:]))
}

// ntlmChallenge is a minimal NTLM challenge: Unicode, NTLM and target info with one name.
func ntlmChallenge() string {
	info := []byte{2, 0, 2, 0, 'D', 0, 0, 0, 0, 0}
	b := binary.LittleEndian.AppendUint32([]byte("NTLMSSP\x00"), 2)
	b = append(b, 0, 0, 0, 0, 48, 0, 0, 0)
	b = binary.LittleEndian.AppendUint32(b, 1|1<<9|1<<19|1<<23)
	b = append(b, 1, 2, 3, 4, 5, 6, 7, 8, 0, 0, 0, 0, 0, 0, 0, 0)
	b = binary.LittleEndian.AppendUint16(b, uint16(len(info)))
	b = binary.LittleEndian.AppendUint16(b, uint16(len(info)))
	b = binary.LittleEndian.AppendUint32(b, 48)
	return base64.StdEncoding.EncodeToString(append(b, info...))
}

// ntlmServer asks for Windows sign-in on every request and calls signedIn for those that have
// it. attempts counts the sign-ins, right or wrong.
func ntlmServer(t *testing.T, signedIn http.HandlerFunc) (s *SevenPace, attempts *atomic.Int32) {
	t.Helper()
	attempts = new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch ntlmMessage(r.Header.Get("Authorization")) {
		case 0:
			w.Header().Add("WWW-Authenticate", "Negotiate")
			w.Header().Add("WWW-Authenticate", "NTLM")
			w.WriteHeader(401)
		case 1:
			w.Header().Set("WWW-Authenticate", "NTLM "+ntlmChallenge())
			w.WriteHeader(401)
		case 3:
			attempts.Add(1)
			signedIn(w, r)
		default:
			t.Errorf("sent %q", r.Header.Get("Authorization"))
		}
	}))
	t.Cleanup(srv.Close)
	return NewSevenPace(srv.URL+"/api/Col/rest/", `CORP\me`, "hunter2"), attempts
}

// openServer answers without asking for a sign-in, to test what is sent and read.
func openServer(t *testing.T, answer func(r *http.Request, body string) (int, string)) (*SevenPace, *[]recorded) {
	t.Helper()
	var reqs []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		reqs = append(reqs, recorded{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Content-Type"), r.Header.Get("Authorization"), string(b)})
		status, reply := answer(r, string(b))
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return NewSevenPace(srv.URL+"/api/Col/rest", `CORP\me`, "hunter2"), &reqs
}

func worklogJSON(id, timestamp, typeID string) string {
	kind := "null"
	if typeID != "" {
		kind = fmt.Sprintf(`{"id":%q,"name":"Development","color":"fff"}`, typeID)
	}
	return fmt.Sprintf(`{"id":%q,"timestamp":%q,"length":5400,"workItemId":42,"comment":"Status","activityType":%s}`, id, timestamp, kind)
}

func TestSevenPaceSignIn(t *testing.T) {
	s, attempts := ntlmServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"enabled":true,"activityTypes":[{"id":"`+devType+`","name":"Development","color":"fff"}]}}`)
	})
	types, err := s.WorklogTypes(context.Background())
	if err != nil || len(types) != 1 || types[0] != (domain.WorklogType{ID: devType, Name: "Development"}) || attempts.Load() != 1 {
		t.Errorf("types = %+v, %v after %d sign-ins", types, err, attempts.Load())
	}

	// A wrong password is tried once: every try counts towards locking the account.
	s, attempts = ntlmServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) })
	if _, err := s.WorklogTypes(context.Background()); err == nil || !strings.Contains(err.Error(), "tfs auth login --7pace") ||
		strings.Contains(err.Error(), "personal access token") || attempts.Load() != 1 {
		t.Errorf("rejected: %v after %d sign-ins", err, attempts.Load())
	}
	// Nor is it tried again by what is asked for next, even all at once.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, _, err := s.Worklogs(context.Background(), time.Now(), time.Now().AddDate(1, 0, 0)); err == nil || !strings.Contains(err.Error(), "tfs auth login --7pace") {
				t.Errorf("after the rejection: %v", err)
			}
		})
	}
	wg.Wait()
	if attempts.Load() != 1 {
		t.Errorf("%d sign-ins with a wrong password", attempts.Load())
	}

	// A connection lost during the signed-in request is not a refused login.
	s, attempts = ntlmServer(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	_, err = s.CreateWorklog(context.Background(), domain.Worklog{WorkItemID: 42, Seconds: 60})
	if err == nil || !strings.Contains(err.Error(), "may have been logged") || strings.Contains(err.Error(), "password") || attempts.Load() != 1 {
		t.Errorf("lost connection: %v after %d sign-ins", err, attempts.Load())
	}
}

// Signing in sends a request more than once. The one that counts must have the whole body, and
// must be carried out once.
func TestSevenPaceSignInKeepsTheBody(t *testing.T) {
	var changes []string
	s, _ := ntlmServer(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch r.Method {
		case http.MethodPost:
			changes = append(changes, "POST "+strings.TrimSpace(string(b)))
			_, _ = io.WriteString(w, `{"data":{"id":"`+worklogA+`"}}`)
		case http.MethodDelete:
			changes = append(changes, "DELETE "+r.URL.Path)
		default:
			_, _ = io.WriteString(w, `{"data":`+worklogJSON(worklogA, "2026-12-02T09:30:00", devType)+`}`)
		}
	})
	entry := domain.Worklog{Start: time.Date(2026, 12, 2, 9, 30, 0, 0, time.Local), Seconds: 5400, WorkItemID: 42, TypeID: devType, Comment: "Status"}
	if w, err := s.CreateWorklog(context.Background(), entry); err != nil || w.ID != worklogA {
		t.Errorf("create: %+v, %v", w, err)
	}
	if err := s.DeleteWorklog(context.Background(), worklogA); err != nil {
		t.Errorf("delete: %v", err)
	}
	want := []string{
		`POST {"timeStamp":"2026-12-02T09:30:00","length":5400,"workItemId":42,"comment":"Status","activityTypeId":"` + devType + `"}`,
		"DELETE /api/Col/rest/workLogs/" + worklogA,
	}
	if !slices.Equal(changes, want) {
		t.Errorf("signed-in changes:\n%q\nwant\n%q", changes, want)
	}
}

func TestSevenPaceNeverSendsBasic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth := r.Header.Get("Authorization"); auth != "" {
			t.Errorf("sent %q", auth)
		}
		w.Header().Set("WWW-Authenticate", "Basic")
		w.WriteHeader(401)
	}))
	t.Cleanup(srv.Close)
	if _, err := NewSevenPace(srv.URL+"/api/Col/rest", "me", "hunter2").WorklogTypes(context.Background()); err == nil {
		t.Error("expected an error")
	}
}

// IIS prefers HTTP/2, over which it has no Windows sign-in.
func TestSevenPaceUsesHTTP1(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Proto != "HTTP/1.1" {
			t.Errorf("request over %s", r.Proto)
		}
		_, _ = io.WriteString(w, `{"data":{"activityTypes":[]}}`)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	s := NewSevenPace(srv.URL+"/api/Col/rest", "me", "p")
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	s.c.http.Transport.(ntlmTransport).next.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: roots}
	if _, err := s.WorklogTypes(context.Background()); err != nil {
		t.Error(err)
	}
}

func TestWorklogTypesTurnedOff(t *testing.T) {
	s, _ := openServer(t, func(*http.Request, string) (int, string) {
		return 200, `{"data":{"enabled":false,"activityTypes":[{"id":"` + devType + `","name":"Development"}]}}`
	})
	if types, err := s.WorklogTypes(context.Background()); err != nil || len(types) != 0 {
		t.Errorf("types = %+v, %v", types, err)
	}
}

func TestWorklogs(t *testing.T) {
	from := time.Date(2026, 12, 2, 0, 0, 0, 0, time.Local)
	to := from.AddDate(0, 0, 1)
	reply := ""
	s, reqs := openServer(t, func(*http.Request, string) (int, string) { return 200, `{"data":[` + reply + `]}` })

	// The clock time counts, with or without an offset; missing values are fine.
	reply = worklogJSON(worklogB, "2026-12-02T13:00:00+05:00", devType) + "," + worklogJSON(worklogA, "2026-12-02T00:00:00", "") +
		`,{"id":"x","timestamp":"2026-12-02T23:00:00.5","length":60,"workItemId":null,"comment":null,"activityType":null}` +
		"," + worklogJSON("next day", "2026-12-03T00:00:00", "")
	logs, note, err := s.Worklogs(context.Background(), from, to)
	if err != nil || note != "" || len(logs) != 3 {
		t.Fatalf("logs = %+v, %q, %v", logs, note, err)
	}
	want := domain.Worklog{ID: worklogB, Start: from.Add(13 * time.Hour), Seconds: 5400, WorkItemID: 42, TypeID: devType, Type: "Development", Comment: "Status"}
	if logs[0].ID != worklogA || logs[0].Type != "" || logs[1] != want || logs[2].WorkItemID != 0 {
		t.Errorf("logs = %+v", logs)
	}
	q, _ := url.ParseQuery((*reqs)[0].Query)
	if (*reqs)[0].Path != "/api/Col/rest/workLogs" || q.Get("FromTimestamp") != "2026-12-01T23:59:59" || q.Get("ToTimestamp") != "2026-12-03T00:00:00" || q.Get("api-version") != "3.0" {
		t.Errorf("request = %+v", (*reqs)[0])
	}

	reply = worklogJSON(worklogA, "2026-11-20T09:00:00", "")
	if _, _, err := s.Worklogs(context.Background(), from, to); err == nil || !strings.Contains(err.Error(), "ignored the dates") {
		t.Errorf("ignored filter: %v", err)
	}
	reply = strings.TrimSuffix(strings.Repeat(worklogJSON(worklogA, "2026-12-02T09:00:00", "")+",", maxWorklogs), ",")
	if logs, note, err := s.Worklogs(context.Background(), from, to); err != nil || len(logs) != maxWorklogs || !strings.Contains(note, "some of 2026-12-02 may be missing") {
		t.Errorf("full reply: %d logs, note %q, %v", len(logs), note, err)
	}
	reply = ""
	if logs, _, err := s.Worklogs(context.Background(), from, to); err != nil || logs == nil || len(logs) != 0 {
		t.Errorf("an empty day should be an empty list: %#v, %v", logs, err)
	}
}

// 7pace returns the first 500 of the worklogs asked for, so a year is read in parts.
func TestWorklogsOfALongTime(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	to := from.AddDate(1, 0, 0)
	var starts []string
	for day := from; day.Before(to); day = day.AddDate(0, 0, 1) {
		for _, clock := range []string{"T00:00:00", "T09:30:00", "T13:00:00", "T23:59:59"} {
			starts = append(starts, day.Format(time.DateOnly)+clock)
		}
	}
	s, reqs := openServer(t, func(r *http.Request, _ string) (int, string) {
		q := r.URL.Query()
		var logs []string
		for _, start := range starts {
			if start > q.Get("FromTimestamp") && start <= q.Get("ToTimestamp") && len(logs) < maxWorklogs {
				logs = append(logs, worklogJSON(start, start, ""))
			}
		}
		return 200, `{"data":[` + strings.Join(logs, ",") + `]}`
	})
	logs, note, err := s.Worklogs(context.Background(), from, to)
	if err != nil || note != "" || len(*reqs) > 7 {
		t.Errorf("note %q, %v after %d requests", note, err, len(*reqs))
	}
	got := make([]string, len(logs))
	for i, l := range logs {
		got[i] = l.ID
	}
	if !slices.Equal(got, starts) {
		t.Errorf("%d worklogs, want %d, each once and in order", len(got), len(starts))
	}
}

func TestUpdateWorklog(t *testing.T) {
	const testType = "7fa85f64-5717-4562-b3fc-2c963f66afa6"
	before := domain.Worklog{ID: worklogA, Start: time.Date(2026, 12, 2, 9, 30, 0, 0, time.Local), Seconds: 5400, WorkItemID: 42, TypeID: devType, Type: "Development", Comment: "Status"}
	change := func(f func(w *domain.Worklog)) domain.Worklog { w := before; f(&w); return w }
	for _, tc := range []struct {
		name   string
		after  domain.Worklog
		body   string // "" when nothing is sent
		saved  string // the worklog read back; "" for one with the change
		status int
		want   string // in the error
		maybe  bool
	}{
		{name: "nothing", after: change(func(w *domain.Worklog) { w.TypeID = strings.ToUpper(devType) })},
		{name: "length", after: change(func(w *domain.Worklog) { w.Seconds = 60 }), body: `{"comment":"Status","length":60}`, status: 200},
		{name: "cleared comment", after: change(func(w *domain.Worklog) { w.Comment = "" }), body: `{"comment":"","length":5400}`, status: 200},
		{name: "type", after: change(func(w *domain.Worklog) { w.TypeID = testType }), body: `{"activityTypeId":"` + testType + `","comment":"Status","length":5400}`, status: 200},
		{name: "ignored length", after: change(func(w *domain.Worklog) { w.Seconds = 60 }), saved: worklogJSON(worklogA, "2026-12-02T09:30:00", devType),
			body: `{"comment":"Status","length":60}`, status: 200, want: "saved the length as 1:30", maybe: true},
		{name: "ignored type", after: change(func(w *domain.Worklog) { w.TypeID = testType }), saved: worklogJSON(worklogA, "2026-12-02T09:30:00", devType),
			body: `{"activityTypeId":"` + testType + `","comment":"Status","length":5400}`, status: 200, want: `saved the type as "Development"`, maybe: true},
		{name: "ignored comment", after: change(func(w *domain.Worklog) { w.Comment = "x" }), saved: worklogJSON(worklogA, "2026-12-02T09:30:00", devType),
			body: `{"comment":"x","length":5400}`, status: 200, want: "did not save the description", maybe: true},
		{name: "deleted meanwhile", after: change(func(w *domain.Worklog) { w.Seconds = 60 }), saved: "null",
			body: `{"comment":"Status","length":60}`, status: 200, want: "has no such worklog", maybe: true},
		{name: "refused", after: change(func(w *domain.Worklog) { w.Seconds = 60 }), body: `{"comment":"Status","length":60}`, status: 400, want: "locked"},
		{name: "server error", after: change(func(w *domain.Worklog) { w.Seconds = 60 }), body: `{"comment":"Status","length":60}`, status: 502, want: "may have been saved", maybe: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, reqs := openServer(t, func(r *http.Request, _ string) (int, string) {
				if r.Method == http.MethodPatch {
					return tc.status, `{"message":"locked"}`
				}
				if tc.saved != "" {
					return 200, `{"data":` + tc.saved + `}`
				}
				return 200, fmt.Sprintf(`{"data":{"id":%q,"timestamp":"2026-12-02T09:30:00","length":%d,"workItemId":42,"comment":%q,"activityType":{"id":%q,"name":"T"}}}`,
					worklogA, tc.after.Seconds, tc.after.Comment, tc.after.TypeID)
			})
			got, err := s.UpdateWorklog(context.Background(), before, tc.after)
			if tc.want == "" && (err != nil || got.Seconds != tc.after.Seconds || got.Comment != tc.after.Comment || !strings.EqualFold(got.TypeID, tc.after.TypeID)) {
				t.Errorf("got %+v, %v", got, err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
			if _, maybe := errors.AsType[*MaybeSavedError](err); maybe != tc.maybe {
				t.Errorf("maybe saved = %v for %v", maybe, err)
			}
			if tc.body == "" {
				if len(*reqs) != 0 {
					t.Errorf("sent %+v", *reqs)
				}
				return
			}
			if r := (*reqs)[0]; r.Method != "PATCH" || r.Path != "/api/Col/rest/workLogs/"+worklogA || strings.TrimSpace(r.Body) != tc.body || r.ContentType != "application/json" {
				t.Errorf("sent %+v, want %s", r, tc.body)
			}
			if n := len(*reqs); n > 2 {
				t.Errorf("%d requests", n)
			}
		})
	}
}

// 7pace answers with status 200 and no data for a worklog it does not have.
func TestNoWorklog(t *testing.T) {
	for status, reply := range map[int]string{200: `{"data":null}`, 404: `{"message":"no"}`} {
		s, _ := openServer(t, func(*http.Request, string) (int, string) { return status, reply })
		if _, err := s.Worklog(context.Background(), worklogA); !errors.Is(err, ErrNoWorklog) {
			t.Errorf("status %d: %v", status, err)
		}
	}
	s, _ := openServer(t, func(*http.Request, string) (int, string) { return 500, "" })
	if _, err := s.Worklog(context.Background(), worklogA); err == nil || errors.Is(err, ErrNoWorklog) {
		t.Errorf("server error: %v", err)
	}
}

func TestCreateWorklog(t *testing.T) {
	entry := domain.Worklog{Start: time.Date(2026, 12, 2, 9, 31, 0, 0, time.FixedZone("X", 9*3600)), Seconds: 5400, WorkItemID: 42, TypeID: devType, Comment: `a <b> "c"`}
	for _, tc := range []struct {
		name       string
		status     int
		reply      string
		savedType  string
		readStatus int
		want       string // in the error; "" when it works
		notWant    string
		requests   int
	}{
		{name: "saved", status: 200, reply: `{"data":{"id":"` + worklogA + `"}}`, savedType: strings.ToUpper(devType), readStatus: 200, requests: 2},
		{name: "type lost", status: 200, reply: `{"data":{"id":"` + worklogA + `"}}`, readStatus: 200, want: "tfs worklog delete " + worklogA, requests: 2},
		{name: "not read back", status: 200, reply: `{"data":{"id":"` + worklogA + `"}}`, readStatus: 500, want: "was logged as " + worklogA, requests: 2},
		{name: "no id", status: 200, reply: `{"data":{}}`, want: "may have been logged", requests: 1},
		{name: "server error", status: 502, want: "may have been logged", requests: 1},
		{name: "refused by a rule", status: 400, reply: `{"message":"Selected date is locked"}`, want: "Selected date is locked", notWant: "may have been logged", requests: 1},
		{name: "no permission", status: 403, reply: `{"message":"no"}`, want: "you may lack permission", notWant: "token", requests: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, reqs := openServer(t, func(r *http.Request, _ string) (int, string) {
				if r.Method == http.MethodPost {
					return tc.status, tc.reply
				}
				return tc.readStatus, `{"data":` + worklogJSON(worklogA, "2026-12-02T09:31:00", tc.savedType) + `}`
			})
			saved, err := s.CreateWorklog(context.Background(), entry)
			if tc.want == "" && (err != nil || saved.ID != worklogA || saved.Type != "Development") {
				t.Errorf("saved = %+v, %v", saved, err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || (tc.notWant != "" && strings.Contains(err.Error(), tc.notWant))) {
				t.Errorf("err = %v, want %q and not %q", err, tc.want, tc.notWant)
			}
			if len(*reqs) != tc.requests {
				t.Errorf("%d requests, want %d", len(*reqs), tc.requests)
			}
			// Only a clear refusal may be tried again.
			if _, maybe := errors.AsType[*MaybeSavedError](err); maybe != (err != nil && tc.status != 400 && tc.status != 403) {
				t.Errorf("maybe saved = %v for %v", maybe, err)
			}
			var body map[string]any
			post := (*reqs)[0]
			if err := json.Unmarshal([]byte(post.Body), &body); err != nil || post.Path != "/api/Col/rest/workLogs" {
				t.Fatalf("post = %+v, %v", post, err)
			}
			// The clock time without an offset, which 7pace would shift.
			if body["timeStamp"] != "2026-12-02T09:31:00" || body["length"] != 5400.0 || body["workItemId"] != 42.0 ||
				body["activityTypeId"] != devType || body["comment"] != `a <b> "c"` {
				t.Errorf("body = %v", body)
			}
		})
	}

	// Nothing listens there, so nothing can have been logged.
	s := NewSevenPace("http://127.0.0.1:1/api/Col/rest", "me", "p")
	if _, err := s.CreateWorklog(context.Background(), entry); err == nil || strings.Contains(err.Error(), "may have been logged") {
		t.Errorf("unreachable: %v", err)
	}
}

func TestDeleteWorklog(t *testing.T) {
	s, reqs := openServer(t, func(*http.Request, string) (int, string) { return 204, "" })
	if err := s.DeleteWorklog(context.Background(), worklogA); err != nil {
		t.Error(err)
	}
	if r := (*reqs)[0]; r.Method != "DELETE" || r.Path != "/api/Col/rest/workLogs/"+worklogA {
		t.Errorf("request = %+v", r)
	}
	for _, id := range []string{"", "1234", "../users", worklogA + "/x"} {
		_, err := s.Worklog(context.Background(), id)
		if derr := s.DeleteWorklog(context.Background(), id); derr == nil || err == nil {
			t.Errorf("id %q: %v, %v", id, derr, err)
		}
	}
	if len(*reqs) != 1 {
		t.Errorf("a bad id reached the server: %+v", *reqs)
	}
}

func TestFindSevenPace(t *testing.T) {
	for _, tc := range []struct {
		name       string
		listStatus int
		extensions func(base string) []map[string]string
		answer     func(w http.ResponseWriter) // what the 7pace address answers
		found      bool
		err        string
	}{
		{name: "found", listStatus: 200, found: true,
			extensions: func(base string) []map[string]string {
				return []map[string]string{{"extensionId": "boards"}, {"extensionId": "TimetrackerOnPremises", "baseUri": base + "/"}}
			},
			answer: func(w http.ResponseWriter) {
				w.Header().Add("WWW-Authenticate", "Negotiate")
				w.Header().Add("WWW-Authenticate", "NTLM")
				w.WriteHeader(401)
			}},
		{name: "not installed", listStatus: 200,
			extensions: func(string) []map[string]string { return []map[string]string{{"extensionId": "boards"}} }},
		{name: "nothing listed", listStatus: 200, err: "listed no extensions",
			extensions: func(string) []map[string]string { return nil }},
		{name: "list refused", listStatus: 403, err: "403",
			extensions: func(string) []map[string]string { return nil }},
		{name: "no address", listStatus: 200, err: "does not say at which address",
			extensions: func(string) []map[string]string {
				return []map[string]string{{"extensionId": "TimetrackerOnPremises"}}
			}},
		{name: "relative address", listStatus: 200, err: "does not say at which address",
			extensions: func(string) []map[string]string {
				return []map[string]string{{"extensionId": "TimetrackerOnPremises", "baseUri": "/timetracker"}}
			}},
		{name: "nothing at the address", listStatus: 200, err: "status 404",
			extensions: func(base string) []map[string]string {
				return []map[string]string{{"extensionId": "TimetrackerOnPremises", "baseUri": base}}
			},
			answer: func(w http.ResponseWriter) { w.WriteHeader(404) }},
		{name: "a sign-in that is not Windows", listStatus: 200, err: "status 401",
			extensions: func(base string) []map[string]string {
				return []map[string]string{{"extensionId": "TimetrackerOnPremises", "baseUri": base}}
			},
			answer: func(w http.ResponseWriter) { w.Header().Set("WWW-Authenticate", "Basic"); w.WriteHeader(401) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sevenPace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if auth := r.Header.Get("Authorization"); auth != "" {
					t.Errorf("the check sent credentials: %q", auth)
				}
				if r.URL.Path != "/api/Col/rest/activityTypes" || r.URL.RawQuery != "api-version=3.0" {
					t.Errorf("checked %s", r.URL)
				}
				tc.answer(w)
			}))
			t.Cleanup(sevenPace.Close)
			c, reqs := server(t, func(*http.Request, string) (int, any) {
				return tc.listStatus, map[string]any{"value": tc.extensions(sevenPace.URL)}
			})
			got, err := c.FindSevenPace(context.Background())
			want := ""
			if tc.found {
				want = sevenPace.URL + "/api/Col/rest"
			}
			if got != want {
				t.Errorf("address = %q, want %q", got, want)
			}
			if (err == nil) != (tc.err == "") || (err != nil && !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("err = %v, want %q", err, tc.err)
			}
			if r := (*reqs)[0]; r.Path != "/Col/_apis/Contribution/InstalledApps" || r.Query != "api-version=6.0-preview.1" {
				t.Errorf("listed with %+v", r)
			}
		})
	}
}
