package ui

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	sqladapter "github.com/preslavrachev/backoffice/adapters/sql"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
)

// TestLimitedResourcesRefuseChanges checks that each limit refuses its own
// requests and leaves the others working.
func TestLimitedResourcesRefuseChanges(t *testing.T) {
	requests := map[string]struct{ method, path string }{
		"create page":  {http.MethodGet, "/admin/Entry/new"},
		"create pane":  {http.MethodGet, "/admin/api/Entry/new"},
		"create":       {http.MethodPost, "/admin/Entry"},
		"create async": {http.MethodPost, "/admin/api/Entry"},
		"edit page":    {http.MethodGet, "/admin/Entry/1/edit"},
		"edit pane":    {http.MethodGet, "/admin/api/Entry/1/edit"},
		"edit":         {http.MethodPost, "/admin/Entry/1/edit"},
		"edit async":   {http.MethodPost, "/admin/api/Entry/1"},
		"delete":       {http.MethodDelete, "/admin/api/Entry/1"},
		"delete page":  {http.MethodPost, "/admin/Entry/1?_method=DELETE"},
	}
	limits := map[string]struct {
		limit   func(*core.ResourceBuilder)
		refused string // prefixes of the request names that are refused
	}{
		"read-only": {func(b *core.ResourceBuilder) { b.ReadOnly(true) }, "create edit delete"},
		"no create": {func(b *core.ResourceBuilder) { b.DisableCreate() }, "create"},
		"no delete": {func(b *core.ResourceBuilder) { b.DisableDelete() }, "delete"},
	}

	for limitName, tc := range limits {
		for requestName, request := range requests {
			t.Run(limitName+"/"+requestName, func(t *testing.T) {
				//GIVEN: a limited resource with one entry.
				entries := newEntries(t, tc.limit)

				//WHEN: the request is made.
				response := entries.send(t, request.method, request.path,
					url.Values{"Title": {"Changed"}, "_method": {methodFor(requestName)}}, entries.token)

				//THEN: it is refused only if the limit covers it.
				kind, _, _ := strings.Cut(requestName, " ")
				refused := strings.Contains(tc.refused, kind)
				if (response.status == http.StatusForbidden) != refused {
					t.Fatalf("got status %d, refused should be %v", response.status, refused)
				}
				if refused && entries.titles(t) != "First" {
					t.Fatalf("refused request changed the entries")
				}
			})
		}
	}
}

// TestLimitedResourcesHideButtons checks that each limit hides what it forbids
// and keeps offering the rest.
func TestLimitedResourcesHideButtons(t *testing.T) {
	adds, edits, deletes := "/Entry/new", `data-pw="edit-button"`, `data-pw="delete-button"`
	limits := map[string]struct {
		limit           func(*core.ResourceBuilder)
		hidden, offered []string
	}{
		"read-only": {func(b *core.ResourceBuilder) { b.ReadOnly(true) },
			[]string{adds, "/1/edit", edits, deletes, `value="DELETE"`}, nil},
		"no create": {func(b *core.ResourceBuilder) { b.DisableCreate() },
			[]string{adds}, []string{edits, deletes, `value="DELETE"`}},
		"no delete": {func(b *core.ResourceBuilder) { b.DisableDelete() },
			[]string{deletes, "hx-delete=", `value="DELETE"`}, []string{adds, edits}},
	}

	for name, tc := range limits {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a limited resource with one entry.
			entries := newEntries(t, tc.limit)

			//WHEN: its pages are opened.
			pages := entries.get(t, "/admin/").body + entries.get(t, "/admin/Entry").body + entries.get(t, "/admin/Entry/1").body

			//THEN: only what the limit forbids is missing.
			for _, offer := range tc.hidden {
				if strings.Contains(pages, offer) {
					t.Errorf("pages still offer %s", offer)
				}
			}
			for _, offer := range tc.offered {
				if !strings.Contains(pages, offer) {
					t.Errorf("pages no longer offer %s", offer)
				}
			}
		})
	}
}

