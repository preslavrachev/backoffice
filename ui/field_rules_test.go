package ui

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	sqladapter "github.com/preslavrachev/backoffice/adapters/sql"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
)

type Locked struct {
	ID    int    `db:"id"`
	Title string `db:"title"`
	Code  string `db:"code"`
}

// TestRequiredFieldMissingFromANewRecordIsRefused checks that a new record
// sent without a required field at all is refused and not stored.
func TestRequiredFieldMissingFromANewRecordIsRefused(t *testing.T) {
	forms := map[string]struct {
		path   string
		status int
	}{
		"full page": {"/admin/Locked", http.StatusUnprocessableEntity},
		"side pane": {"/admin/api/Locked", http.StatusOK},
	}

	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			//GIVEN: records whose title is required.
			records := newLockeds(t)

			//WHEN: a record is created without sending a title.
			response := records.submit(t, form.path, url.Values{})

			//THEN: the form says so and nothing is stored.
			if response.status != form.status || !strings.Contains(response.body, "This field is required") {
				t.Fatalf("got status %d without the message", response.status)
			}
			if count := records.value(t, "SELECT COUNT(*) FROM lockeds"); count != "0" {
				t.Fatalf("got %s records, want 0", count)
			}
		})
	}
}

// TestReadOnlyFieldsCannotBeSpoofed checks that a value posted for a
// read-only field is neither stored nor shown back on a form that is refused.
func TestReadOnlyFieldsCannotBeSpoofed(t *testing.T) {
	forms := map[string]struct {
		path   string
		status int
	}{
		"full page": {"/admin/Locked/1/edit", http.StatusUnprocessableEntity},
		"side pane": {"/admin/api/Locked/1", http.StatusOK},
	}

	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a record with a read-only code.
			records := newLockeds(t)
			records.exec(t, `INSERT INTO lockeds VALUES (1, 'Keep', 'S3CR3T')`)

			//WHEN: an edit with an empty title and another code is posted.
			response := records.submit(t, form.path, url.Values{"_method": {"PUT"}, "Title": {""}, "Code": {"HACKED"}})

			//THEN: the form is refused and shows the stored code, not the posted one.
			if response.status != form.status || !strings.Contains(response.body, "This field is required") {
				t.Fatalf("got status %d without the message", response.status)
			}
			if strings.Contains(response.body, "HACKED") || !strings.Contains(response.body, "S3CR3T") {
				t.Fatal("the form does not show the stored code")
			}
			if got := records.value(t, "SELECT code FROM lockeds"); got != "S3CR3T" {
				t.Fatalf("got code %q, want S3CR3T", got)
			}
		})
	}
}

func newLockeds(t *testing.T) *records {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("opening database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })

	result := &records{db: db}
	result.exec(t, `CREATE TABLE lockeds (id INTEGER PRIMARY KEY, title TEXT NOT NULL DEFAULT '', code TEXT NOT NULL DEFAULT '')`)

	admin := core.New(sqladapter.New(db), auth.WithNoAuth())
	admin.RegisterResource(&Locked{}).
		WithField("Title", func(f *core.FieldBuilder) { f.Required(true) }).
		WithField("Code", func(f *core.FieldBuilder) { f.ReadOnly(true) })

	mux := http.NewServeMux()
	mux.Handle("/admin/", Handler(admin, "/admin"))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	result.browser = newBrowser(t, server.URL)
	result.token = headerToken(t, result.get(t, "/admin/Locked").body)
	return result
}
