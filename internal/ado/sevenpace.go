package ado

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Azure/go-ntlmssp"

	"github.com/ville6000/tfs/internal/domain"
)

// sevenPaceAPIVersion is the version of 7pace Timetracker's REST API that is used.
const sevenPaceAPIVersion = "3.0"

// sevenPaceTransport is a transport without HTTP/2, which IIS does not support for Windows
// sign-in. It is not a clone of the default transport: a clone's TLS config still offers HTTP/2,
// whatever its Protocols say.
func sevenPaceTransport() *http.Transport {
	t := &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 10 * time.Second, Protocols: new(http.Protocols)}
	t.Protocols.SetHTTP1(true)
	return t
}

// FindSevenPace returns the address of the REST API of 7pace Timetracker for the collection, or
// "" when the server does not have 7pace. An error means that could not be told.
func (c *Client) FindSevenPace(ctx context.Context) (string, error) {
	var payload struct {
		Value []struct {
			ExtensionID string `json:"extensionId"`
			BaseURI     string `json:"baseUri"`
		} `json:"value"`
	}
	u := c.url("/_apis/Contribution/InstalledApps", url.Values{"api-version": {previewVersion(c.apiVersion)}})
	if err := c.get(ctx, u, &payload); err != nil {
		return "", err
	}
	if len(payload.Value) == 0 {
		// Every server has built-in extensions, so an empty list says nothing about 7pace.
		return "", errors.New("the server listed no extensions")
	}
	for _, e := range payload.Value {
		if !strings.EqualFold(e.ExtensionID, "TimetrackerOnPremises") {
			continue
		}
		if base, err := url.Parse(e.BaseURI); err != nil || base.Host == "" {
			return "", errors.New("7pace is installed, but the server does not say at which address")
		}
		address := strings.TrimRight(e.BaseURI, "/") + "/api/" + c.collection[strings.LastIndex(c.collection, "/")+1:] + "/rest"
		if err := probeSevenPace(ctx, address); err != nil {
			return "", err
		}
		return address, nil
	}
	return "", nil
}

// probeSevenPace checks that a 7pace API answers at the address. It sends no credentials, so a
// request for Windows sign-in is the expected answer.
func probeSevenPace(ctx context.Context, address string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/activityTypes?api-version="+sevenPaceAPIVersion, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 30 * time.Second, Transport: sevenPaceTransport(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("7pace is installed, but does not answer: %w", err)
	}
	_ = resp.Body.Close()
	windows := slices.ContainsFunc(resp.Header.Values("Www-Authenticate"), func(h string) bool {
		scheme, _, _ := strings.Cut(h, " ")
		return strings.EqualFold(scheme, "NTLM") || strings.EqualFold(scheme, "Negotiate")
	})
	if resp.StatusCode == http.StatusOK || (resp.StatusCode == http.StatusUnauthorized && windows) {
		return nil
	}
	return fmt.Errorf("7pace is installed, but %s answered with status %d", address, resp.StatusCode)
}

// SevenPace reads and writes the user's worklogs in 7pace Timetracker.
type SevenPace struct {
	c *Client
	// mu lets out one request at a time, and rejected answers all requests once the login was
	// refused. So a wrong password is tried once, however much is asked for: every try counts
	// towards locking the Windows account.
	mu       sync.Mutex
	rejected error
}

// ErrNoWorklog is returned for a worklog that does not exist, or no longer.
var ErrNoWorklog = errors.New("7pace has no such worklog; it may have been deleted")

// MaybeSavedError is a failed change that 7pace saved, or may have saved. It must not simply be
// tried again.
type MaybeSavedError struct{ Err error }

func (e *MaybeSavedError) Error() string { return e.Err.Error() }
func (e *MaybeSavedError) Unwrap() error { return e.Err }

func maybeSaved(format string, args ...any) error {
	return &MaybeSavedError{fmt.Errorf(format, args...)}
}

