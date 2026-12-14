package ui

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"
	"github.com/google/uuid"
	sqladapter "github.com/preslavrachev/backoffice/adapters/sql"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
)

type Owner struct {
	ID   uint   `db:"id"`
	Name string `db:"name"`
}

type Settings struct {
	Colour string `json:"colour"`
	Size   int    `json:"size"`
}

type Gadget struct {
	ID       uuid.UUID       `db:"id"`
	Name     string          `db:"name"`
	Role     string          `db:"role"`
	Active   bool            `db:"active"`
	Released time.Time       `db:"released"`
	OwnerID  *uint           `db:"owner_id"`
	Owner    *Owner          `db:"-"`
	Meta     map[string]any  `db:"meta"`
	Settings Settings        `db:"settings"`
	Tags     []string        `db:"tags"`
	Raw      json.RawMessage `db:"raw"`
}

type Article struct {
	Slug  string `db:"slug,primary"`
	Title string `db:"title"`
}

type Ticket struct {
	ID    int    `db:"id"`
	Title string `db:"title"`
}

// TestRecordWithGeneratedIDCanBeManaged checks that a record whose key the
// database cannot make up can be created, opened, edited and deleted.
func TestRecordWithGeneratedIDCanBeManaged(t *testing.T) {
	//GIVEN: a gadgets table whose uuid key has no default.
	records := newRecords(t)

	//WHEN: a gadget is created.
	created := records.submit(t, "/admin/Gadget", url.Values{"Name": {"Lamp"}})

	//THEN: it has an ID of its own.
	if created.status != http.StatusSeeOther {
		t.Fatalf("got status %d: %s", created.status, created.body)
	}
	id := records.value(t, "SELECT id FROM gadgets")
	if _, err := uuid.Parse(id); err != nil {
		t.Fatalf("got ID %q, want a uuid", id)
	}

	//WHEN: its pages are opened and it is deleted.
	detail := records.get(t, "/admin/Gadget/"+id)
	edit := records.get(t, "/admin/Gadget/"+id+"/edit")
	deleted := records.submit(t, "/admin/Gadget/"+id, url.Values{"_method": {"DELETE"}})

	//THEN: every one of them works.
	if detail.status != http.StatusOK || edit.status != http.StatusOK || deleted.status != http.StatusSeeOther {
		t.Fatalf("got statuses %d, %d and %d", detail.status, edit.status, deleted.status)
	}
	if count := records.value(t, "SELECT COUNT(*) FROM gadgets"); count != "0" {
		t.Fatalf("got %s gadgets, want 0", count)
	}
}

// TestRequiredFieldsCannotBeBlanked checks that erasing a required value is
// refused, and that the record keeps it.
func TestRequiredFieldsCannotBeBlanked(t *testing.T) {
	forms := map[string]struct {
		path   string
		status int
	}{
		"full page": {"/admin/Gadget/%s/edit", http.StatusUnprocessableEntity},
		"side pane": {"/admin/api/Gadget/%s", http.StatusOK},
	}

	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a gadget, whose name is required.
			records := newRecords(t)
			records.submit(t, "/admin/Gadget", url.Values{"Name": {"Lamp"}})
			path := fmt.Sprintf(form.path, records.value(t, "SELECT id FROM gadgets"))

			//WHEN: its name is replaced with spaces and saved.
			response := records.submit(t, path, url.Values{"_method": {"PUT"}, "Name": {"  "}})

			//THEN: the form says so and the name stays.
			if response.status != form.status || !strings.Contains(response.body, "This field is required") {
				t.Fatalf("got status %d without the message", response.status)
			}
			if got := records.value(t, "SELECT name FROM gadgets"); got != "Lamp" {
				t.Fatalf("got name %q, want Lamp", got)
			}
		})
	}
}

