package pgtest

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	sqladapter "github.com/preslavrachev/backoffice/adapters/sql"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
	"github.com/preslavrachev/backoffice/ui"
)

type Gadget struct {
	ID     uuid.UUID      `db:"id"`
	Name   string         `db:"name"`
	Active bool           `db:"active"`
	Meta   map[string]any `db:"meta"`
}

type CountryCode string

type Country struct {
	Code CountryCode `db:"code,primary"`
	Name string      `db:"name"`
}

// TestPostgresSavesKeysAndJSONFromForms checks that records with a uuid or a
// typed key, and jsonb columns, can be saved from the admin's forms.
func TestPostgresSavesKeysAndJSONFromForms(t *testing.T) {
	//GIVEN: tables whose keys have no default, one with a jsonb column.
	db := openSchema(t)
	if _, err := db.Exec(`
		CREATE TABLE gadgets (id uuid PRIMARY KEY, name text NOT NULL, active boolean NOT NULL, meta jsonb);
		CREATE TABLE countries (code varchar(2) PRIMARY KEY, name text NOT NULL);
	`); err != nil {
		t.Fatalf("creating tables: %v", err)
	}
	admin := core.New(sqladapter.New(db, sqladapter.WithDialect(sqladapter.Postgres)), auth.WithNoAuth())
	plain := func(*core.FieldBuilder) {}
	admin.RegisterResource(&Gadget{}).WithField("Name", plain).WithField("Active", plain).WithField("Meta", plain)
	admin.RegisterResource(&Country{}).WithField("Name", plain)
	submit := newSubmitter(t, ui.Handler(admin, "/admin"), "/admin/Gadget")

	stored := func(query string) string {
		t.Helper()
		var value string
		if err := db.QueryRow(query).Scan(&value); err != nil {
			t.Fatalf("reading: %v", err)
		}
		return value
	}

	//WHEN: a gadget and a country are created.
	gadget := submit("/admin/Gadget", url.Values{"Name": {"Lamp"}, "Active": {"true"}, "Meta": {`{"size": 3}`}})
	country := submit("/admin/Country", url.Values{"Code": {"BG"}, "Name": {"Bulgaria"}})

	//THEN: both are stored.
	if gadget != http.StatusSeeOther || country != http.StatusSeeOther {
		t.Fatalf("got statuses %d and %d", gadget, country)
	}
	if got := stored("SELECT meta->>'size' FROM gadgets"); got != "3" {
		t.Fatalf("got size %q, want 3", got)
	}

	//WHEN: the gadget is switched off and its JSON cleared.
	id := stored("SELECT id FROM gadgets")
	edited := submit("/admin/Gadget/"+id+"/edit", url.Values{"_method": {"PUT"}, "Name": {""}, "Active": {"false"}, "Meta": {""}})

	//THEN: the empty values are stored.
	if edited != http.StatusSeeOther {
		t.Fatalf("got status %d", edited)
	}
	if got := stored("SELECT name || '|' || active || '|' || (meta IS NULL) FROM gadgets"); got != "|false|true" {
		t.Fatalf("got %q", got)
	}

	//WHEN: the country is renamed.
	renamed := submit("/admin/Country/BG/edit", url.Values{"_method": {"PUT"}, "Name": {"Balgariya"}})

	//THEN: the new name is stored.
	if got := stored("SELECT name FROM countries"); renamed != http.StatusSeeOther || got != "Balgariya" {
		t.Fatalf("got status %d and name %q", renamed, got)
	}

	//WHEN: the same country code is used again.
	duplicate := submit("/admin/Country", url.Values{"Code": {"BG"}, "Name": {"Again"}})

	//THEN: the form reports it.
	if duplicate != http.StatusUnprocessableEntity {
		t.Fatalf("got status %d, want 422", duplicate)
	}
}

// TestPostgresReturnsGeneratedKeys checks that the number Postgres gives a new
// record is reported back to the app.
func TestPostgresReturnsGeneratedKeys(t *testing.T) {
	//GIVEN: an accounts table with a serial key.
	adapter, resource := newAccounts(t, Account{Name: "first"})
	account := &Account{Name: "second"}

	//WHEN: an account is created.
	if err := adapter.Create(context.Background(), resource, account); err != nil {
		t.Fatalf("creating: %v", err)
	}

	//THEN: it knows its ID.
	if account.ID != 2 {
		t.Fatalf("got ID %d, want 2", account.ID)
	}
}

type Draft struct {
	ID   uint           `db:"id"`
	Meta map[string]any `db:"meta"`
}

type Token struct {
	ID    uuid.UUID `db:"id"`
	Label string    `db:"label"`
}

// TestPostgresReturnsKeysFromColumnDefaults checks that records learn their ID
// when the database makes it up, even with no other value to store.
func TestPostgresReturnsKeysFromColumnDefaults(t *testing.T) {
	//GIVEN: tables where every column of a draft, and a token's uuid, have defaults.
	db := openSchema(t)
	if _, err := db.Exec(`
		CREATE TABLE drafts (id serial PRIMARY KEY, meta jsonb DEFAULT '{}');
		CREATE TABLE tokens (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), label text NOT NULL);
	`); err != nil {
		t.Fatalf("creating tables: %v", err)
	}
	adapter := sqladapter.New(db, sqladapter.WithDialect(sqladapter.Postgres))
	admin := core.New(adapter, auth.WithNoAuth())
	admin.RegisterResource(&Draft{})
	admin.RegisterResource(&Token{}).WithDatabaseID()
	drafts, _ := admin.GetResource("Draft")
	tokens, _ := admin.GetResource("Token")
	draft, token := &Draft{}, &Token{Label: "first"}

	//WHEN: one of each is created.
	if err := adapter.Create(context.Background(), drafts, draft); err != nil {
		t.Fatalf("creating draft: %v", err)
	}
	if err := adapter.Create(context.Background(), tokens, token); err != nil {
		t.Fatalf("creating token: %v", err)
	}

	//THEN: both know their ID.
	if draft.ID != 1 || token.ID == uuid.Nil {
		t.Fatalf("got IDs %d and %s", draft.ID, token.ID)
	}
}

var headerTokenPattern = regexp.MustCompile(`X-CSRF-Token&#34;:&#34;([0-9a-f]+)`)

// newSubmitter returns a function that posts forms the way a browser on the
// given page would, and reports the response status.
func newSubmitter(t *testing.T, handler http.Handler, page string) func(string, url.Values) int {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("creating cookie jar: %v", err)
	}
	client := &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	response, err := client.Get(server.URL + page)
	if err != nil {
		t.Fatalf("opening %s: %v", page, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("reading %s: %v", page, err)
	}
	match := headerTokenPattern.FindStringSubmatch(string(body))
	if match == nil {
		t.Fatal("page holds no CSRF token")
	}

	return func(path string, form url.Values) int {
		t.Helper()
		request, err := http.NewRequest(http.MethodPost, server.URL+path, strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatalf("building request: %v", err)
		}
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set(ui.CSRFHeaderName, match[1])
		response, err := client.Do(request)
		if err != nil {
			t.Fatalf("sending request: %v", err)
		}
		defer response.Body.Close()
		return response.StatusCode
	}
}