// TestBeforeSaveFillsWhatTheFormLacks checks that what the hook sets is saved,
// on a new record and on an edited one.
func TestBeforeSaveFillsWhatTheFormLacks(t *testing.T) {
	//GIVEN: a slug column without a default, which the form does not have.
	entries := newEntries(t, func(b *core.ResourceBuilder) {
		b.WithBeforeSave(func(_ context.Context, record any, isNew bool) error {
			entry := record.(*Entry)
			if isNew {
				slug := "slug-of-" + entry.Title
				entry.Slug = &slug
				entry.History = map[string]string{"made": entry.Title}
				return nil
			}
			entry.History["changed"] = entry.Title + " at " + *entry.Slug
			return nil
		})
	})

	//WHEN: an entry is created and then renamed.
	created := entries.send(t, http.MethodPost, "/admin/Entry", url.Values{"Title": {"Second"}}, entries.token)
	edited := entries.send(t, http.MethodPost, "/admin/api/Entry/2", url.Values{"Title": {"Third"}}, entries.token)

	//THEN: both saves hold what the hook added.
	if created.status != http.StatusSeeOther || edited.status != http.StatusOK {
		t.Fatalf("got statuses %d and %d", created.status, edited.status)
	}
	var got string
	if err := entries.db.QueryRow("SELECT title || '|' || slug || '|' || history FROM entries WHERE id = 2").Scan(&got); err != nil {
		t.Fatalf("reading entry: %v", err)
	}
	if want := `Third|slug-of-Second|{"changed":"Third at slug-of-Second","made":"Second"}`; got != want {
		t.Fatalf("got %s", got)
	}
}

// TestBeforeSaveErrorStopsTheSave checks that the hook's error is shown in the
// form and nothing is written.
func TestBeforeSaveErrorStopsTheSave(t *testing.T) {
	forms := map[string]struct {
		path   string
		status int
	}{
		"create page": {"/admin/Entry", http.StatusUnprocessableEntity},
		"create pane": {"/admin/api/Entry", http.StatusOK},
		"edit page":   {"/admin/Entry/1/edit", http.StatusUnprocessableEntity},
		"edit pane":   {"/admin/api/Entry/1", http.StatusOK},
	}

	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			//GIVEN: a hook that refuses.
			entries := newEntries(t, func(b *core.ResourceBuilder) {
				b.WithBeforeSave(func(context.Context, any, bool) error { return errors.New("The month is closed") })
			})

			//WHEN: the form is saved.
			response := entries.send(t, http.MethodPost, form.path,
				url.Values{"Title": {"Changed"}, "_method": {"PUT"}}, entries.token)

			//THEN: the form shows why and nothing changed.
			if response.status != form.status || !strings.Contains(response.body, "The month is closed") {
				t.Fatalf("got status %d without the message", response.status)
			}
			if got := entries.titles(t); got != "First" {
				t.Fatalf("got titles %q", got)
			}
		})
	}
}

// TestBeforeSaveWorksOnItsOwnCopy checks that a hook changing values the
// adapter shares has them saved, and that a refusal leaves them as they were.
func TestBeforeSaveWorksOnItsOwnCopy(t *testing.T) {
	cases := map[string]struct {
		refusal error
		want    string
	}{
		"accepted": {nil, `changed|{"by":"hook"}|{"Labels":{"by":"hook"}}`},
		"refused":  {errors.New("no"), `first|{}|{}`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			//GIVEN: an adapter sharing its record, and a hook changing what it refers to.
			slug := "first"
			shared := &Entry{ID: 1, Title: "First", Slug: &slug, History: map[string]string{},
				Meta: Meta{Labels: map[string]string{}}}
			entries := newSharingEntries(t, shared, func(_ context.Context, record any, _ bool) error {
				*record.(*Entry).Slug = "changed"
				record.(*Entry).History["by"] = "hook"
				record.(*Entry).Meta.Labels["by"] = "hook"
				return tc.refusal
			})

			//WHEN: the entry is edited.
			entries.send(t, http.MethodPost, "/admin/api/Entry/1", url.Values{"Title": {"First"}}, entries.token)

			//THEN: the database has the outcome and the shared record is untouched.
			var got string
			if err := entries.db.QueryRow("SELECT slug || '|' || history || '|' || meta FROM entries").Scan(&got); err != nil {
				t.Fatalf("reading entry: %v", err)
			}
			if got != tc.want || slug != "first" || len(shared.History) != 0 || len(shared.Meta.Labels) != 0 {
				t.Fatalf("stored %s, shared slug %s, history %v and labels %v", got, slug, shared.History, shared.Meta.Labels)
			}
		})
	}
}