// NewSevenPace creates a client for the 7pace REST API at address, which ends in /rest. user is
// DOMAIN\name or name@domain: 7pace signs in Windows accounts, not personal access tokens.
func NewSevenPace(address, user, password string) *SevenPace {
	address = strings.TrimRight(address, "/")
	return &SevenPace{c: &Client{
		collection: address,
		apiVersion: sevenPaceAPIVersion,
		auth:       "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password)),
		http: &http.Client{Timeout: 60 * time.Second, CheckRedirect: sameOrigin(address),
			Transport: ntlmTransport{next: sevenPaceTransport()}},
	}}
}

// ntlmTransport signs in to Windows servers with the user and password of a request's Basic
// header. The header itself is never sent.
type ntlmTransport struct {
	next http.RoundTripper
}

func (t ntlmTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	last := &errorKeeper{next: t.next}
	resp, err := ntlmssp.Negotiator{RoundTripper: last}.RoundTrip(req)
	if err == nil && last.err != nil {
		// The Negotiator hides a connection lost during sign-in and returns the server's earlier
		// 401. The request may have been carried out, so that must not look like a refused login.
		_ = resp.Body.Close()
		return nil, last.err
	}
	return resp, err
}

// errorKeeper remembers the error of the last request it passed on.
type errorKeeper struct {
	next http.RoundTripper
	err  error
}

func (k *errorKeeper) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := k.next.RoundTrip(req)
	k.err = err
	return resp, err
}

