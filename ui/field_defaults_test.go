package ui

import (
	"database/sql"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	sqladapter "github.com/preslavrachev/backoffice/adapters/sql"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
)

type Preference struct {
	ID      int            `db:"id"`
	Name    string         `db:"name"`
	Options map[string]any `db:"options"`
}

// TestNewRecordFormStartsWithFieldDefaults checks that the form for a new
// record shows each field's default, and that sending it unchanged stores them.
func TestNewRecordFormStartsWithFieldDefaults(t *testing.T) {
	forms := map[string]struct{ show, create string }{
		"full page": {"/admin/Preference/new", "/admin/Preference"},
		"side pane": {"/admin/api/Preference/new", "/admin/api/Preference"},
	}

	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a resource whose name and options have defaults, the
			// options given as a JSON string.
			records := newPreferences(t)

			//WHEN: the form for a new record is opened.
			shown := records.get(t, form.show)

			//THEN: the name and the pretty-printed options are filled in.
			name := inputValue(shown.body, "Name")
			options := textareaValue(shown.body, "Options")
			if name != "Untitled" || options != "{\n  \"theme\": \"dark\",\n  \"size\": 2\n}" {
				t.Fatalf("got name %q and options %q", name, options)
			}

			//WHEN: the form is sent as it is.
			records.submit(t, form.create, url.Values{"Name": {name}, "Options": {options}})

			//THEN: the defaults are what is stored.
			if got := records.value(t, "SELECT name FROM preferences"); got != "Untitled" {
				t.Fatalf("got name %q", got)
			}
			if got := records.value(t, "SELECT options FROM preferences"); got != `{"size":2,"theme":"dark"}` {
				t.Fatalf("got options %q", got)
			}
		})
	}
}

func inputValue(body, name string) string {
	match := regexp.MustCompile(`<input[^>]*name="` + name + `"[^>]*value="([^"]*)"`).FindStringSubmatch(body)
	if match == nil {
		return ""
	}
	return html.UnescapeString(match[1])
}

func textareaValue(body, name string) string {
	match := regexp.MustCompile(`(?s)<textarea[^>]*name="` + name + `"[^>]*>(.*?)</textarea>`).FindStringSubmatch(body)
	if match == nil {
		return ""
	}
	return html.UnescapeString(match[1])
}

func newPreferences(t *testing.T) *records {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("opening database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })

	result := &records{db: db}
	result.exec(t, `CREATE TABLE preferences (id INTEGER PRIMARY KEY, name TEXT NOT NULL DEFAULT '', options TEXT)`)

	admin := core.New(sqladapter.New(db), auth.WithNoAuth())
	admin.RegisterResource(&Preference{}).
		WithField("Name", func(f *core.FieldBuilder) { f.Default("Untitled") }).
		WithField("Options", func(f *core.FieldBuilder) { f.Default(`{"theme":"dark","size":2}`) })

	mux := http.NewServeMux()
	mux.Handle("/admin/", Handler(admin, "/admin"))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	result.browser = newBrowser(t, server.URL)
	result.token = headerToken(t, result.get(t, "/admin/Preference").body)
	return result
}

type Setting struct {
	ID    int    `db:"id"`
	Title string `db:"title"`
	Mode  string `db:"mode"`
}

// TestRefusedEditDoesNotShowDefaults checks that when an edit is refused, a
// field left out of it does not show its default, which the next try would
// then save over the stored value.
func TestRefusedEditDoesNotShowDefaults(t *testing.T) {
	forms := map[string]struct {
		path   string
		status int
	}{
		"full page": {"/admin/Setting/1/edit", http.StatusUnprocessableEntity},
		"side pane": {"/admin/api/Setting/1", http.StatusOK},
	}

	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a stored setting, whose mode has a default.
			records := newSettings(t)
			records.exec(t, `INSERT INTO settings VALUES (1, 'Keep', 'manual')`)

			//WHEN: an edit with an empty title and no mode is sent.
			response := records.submit(t, form.path, url.Values{"_method": {"PUT"}, "Title": {""}})

			//THEN: the form is refused and does not show the default mode.
			if response.status != form.status || !strings.Contains(response.body, "This field is required") {
				t.Fatalf("got status %d without the message", response.status)
			}
			if strings.Contains(response.body, "preset") {
				t.Fatal("the form shows the default mode")
			}
		})
	}
}

func newSettings(t *testing.T) *records {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("opening database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })

	result := &records{db: db}
	result.exec(t, `CREATE TABLE settings (id INTEGER PRIMARY KEY, title TEXT NOT NULL DEFAULT '', mode TEXT NOT NULL DEFAULT '')`)

	admin := core.New(sqladapter.New(db), auth.WithNoAuth())
	admin.RegisterResource(&Setting{}).
		WithField("Title", func(f *core.FieldBuilder) { f.Required(true) }).
		WithField("Mode", func(f *core.FieldBuilder) { f.Default("preset") })

	mux := http.NewServeMux()
	mux.Handle("/admin/", Handler(admin, "/admin"))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	result.browser = newBrowser(t, server.URL)
	result.token = headerToken(t, result.get(t, "/admin/Setting").body)
	return result
}