// TestDetachCopiesCycles checks that a record referring back to itself is
// copied once, with the copy referring to itself.
func TestDetachCopiesCycles(t *testing.T) {
	//GIVEN: a record holding a pointer, a map and a slice that lead back to themselves.
	type node struct {
		Next *node
		Map  map[string]any
		List []any
	}
	original := &node{Map: map[string]any{}, List: make([]any, 1)}
	original.Next = original
	original.Map["self"] = original.Map
	original.List[0] = original.List
	record := *original

	//WHEN: it is detached.
	detacher{}.model(reflect.ValueOf(&record).Elem())

	//THEN: the copy loops within itself and shares nothing with the original.
	record.Map["added"] = true
	self := record.Map["self"].(map[string]any)
	list := record.List[0].([]any)
	if record.Next == original || record.Next.Next != record.Next {
		t.Fatal("pointer cycle not copied")
	}
	if self["added"] != true || original.Map["added"] != nil {
		t.Fatal("map cycle not copied")
	}
	if &list[0] != &record.List[0] || &list[0] == &original.List[0] {
		t.Fatal("slice cycle not copied")
	}
}

// methodFor is the form's _method field for a request of that name.
func methodFor(name string) string {
	if strings.HasPrefix(name, "delete") {
		return "DELETE"
	}
	return "PUT"
}

type Entry struct {
	ID      uint              `db:"id"`
	Title   string            `db:"title"`
	Slug    *string           `db:"slug"`
	History map[string]string `db:"history"`
	Meta    Meta              `db:"meta"`
}

// Meta is stored as JSON, which takes no notice of db tags.
type Meta struct {
	Labels map[string]string `db:"-"`
}

type entries struct {
	*browser
	db    *sql.DB
	token string
}

func (e *entries) titles(t *testing.T) string {
	t.Helper()
	var titles string
	if err := e.db.QueryRow("SELECT group_concat(title) FROM entries").Scan(&titles); err != nil {
		t.Fatalf("reading entries: %v", err)
	}
	return titles
}

func newEntries(t *testing.T, configure func(*core.ResourceBuilder)) *entries {
	t.Helper()
	return newEntriesOn(t, func(a *sqladapter.Adapter) core.Adapter { return a }, configure)
}

func newSharingEntries(t *testing.T, record *Entry, hook core.BeforeSaveFunc) *entries {
	t.Helper()
	return newEntriesOn(t, func(a *sqladapter.Adapter) core.Adapter { return sharing{a, record} },
		func(b *core.ResourceBuilder) { b.WithBeforeSave(hook) })
}

func newEntriesOn(t *testing.T, adapt func(*sqladapter.Adapter) core.Adapter, configure func(*core.ResourceBuilder)) *entries {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("opening database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE entries (id INTEGER PRIMARY KEY, title TEXT NOT NULL, slug TEXT NOT NULL, history TEXT, meta TEXT);
		INSERT INTO entries VALUES (1, 'First', 'first', '{}', '{}');
	`); err != nil {
		t.Fatalf("creating entries: %v", err)
	}

	admin := core.New(adapt(sqladapter.New(db)), auth.WithNoAuth())
	configure(admin.RegisterResource(&Entry{}).WithField("Title", func(*core.FieldBuilder) {}))

	server := httptest.NewServer(Handler(admin, "/admin"))
	t.Cleanup(server.Close)
	result := &entries{db: db, browser: newBrowser(t, server.URL)}
	result.token = headerToken(t, result.get(t, "/admin/Entry").body)
	return result
}

// sharing is an adapter that hands out the same record on every read.
type sharing struct {
	*sqladapter.Adapter
	record *Entry
}

func (s sharing) GetByID(context.Context, *core.Resource, any) (any, error) {
	return s.record, nil
}
