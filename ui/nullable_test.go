package ui

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	sqladapter "github.com/preslavrachev/backoffice/adapters/sql"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
)

type Member struct {
	ID       int            `db:"id"`
	Name     string         `db:"name"`
	Nickname sql.NullString `db:"nickname"`
	Visits   sql.NullInt64  `db:"visits"`
	SeenAt   sql.NullTime   `db:"seen_at"`
	Joined   time.Time      `db:"joined"`
}

// Blank is a wrapper with nothing in it, which reads and writes NULL.
type Blank struct{}

func (Blank) Value() (driver.Value, error) { return nil, nil }
func (*Blank) Scan(any) error              { return nil }

// Stamp is a wrapper that builds on sql.NullTime.
type Stamp struct{ sql.NullTime }

type Visit struct {
	ID    int   `db:"id"`
	Blank Blank `db:"blank"`
	Stamp Stamp `db:"stamp"`
}

var wrapperText = regexp.MustCompile(`\{(\S* )?(\S+ \S+ \S+ \S+ )?(true|false)\}`)

var hiddenInput = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`)

// TestEditPageSavesWhatTheFormShows checks that the full-page edit form, as
// the browser receives it, stores the changes made to it, optional fields
// included.
func TestEditPageSavesWhatTheFormShows(t *testing.T) {
	//GIVEN: a member whose optional fields are all empty.
	members := newMembers(t)
	members.exec(t, `INSERT INTO members VALUES (1, 'Ann', NULL, NULL, NULL, '2024-05-01 10:00:00')`)

	//WHEN: the edit page is opened and saved with the optional fields filled in.
	form := members.get(t, "/admin/Member/1/edit")
	fields := url.Values{}
	for _, match := range hiddenInput.FindAllStringSubmatch(form.body, -1) {
		fields.Set(match[1], match[2])
	}
	fields.Set("Nickname", "Annie")
	fields.Set("Visits", "3")
	fields.Set("SeenAt", "2024-06-01T09:30")
	fields.Set("Joined", "2024-05-02T08:00:00")
	saved := members.submit(t, "/admin/Member/1/edit", fields)

	//THEN: everything is stored and the page goes back to the member.
	if saved.status != http.StatusSeeOther || saved.location != "/admin/Member/1" {
		t.Fatalf("got status %d and redirect %q", saved.status, saved.location)
	}
	got := members.value(t, `SELECT nickname || '|' || visits || '|' || strftime('%Y-%m-%dT%H:%M', seen_at) || '|' ||
		strftime('%Y-%m-%dT%H:%M', joined) FROM members`)
	if want := "Annie|3|2024-06-01T09:30|2024-05-02T08:00"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	//THEN: the pages show the values themselves rather than the wrappers.
	for _, path := range []string{"/admin/Member/1", "/admin/Member", "/admin/Member/1/edit", "/admin/api/Member/1/edit"} {
		body := members.get(t, path).body
		if !strings.Contains(body, "Annie") || wrapperText.MatchString(body) {
			t.Fatalf("%s does not show the values plainly", path)
		}
	}
	if edit := members.get(t, "/admin/Member/1/edit").body; !strings.Contains(edit, `value="2024-06-01T09:30:00"`) {
		t.Fatal("the edit form does not show the time in the form an input takes")
	}
}

// TestEmptyOptionalFieldsAreStoredAsNull checks that clearing an optional
// field stores NULL, and that a missing value is shown as nothing.
func TestEmptyOptionalFieldsAreStoredAsNull(t *testing.T) {
	//GIVEN: a member whose optional fields are filled in.
	members := newMembers(t)
	members.exec(t, `INSERT INTO members VALUES (1, 'Ann', 'Annie', 3, '2024-06-01 09:30:00', '2024-05-01 10:00:00')`)

	//WHEN: the optional fields are emptied and saved.
	saved := members.submit(t, "/admin/Member/1/edit",
		url.Values{"_method": {"PUT"}, "Nickname": {""}, "Visits": {""}, "SeenAt": {""}})

	//THEN: they are NULL and the rest is unchanged.
	if saved.status != http.StatusSeeOther {
		t.Fatalf("got status %d: %s", saved.status, saved.body)
	}
	got := members.value(t, `SELECT name || '|' || (nickname IS NULL) || (visits IS NULL) || (seen_at IS NULL) FROM members`)
	if want := "Ann|111"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	//THEN: the list shows no sign of the empty wrappers.
	if body := members.get(t, "/admin/Member").body; wrapperText.MatchString(body) {
		t.Fatal("the list shows an empty field as a wrapper")
	}
}

// TestUnreadableTimeIsRefused checks that a time the form cannot read is
// reported on the form and nothing is stored.
func TestUnreadableTimeIsRefused(t *testing.T) {
	//GIVEN: a member with a time of last visit.
	members := newMembers(t)
	members.exec(t, `INSERT INTO members VALUES (1, 'Ann', 'Annie', 3, '2024-06-01 09:30:00', '2024-05-01 10:00:00')`)

	//WHEN: the time is replaced with words.
	saved := members.submit(t, "/admin/Member/1/edit",
		url.Values{"_method": {"PUT"}, "Nickname": {"Changed"}, "SeenAt": {"yesterday"}})

	//THEN: the form complains and keeps the stored values.
	if saved.status != http.StatusUnprocessableEntity || !strings.Contains(saved.body, "Enter a date and time") {
		t.Fatalf("got status %d without the message", saved.status)
	}
	if got := members.value(t, `SELECT nickname FROM members`); got != "Annie" {
		t.Fatalf("got nickname %q, want Annie", got)
	}
}

// TestUnusualWrappersAreSaved checks that wrappers other than the ones in
// database/sql work: one holding nothing, and one built on sql.NullTime.
func TestUnusualWrappersAreSaved(t *testing.T) {
	//GIVEN: a visit with an empty wrapper and a stamp built on sql.NullTime.
	members := newMembers(t)
	members.exec(t, `INSERT INTO visits VALUES (1, NULL, NULL)`)

	//WHEN: both are filled in and saved.
	saved := members.submit(t, "/admin/Visit/1/edit",
		url.Values{"_method": {"PUT"}, "Blank": {"anything"}, "Stamp": {"2024-06-01T09:30"}})

	//THEN: the page answers and the stamp is stored.
	if saved.status != http.StatusSeeOther {
		t.Fatalf("got status %d: %s", saved.status, saved.body)
	}
	if got := members.value(t, `SELECT strftime('%Y-%m-%dT%H:%M', stamp) FROM visits`); got != "2024-06-01T09:30" {
		t.Fatalf("got stamp %q", got)
	}

	//WHEN: the stamp is emptied.
	members.submit(t, "/admin/Visit/1/edit", url.Values{"_method": {"PUT"}, "Stamp": {""}})

	//THEN: it is NULL.
	if got := members.value(t, `SELECT stamp IS NULL FROM visits`); got != "1" {
		t.Fatalf("got %q, want NULL", got)
	}
}

// TestSavingAFormKeepsTimesFinerThanItShows checks that a time shown to the
// millisecond is not cut short when the form is saved without changing it.
func TestSavingAFormKeepsTimesFinerThanItShows(t *testing.T) {
	//GIVEN: a member seen at a time with microseconds.
	members := newMembers(t)
	members.exec(t, `INSERT INTO members VALUES (1, 'Ann', NULL, NULL, '2024-06-01 09:30:00.123456', '2024-05-01 10:00:00.654321')`)

	//WHEN: the edit form is opened and saved as it came.
	edit := members.get(t, "/admin/Member/1/edit")
	saved := members.submit(t, "/admin/Member/1/edit", url.Values{"_method": {"PUT"},
		"Name": {"Ann"}, "SeenAt": {"2024-06-01T09:30:00.123"}, "Joined": {"2024-05-01T10:00:00.654"}})

	//THEN: the form shows milliseconds and the stored times are unchanged.
	if !strings.Contains(edit.body, `value="2024-06-01T09:30:00.123"`) {
		t.Fatal("the edit form does not show the time to the millisecond")
	}
	if saved.status != http.StatusSeeOther {
		t.Fatalf("got status %d", saved.status)
	}
	got := members.value(t, `SELECT seen_at || '|' || joined FROM members`)
	if !strings.Contains(got, "09:30:00.123456") || !strings.Contains(got, "10:00:00.654321") {
		t.Fatalf("got %q", got)
	}

	//WHEN: the time is changed.
	members.submit(t, "/admin/Member/1/edit", url.Values{"_method": {"PUT"}, "SeenAt": {"2024-06-01T09:31:00.5"}})

	//THEN: the new time is stored.
	if got := members.value(t, `SELECT seen_at FROM members`); !strings.Contains(got, "09:31:00.5") {
		t.Fatalf("got %q", got)
	}
}

func newMembers(t *testing.T) *records {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("opening database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })

	result := &records{db: db}
	result.exec(t, `CREATE TABLE members (id INTEGER PRIMARY KEY, name TEXT NOT NULL, nickname TEXT, visits INTEGER,
		seen_at DATETIME, joined DATETIME NOT NULL)`)

	result.exec(t, `CREATE TABLE visits (id INTEGER PRIMARY KEY, blank TEXT, stamp DATETIME)`)

	admin := core.New(sqladapter.New(db), auth.WithNoAuth())
	plain := func(*core.FieldBuilder) {}
	admin.RegisterResource(&Member{}).WithField("Name", plain).WithField("Nickname", plain).
		WithField("Visits", plain).WithField("SeenAt", plain).WithField("Joined", plain)
	admin.RegisterResource(&Visit{}).WithField("Blank", plain).WithField("Stamp", plain)

	mux := http.NewServeMux()
	mux.Handle("/admin/", Handler(admin, "/admin"))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	result.browser = newBrowser(t, server.URL)
	result.token = headerToken(t, result.get(t, "/admin/Member").body)
	return result
}

// TestEditWithoutAReadableRecordWritesNothing checks that an edit is refused
// with "not found" when the record cannot be read, for the page and the pane
// alike, and that nothing is written.
func TestEditWithoutAReadableRecordWritesNothing(t *testing.T) {
	//GIVEN: a panel whose adapter cannot read records, and a ticket.
	var adapter *unreadableAdapter
	records := newRecords(t, func(real *sqladapter.Adapter) core.Adapter {
		adapter = &unreadableAdapter{Adapter: real}
		return adapter
	})
	records.exec(t, `INSERT INTO tickets VALUES (1, 'Broken lamp')`)

	for _, path := range []string{"/admin/Ticket/1/edit", "/admin/api/Ticket/1"} {
		//WHEN: the ticket is edited.
		body := url.Values{"_method": {"PUT"}, "Title": {"Fixed"}}
		response := records.submit(t, path, body)

		//THEN: the edit is refused.
		if response.status != http.StatusNotFound {
			t.Fatalf("%s: got status %d, want 404", path, response.status)
		}
	}

	//THEN: nothing was written.
	if adapter.writes != 0 {
		t.Fatalf("got %d writes", adapter.writes)
	}
	if got := records.value(t, `SELECT title FROM tickets`); got != "Broken lamp" {
		t.Fatalf("got title %q", got)
	}
}

type unreadableAdapter struct {
	*sqladapter.Adapter
	writes int
}

func (a *unreadableAdapter) GetByID(context.Context, *core.Resource, any) (any, error) {
	return nil, errors.New("database is away")
}

func (a *unreadableAdapter) Update(ctx context.Context, resource *core.Resource, id, item any) error {
	a.writes++
	return a.Adapter.Update(ctx, resource, id, item)
}

func (a *unreadableAdapter) UpdateFields(ctx context.Context, resource *core.Resource, id, item any, fields []string) error {
	a.writes++
	return a.Adapter.UpdateFields(ctx, resource, id, item, fields)
}