// TestEditCanEmptyFieldsAndLeavesTheRestAlone checks that unticking, erasing
// and clearing are saved, and that values the form cannot edit survive.
func TestEditCanEmptyFieldsAndLeavesTheRestAlone(t *testing.T) {
	//GIVEN: a gadget with a release date, an owner and everything filled in.
	records := newRecords(t)
	const id = "3f2b8c1a-9d4e-4f6a-8b2c-1e5d7a9c0b13"
	records.exec(t, `INSERT INTO gadgets VALUES ('`+id+`', 'Lamp', 'spare', 1, '2024-05-01 10:00:00', 7,
		'{"a":1}', '{"colour":"red","size":2}', '["x"]', '{"n":1}')`)

	//WHEN: the edit form is saved with the box unticked and the texts erased.
	saved := records.submit(t, "/admin/Gadget/"+id+"/edit", url.Values{
		"_method": {"PUT"}, "Name": {"Lamp"}, "Role": {""}, "Active": {"false"}, "Released": {""}, "OwnerID": {"0xc000"},
		"Meta": {""}, "Settings": {`{"colour":"red","size":2}`}, "Tags": {" "}, "Raw": {""},
	})

	//THEN: the emptied fields are stored empty and the others are unchanged.
	if saved.status != http.StatusSeeOther {
		t.Fatalf("got status %d: %s", saved.status, saved.body)
	}
	got := records.value(t, `SELECT role || '|' || active || '|' || strftime('%Y-%m-%d', released) || '|' || owner_id || '|' ||
		coalesce(meta, 'NULL') || '|' || coalesce(tags, 'NULL') || '|' || coalesce(raw, 'NULL') FROM gadgets`)
	if want := "|0|2024-05-01|7|NULL|NULL|NULL"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// TestCheckboxSavesWhatTheBrowserSends checks that a ticked box is stored as
// true and an unticked one as false.
func TestCheckboxSavesWhatTheBrowserSends(t *testing.T) {
	sent := map[string]struct {
		values []string
		want   string
	}{
		"ticked":   {[]string{"true", "false"}, "true"},
		"unticked": {[]string{"false"}, "false"},
	}

	for name, box := range sent {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a panel of gadgets.
			records := newRecords(t)

			//WHEN: one is created with those checkbox values.
			records.submit(t, "/admin/Gadget", url.Values{"Name": {"Lamp"}, "Active": box.values})

			//THEN: the box is stored accordingly.
			if got := records.value(t, "SELECT CASE WHEN active THEN 'true' ELSE 'false' END FROM gadgets"); got != box.want {
				t.Fatalf("got %s, want %s", got, box.want)
			}
		})
	}
}

// TestCheckboxValueComesFirst checks that an app reading only the first value
// of a submitted checkbox sees whether it was ticked.
func TestCheckboxValueComesFirst(t *testing.T) {
	field := core.FieldInfo{Name: "Active", Type: "bool"}
	templates := map[string]templ.Component{
		"FormField":         FormField(field, "true"),
		"SidePaneFormField": SidePaneFormField(field, "true"),
	}

	for name, template := range templates {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a boolean field.
			var page strings.Builder

			//WHEN: its input is rendered.
			err := template.Render(context.Background(), &page)

			//THEN: the checkbox comes before the hidden fallback.
			checkbox := strings.Index(page.String(), `type="checkbox"`)
			if err != nil || checkbox < 0 || checkbox > strings.Index(page.String(), `type="hidden"`) {
				t.Fatalf("got %s and error %v", page.String(), err)
			}
		})
	}
}

