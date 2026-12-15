package pgtest

import (
	"database/sql"
	"net/http"
	"net/url"
	"testing"

	sqladapter "github.com/preslavrachev/backoffice/adapters/sql"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
	"github.com/preslavrachev/backoffice/ui"
)

type Visitor struct {
	ID     int            `db:"id"`
	Name   string         `db:"name"`
	Note   sql.NullString `db:"note"`
	SeenAt sql.NullTime   `db:"seen_at"`
}

// TestPostgresStoresOptionalFieldsFromForms checks that optional text and
// time fields are stored as values when filled in and as NULL when emptied.
func TestPostgresStoresOptionalFieldsFromForms(t *testing.T) {
	//GIVEN: a table with an optional text and an optional timestamptz column.
	db := openSchema(t)
	if _, err := db.Exec(`CREATE TABLE visitors (id serial PRIMARY KEY, name text NOT NULL, note text, seen_at timestamptz)`); err != nil {
		t.Fatalf("creating table: %v", err)
	}
	admin := core.New(sqladapter.New(db, sqladapter.WithDialect(sqladapter.Postgres)), auth.WithNoAuth())
	plain := func(*core.FieldBuilder) {}
	admin.RegisterResource(&Visitor{}).WithField("Name", plain).WithField("Note", plain).WithField("SeenAt", plain)
	submit := newSubmitter(t, ui.Handler(admin, "/admin"), "/admin/Visitor")

	stored := func() string {
		t.Helper()
		var value string
		query := `SELECT coalesce(note, 'NULL') || '|' || coalesce(to_char(seen_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI'), 'NULL') FROM visitors`
		if err := db.QueryRow(query).Scan(&value); err != nil {
			t.Fatalf("reading: %v", err)
		}
		return value
	}

	//WHEN: a visitor is created with both optional fields filled in.
	created := submit("/admin/Visitor", url.Values{"Name": {"Ann"}, "Note": {"VIP"}, "SeenAt": {"2024-06-01T09:30"}})

	//THEN: both are stored.
	if got := stored(); created != http.StatusSeeOther || got != "VIP|2024-06-01T09:30" {
		t.Fatalf("got status %d and %q", created, got)
	}

	//WHEN: the visitor is edited with both fields emptied.
	edited := submit("/admin/Visitor/1/edit", url.Values{"_method": {"PUT"}, "Note": {""}, "SeenAt": {""}})

	//THEN: both are NULL.
	if got := stored(); edited != http.StatusSeeOther || got != "NULL|NULL" {
		t.Fatalf("got status %d and %q", edited, got)
	}
}

// TestPostgresKeepsTimesFinerThanTheFormShows checks that saving a form with
// the time it showed leaves the stored instant alone, microseconds and offset
// included, and that a changed time is stored.
func TestPostgresKeepsTimesFinerThanTheFormShows(t *testing.T) {
	//GIVEN: a visitor last seen at 11:30 in a +02:00 zone, with microseconds.
	db := openSchema(t)
	if _, err := db.Exec(`CREATE TABLE visitors (id serial PRIMARY KEY, name text NOT NULL, note text, seen_at timestamptz);
		INSERT INTO visitors (name, seen_at) VALUES ('Ann', '2024-06-01 11:30:00.123456+02')`); err != nil {
		t.Fatalf("creating table: %v", err)
	}
	admin := core.New(sqladapter.New(db, sqladapter.WithDialect(sqladapter.Postgres)), auth.WithNoAuth())
	plain := func(*core.FieldBuilder) {}
	admin.RegisterResource(&Visitor{}).WithField("Name", plain).WithField("Note", plain).WithField("SeenAt", plain)
	submit := newSubmitter(t, ui.Handler(admin, "/admin"), "/admin/Visitor")
	unchanged := func() bool {
		t.Helper()
		var same bool
		if err := db.QueryRow(`SELECT seen_at = '2024-06-01 09:30:00.123456+00' FROM visitors`).Scan(&same); err != nil {
			t.Fatalf("reading: %v", err)
		}
		return same
	}

	//WHEN: the form is saved with the time as it shows it, in UTC to the millisecond.
	saved := submit("/admin/Visitor/1/edit", url.Values{"_method": {"PUT"}, "SeenAt": {"2024-06-01T09:30:00.123"}})

	//THEN: the stored instant is unchanged.
	if saved != http.StatusSeeOther || !unchanged() {
		t.Fatalf("got status %d, unchanged %v", saved, unchanged())
	}

	//WHEN: the time is changed.
	submit("/admin/Visitor/1/edit", url.Values{"_method": {"PUT"}, "SeenAt": {"2024-06-01T09:31:00.5"}})

	//THEN: the new instant is stored.
	var got string
	if err := db.QueryRow(`SELECT to_char(seen_at AT TIME ZONE 'UTC', 'HH24:MI:SS.US') FROM visitors`).Scan(&got); err != nil || got != "09:31:00.500000" {
		t.Fatalf("got %q, err %v", got, err)
	}
}