// do sends a request and decodes the data of the reply into out, unless that is nil.
func (s *SevenPace) do(ctx context.Context, method, path string, q url.Values, body, out any) error {
	var reply any
	if out != nil {
		reply = &struct {
			Data any `json:"data"`
		}{out}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rejected != nil {
		return s.rejected
	}
	err := s.c.do(ctx, method, s.c.url(path, q), "application/json", body, reply)
	if e, ok := errors.AsType[*APIError](err); ok {
		// APIError's own hints for these two are about the personal access token.
		switch e.Kind {
		case ErrUnauthorized:
			e.Kind, e.Message = ErrOther, "the Windows user or password was not accepted; store them again with `tfs auth login --7pace`"
			s.rejected = fmt.Errorf("7pace: %w", err)
			return s.rejected
		case ErrForbidden:
			e.Kind, e.Message = ErrOther, e.Message+" (you may lack permission)"
		}
		return fmt.Errorf("7pace: %w", err)
	}
	return err
}

// WorklogTypes returns the types time can be logged as, or none when 7pace has them turned off.
func (s *SevenPace) WorklogTypes(ctx context.Context) ([]domain.WorklogType, error) {
	var data struct {
		Enabled *bool                `json:"enabled"`
		Types   []domain.WorklogType `json:"activityTypes"`
	}
	if err := s.do(ctx, http.MethodGet, "/activityTypes", nil, nil, &data); err != nil {
		return nil, err
	}
	if data.Types == nil || (data.Enabled != nil && !*data.Enabled) {
		return []domain.WorklogType{}, nil
	}
	return data.Types, nil
}

// sevenPaceTime is how 7pace writes a time: a plain clock time. It moves a time sent with an
// offset to the server's own zone.
const sevenPaceTime = "2006-01-02T15:04:05"

type sevenPaceWorklog struct {
	ID           string `json:"id"`
	Timestamp    string `json:"timestamp"`
	Length       int    `json:"length"` // seconds
	WorkItemID   int    `json:"workItemId"`
	Comment      string `json:"comment"`
	ActivityType struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"activityType"`
}

func (w sevenPaceWorklog) toDomain() (domain.Worklog, error) {
	start, err := time.Parse(sevenPaceTime, w.Timestamp)
	if err != nil {
		if start, err = time.Parse(time.RFC3339, w.Timestamp); err != nil {
			return domain.Worklog{}, fmt.Errorf("7pace returned an unexpected time %q", w.Timestamp)
		}
	}
	// Whatever offset it has, the clock time is what was logged.
	start = time.Date(start.Year(), start.Month(), start.Day(), start.Hour(), start.Minute(), start.Second(), 0, time.Local)
	return domain.Worklog{ID: w.ID, Start: start, Seconds: w.Length, WorkItemID: w.WorkItemID,
		TypeID: w.ActivityType.ID, Type: w.ActivityType.Name, Comment: w.Comment}, nil
}

// maxWorklogs is the most worklogs 7pace returns at once.
const maxWorklogs = 500

// Worklogs returns the user's worklogs that start from from up to, not including, to, oldest
// first. note says when some may be missing.
func (s *SevenPace) Worklogs(ctx context.Context, from, to time.Time) (logs []domain.Worklog, note string, err error) {
	logs, full, err := s.worklogs(ctx, from, to)
	if err != nil || !full {
		return logs, "", err
	}
	days := int(math.Round(to.Sub(from).Hours() / 24)) // a day can have 23 or 25 hours
	if days < 2 {
		return logs, fmt.Sprintf("7pace returns at most %d worklogs of a day, so some of %s may be missing", maxWorklogs, from.Format(time.DateOnly)), nil
	}
	// Ask for each half of the days instead.
	middle := from.AddDate(0, 0, days/2)
	first, note, err := s.Worklogs(ctx, from, middle)
	if err != nil {
		return nil, "", err
	}
	second, note2, err := s.Worklogs(ctx, middle, to)
	if err != nil {
		return nil, "", err
	}
	return append(first, second...), cmp.Or(note, note2), nil
}

// worklogs is Worklogs in one request. full reports that 7pace returned as many as it can.
func (s *SevenPace) worklogs(ctx context.Context, from, to time.Time) (logs []domain.Worklog, full bool, err error) {
	// The bounds are documented as exclusive, so ask from a second earlier.
	after := from.Add(-time.Second)
	var data []sevenPaceWorklog
	if err := s.do(ctx, http.MethodGet, "/workLogs", url.Values{
		"FromTimestamp": {after.Format(sevenPaceTime)},
		"ToTimestamp":   {to.Format(sevenPaceTime)},
	}, nil, &data); err != nil {
		return nil, false, err
	}
	logs = []domain.Worklog{}
	for _, d := range data {
		w, err := d.toDomain()
		if err != nil {
			return nil, false, err
		}
		if w.Start.Before(after) || w.Start.After(to) {
			return nil, false, errors.New("7pace ignored the dates asked for, so its worklogs cannot be shown reliably")
		}
		if !w.Start.Before(from) && w.Start.Before(to) {
			logs = append(logs, w)
		}
	}
	slices.SortStableFunc(logs, func(a, b domain.Worklog) int { return a.Start.Compare(b.Start) })
	return logs, len(data) >= maxWorklogs, nil
}

// Worklog returns one worklog, or ErrNoWorklog.
func (s *SevenPace) Worklog(ctx context.Context, id string) (domain.Worklog, error) {
	if err := checkWorklogID(id); err != nil {
		return domain.Worklog{}, err
	}
	var data sevenPaceWorklog
	err := s.do(ctx, http.MethodGet, "/workLogs/"+id, nil, nil, &data)
	// 7pace answers with status 200 and no data for a worklog it does not have.
	if IsKind(err, ErrNotFound) || (err == nil && data.ID == "") {
		return domain.Worklog{}, ErrNoWorklog
	}
	if err != nil {
		return domain.Worklog{}, err
	}
	return data.toDomain()
}

// CreateWorklog logs time and returns the worklog as 7pace saved it. The error is a
// MaybeSavedError when the time was, or may have been, logged.
func (s *SevenPace) CreateWorklog(ctx context.Context, w domain.Worklog) (domain.Worklog, error) {
	body := struct {
		TimeStamp      string `json:"timeStamp"`
		Length         int    `json:"length"`
		WorkItemID     int    `json:"workItemId"`
		Comment        string `json:"comment"`
		ActivityTypeID string `json:"activityTypeId,omitempty"`
	}{w.Start.Format(sevenPaceTime), w.Seconds, w.WorkItemID, w.Comment, w.TypeID}
	var created struct {
		ID string `json:"id"`
	}
	err := s.do(ctx, http.MethodPost, "/workLogs", nil, body, &created)
	if err == nil && checkWorklogID(created.ID) != nil {
		err = errors.New("7pace did not return the id of the new worklog")
	}
	if err != nil {
		if maybeDone(err) {
			err = maybeSaved("the time may have been logged, look at `tfs worklog list` before trying again: %w", err)
		}
		return domain.Worklog{}, err
	}
	saved, err := s.Worklog(ctx, created.ID)
	if err != nil {
		return domain.Worklog{}, maybeSaved("the time was logged as %s, but could not be read back: %w", created.ID, err)
	}
	if w.TypeID != "" && !strings.EqualFold(saved.TypeID, w.TypeID) {
		// 7pace can drop the type without an error.
		return saved, maybeSaved("the time was logged as %s, but without its type; remove it with `tfs worklog delete %s`", saved.ID, saved.ID)
	}
	return saved, nil
}

// UpdateWorklog changes the length, type and comment of the worklog before to those of after,
// and returns it as 7pace saved it. Its time and work item stay. The error is a MaybeSavedError
// when the change was, or may have been, saved.
func (s *SevenPace) UpdateWorklog(ctx context.Context, before, after domain.Worklog) (domain.Worklog, error) {
	if err := checkWorklogID(before.ID); err != nil {
		return domain.Worklog{}, err
	}
	body := map[string]any{"length": after.Seconds, "comment": after.Comment}
	if newType := !strings.EqualFold(after.TypeID, before.TypeID); newType {
		// Left out otherwise, which keeps even a type that can no longer be chosen.
		body["activityTypeId"] = after.TypeID
	} else if after.Seconds == before.Seconds && after.Comment == before.Comment {
		return before, nil
	}
	if err := s.do(ctx, http.MethodPatch, "/workLogs/"+before.ID, nil, body, nil); err != nil {
		if maybeDone(err) {
			err = maybeSaved("the change may have been saved: %w", err)
		}
		return domain.Worklog{}, err
	}
	saved, err := s.Worklog(ctx, before.ID)
	if err != nil {
		return domain.Worklog{}, maybeSaved("the worklog was changed, but could not be read back: %w", err)
	}
	switch {
	case saved.Seconds != after.Seconds:
		err = maybeSaved("7pace saved the length as %s", domain.FormatWorklogLength(saved.Seconds))
	case !strings.EqualFold(saved.TypeID, after.TypeID):
		err = maybeSaved("7pace saved the type as %q", saved.Type)
	case strings.TrimSpace(saved.Comment) != strings.TrimSpace(after.Comment):
		err = maybeSaved("7pace did not save the description as it was written")
	}
	return saved, err
}

// maybeDone reports whether a failed request may still have been carried out by the server.
func maybeDone(err error) bool {
	if e, ok := errors.AsType[*net.OpError](err); ok && e.Op == "dial" {
		return false
	}
	e, ok := errors.AsType[*APIError](err)
	return !ok || e.Kind == ErrServer
}

// DeleteWorklog removes a worklog.
func (s *SevenPace) DeleteWorklog(ctx context.Context, id string) error {
	if err := checkWorklogID(id); err != nil {
		return err
	}
	return s.do(ctx, http.MethodDelete, "/workLogs/"+id, nil, nil, nil)
}

func checkWorklogID(id string) error {
	if !guidPattern.MatchString(id) {
		return fmt.Errorf("invalid worklog id %q: use the ID that `tfs worklog list` shows", id)
	}
	return nil
}