// TestJSONFieldsAreStoredAndShown checks that JSON typed into a form is saved,
// pretty-printed for editing and shortened in lists.
func TestJSONFieldsAreStoredAndShown(t *testing.T) {
	//GIVEN: a panel of gadgets.
	records := newRecords(t)

	//WHEN: one is created with a value for each kind of JSON field.
	records.submit(t, "/admin/Gadget", url.Values{
		"Name":     {"Lamp"},
		"Meta":     {`{"serial": 9007199254740993, "note": "<b>"}`},
		"Settings": {`{"colour": "blue", "size": 3}`},
		"Tags":     {`["a", "b"]`},
		"Raw":      {`[{"deep": true}]`},
	})

	//THEN: the values are stored without losing anything.
	got := records.value(t, "SELECT meta || settings || tags || raw FROM gadgets")
	want := `{"note":"<b>","serial":9007199254740993}{"colour":"blue","size":3}["a","b"][{"deep":true}]`
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}

	//WHEN: the list and the edit form are opened.
	list := records.get(t, "/admin/Gadget").body
	edit := records.get(t, "/admin/Gadget/"+records.value(t, "SELECT id FROM gadgets")+"/edit").body

	//THEN: the list shows a preview and the form shows indented JSON.
	if !strings.Contains(list, "{&#34;colour&#34;:&#34;blue&#34;,&#34;size&#34;:3}") || strings.Contains(list, "2 tag") {
		t.Fatal("list does not preview the JSON values")
	}
	if !strings.Contains(edit, "{\n  &#34;colour&#34;: &#34;blue&#34;,") {
		t.Fatal("edit form does not indent the JSON")
	}
}

// TestInvalidInputIsShownInTheForm checks that a mistake is explained next to
// what was typed, and that nothing is saved.
func TestInvalidInputIsShownInTheForm(t *testing.T) {
	//GIVEN: a panel of gadgets and tickets.
	records := newRecords(t)

	mistakes := map[string]struct {
		field, text, message string
	}{
		"broken JSON": {"Meta", `{"a":`, "Enter valid JSON"},
		"unknown key": {"Settings", `{"color": "red"}`, "does not fit the field"},
		"wrong shape": {"Tags", `{"a": 1}`, "does not fit the field"},
	}
	forms := map[string]struct {
		path   string
		status int
	}{
		"full page": {"/admin/Gadget", http.StatusUnprocessableEntity},
		"side pane": {"/admin/api/Gadget", http.StatusOK},
	}

	for formName, form := range forms {
		for name, mistake := range mistakes {
			t.Run(formName+"/"+name, func(t *testing.T) {
				//WHEN: the form is submitted with the mistake.
				response := records.submit(t, form.path, url.Values{"Name": {"Lamp"}, mistake.field: {mistake.text}})

				//THEN: the form comes back with the message and the text.
				if response.status != form.status {
					t.Fatalf("got status %d, want %d", response.status, form.status)
				}
				typed := strings.ReplaceAll(mistake.text, `"`, "&#34;")
				if !strings.Contains(response.body, mistake.message) || !strings.Contains(response.body, typed) {
					t.Fatal("form does not show the message and the typed text")
				}
				if count := records.value(t, "SELECT COUNT(*) FROM gadgets"); count != "0" {
					t.Fatalf("got %s gadgets, want 0", count)
				}
			})
		}
	}
}

// TestTypedIDsWorkInAddresses checks that an ID chosen by a person keeps
// working in links, even with spaces, slashes or question marks in it.
func TestTypedIDsWorkInAddresses(t *testing.T) {
	//GIVEN: a panel of articles keyed by their slug.
	records := newRecords(t)

	//WHEN: one is created with an awkward slug.
	created := records.submit(t, "/admin/Article", url.Values{"Slug": {"a b/c?d#e%//../f"}, "Title": {"Odd"}})

	//THEN: its link from the list opens, edits and deletes it.
	if created.status != http.StatusSeeOther {
		t.Fatalf("got status %d: %s", created.status, created.body)
	}
	link := regexp.MustCompile(`href="(/admin/Article/[^"]+)"`).FindStringSubmatch(records.get(t, "/admin/Article").body)
	if link == nil {
		t.Fatal("list has no link to the article")
	}
	path := link[1]
	if detail := records.get(t, path); detail.status != http.StatusOK || !strings.Contains(detail.body, "Odd") {
		t.Fatalf("got status %d for %s", detail.status, path)
	}
	records.submit(t, strings.Replace(path, "/admin/", "/admin/api/", 1), url.Values{"Title": {"Even"}})
	if got := records.value(t, "SELECT slug || '|' || title FROM articles"); got != "a b/c?d#e%//../f|Even" {
		t.Fatalf("got %q after editing", got)
	}
	records.submit(t, path, url.Values{"_method": {"DELETE"}})
	if count := records.value(t, "SELECT COUNT(*) FROM articles"); count != "0" {
		t.Fatalf("got %s articles, want 0", count)
	}
}

// TestIDsThatClashWithPagesAreRefused checks that an ID which would hide one
// of the panel's own pages cannot be chosen.
func TestIDsThatClashWithPagesAreRefused(t *testing.T) {
	records := newRecords(t)

	for _, slug := range []string{"", ".", "..", "new"} {
		t.Run(slug, func(t *testing.T) {
			//GIVEN: a panel of articles.

			//WHEN: one is created with that slug.
			response := records.submit(t, "/admin/Article", url.Values{"Slug": {slug}})

			//THEN: it is refused.
			if response.status != http.StatusUnprocessableEntity {
				t.Fatalf("got status %d, want 422", response.status)
			}
		})
	}
}

// TestNumberedIDsKeepTheirType checks that actions receive an ID of the type
// the app declared, and that a new record's real ID is reported back.
func TestNumberedIDsKeepTheirType(t *testing.T) {
	//GIVEN: a panel whose tickets have int IDs.
	records := newRecords(t)

	//WHEN: a ticket is created and an action is run on it.
	created := records.submit(t, "/admin/api/Ticket", url.Values{"Title": {"Broken lamp"}})
	records.submit(t, "/admin/api/Ticket/1/action", url.Values{"action_id": {"close"}})

	//THEN: the page highlights ticket 1 and the action got an int.
	if !strings.Contains(created.body, `sessionStorage.setItem('highlightItemId', "1")`) {
		t.Fatal("the new ticket's ID was not reported")
	}
	if records.actionID != 1 {
		t.Fatalf("got action ID %#v, want int 1", records.actionID)
	}
}

// TestRelationshipColumnSortsByItsKey checks that clicking the header of a
// related record orders the list instead of failing.
func TestRelationshipColumnSortsByItsKey(t *testing.T) {
	//GIVEN: two gadgets whose owners sort the other way round from their names.
	records := newRecords(t)
	records.exec(t, `INSERT INTO gadgets (id, name, active, released, owner_id, settings) VALUES
		('00000000-0000-0000-0000-000000000001', 'Alpha', 0, '2024-01-01', 2, '{}'),
		('00000000-0000-0000-0000-000000000002', 'Bravo', 0, '2024-01-01', 1, '{}')`)

	//WHEN: the list is sorted by owner.
	response := records.get(t, "/admin/Gadget?sort=Owner&direction=asc")

	//THEN: the first owner's gadget comes first.
	if response.status != http.StatusOK {
		t.Fatalf("got status %d: %s", response.status, response.body)
	}
	if strings.Index(response.body, "Bravo") > strings.Index(response.body, "Alpha") {
		t.Fatal("gadgets are not ordered by owner")
	}
}

// TestExportedFormTemplatesKeepTheirParameters checks that apps rendering the
// form templates themselves still get a filled-in form.
func TestExportedFormTemplatesKeepTheirParameters(t *testing.T) {
	admin := core.New(nil, auth.WithNoAuth())
	admin.RegisterResource(&Ticket{}).WithField("Title", func(*core.FieldBuilder) {})
	resource, _ := admin.GetResource("Ticket")
	ticket := &Ticket{ID: 4, Title: "Broken lamp"}

	templates := map[string]templ.Component{
		"Form":               Form(resource, ticket, true),
		"FormFields":         FormFields(resource, ticket, true),
		"SidePaneForm":       SidePaneForm(resource, ticket, true),
		"SidePaneFormFields": SidePaneFormFields(resource, ticket, true),
	}

	for name, template := range templates {
		t.Run(name, func(t *testing.T) {
			//GIVEN: an existing ticket.
			var page strings.Builder

			//WHEN: the template is rendered for editing it.
			err := template.Render(context.Background(), &page)

			//THEN: the form holds its title.
			if err != nil || !strings.Contains(page.String(), `value="Broken lamp"`) {
				t.Fatalf("form is not filled in (error %v)", err)
			}
		})
	}
}

// TestEditFormsAcceptRecordsReturnedByValue checks that an adapter may return
// the record itself rather than a pointer to it.
func TestEditFormsAcceptRecordsReturnedByValue(t *testing.T) {
	//GIVEN: a panel whose adapter returns records by value.
	records := newRecords(t, func(adapter *sqladapter.Adapter) core.Adapter { return valueAdapter{adapter} })
	records.exec(t, `INSERT INTO tickets VALUES (1, 'Broken lamp')`)

	for _, path := range []string{"/admin/Ticket/1", "/admin/Ticket/1/edit", "/admin/api/Ticket/1/edit"} {
		//WHEN: a page of the record is opened.
		response := records.get(t, path)

		//THEN: it shows the record.
		if response.status != http.StatusOK || !strings.Contains(response.body, "Broken lamp") {
			t.Fatalf("got status %d for %s", response.status, path)
		}
	}
}

type valueAdapter struct{ *sqladapter.Adapter }

func (a valueAdapter) GetByID(ctx context.Context, resource *core.Resource, id any) (any, error) {
	item, err := a.Adapter.GetByID(ctx, resource, id)
	if err != nil {
		return nil, err
	}
	return reflect.ValueOf(item).Elem().Interface(), nil
}

type records struct {
	*browser
	db       *sql.DB
	token    string
	actionID any
}

func (p *records) submit(t *testing.T, path string, form url.Values) page {
	t.Helper()
	return p.send(t, http.MethodPost, path, form, p.token)
}

func (p *records) exec(t *testing.T, query string) {
	t.Helper()
	if _, err := p.db.Exec(query); err != nil {
		t.Fatalf("running statement: %v", err)
	}
}

func (p *records) value(t *testing.T, query string) string {
	t.Helper()
	var value any
	if err := p.db.QueryRow(query).Scan(&value); err != nil {
		t.Fatalf("reading value: %v", err)
	}
	if text, ok := value.([]byte); ok {
		return string(text)
	}
	return fmt.Sprint(value)
}

func newRecords(t *testing.T, wrap ...func(*sqladapter.Adapter) core.Adapter) *records {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("opening database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })

	result := &records{db: db}
	result.exec(t, `
		CREATE TABLE gadgets (id TEXT NOT NULL PRIMARY KEY, name TEXT NOT NULL, role TEXT NOT NULL DEFAULT '', active BOOLEAN NOT NULL,
			released DATETIME NOT NULL, owner_id INTEGER, meta TEXT, settings TEXT NOT NULL, tags TEXT, raw TEXT);
		CREATE TABLE articles (slug TEXT NOT NULL PRIMARY KEY, title TEXT NOT NULL);
		CREATE TABLE tickets (id INTEGER PRIMARY KEY, title TEXT NOT NULL);
	`)

	var adapter core.Adapter = sqladapter.New(db)
	for _, wrapper := range wrap {
		adapter = wrapper(sqladapter.New(db))
	}
	admin := core.New(adapter, auth.WithNoAuth())
	plain := func(*core.FieldBuilder) {}
	gadgets := admin.RegisterResource(&Gadget{}).
		WithField("Name", func(f *core.FieldBuilder) { f.Required(true) })
	for _, name := range []string{"Role", "Active", "Released", "OwnerID", "Meta", "Settings", "Tags", "Raw"} {
		gadgets.WithField(name, plain)
	}
	gadgets.WithManyToOneField("Owner", "Owner", nil)
	admin.RegisterResource(&Article{}).WithField("Title", plain)
	admin.RegisterResource(&Ticket{}).
		WithField("Title", plain).
		WithAction("close", "Close", func(_ context.Context, id any) error {
			result.actionID = id
			return nil
		})

	mux := http.NewServeMux()
	mux.Handle("/admin/", Handler(admin, "/admin"))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	result.browser = newBrowser(t, server.URL)
	result.token = headerToken(t, result.get(t, "/admin/Ticket").body)
	return result
}
