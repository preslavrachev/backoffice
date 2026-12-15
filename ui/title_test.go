package ui

import (
	"database/sql"
	"net/http/httptest"
	"strings"
	"testing"

	sqladapter "github.com/preslavrachev/backoffice/adapters/sql"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
)

// TestConfiguredTitleNamesThePanel checks that the title chosen for the panel
// is the one pages and the login form show, and nothing else names the panel.
func TestConfiguredTitleNamesThePanel(t *testing.T) {
	//GIVEN: panels titled "Acme Desk", one open and one behind a login.
	pages := map[string]struct {
		authConfig auth.AuthConfig
		path       string
	}{
		"login page":  {testLogin(), "/admin/login"},
		"home page":   {auth.WithNoAuth(), "/admin/"},
		"record list": {auth.WithNoAuth(), "/admin/Note"},
	}

	for name, target := range pages {
		t.Run(name, func(t *testing.T) {
			panel := newTitledPanel(t, target.authConfig, "Acme Desk")

			//WHEN: the page is opened.
			response := panel.get(t, target.path)

			//THEN: it carries the title, and the default one is gone.
			if !strings.Contains(response.body, "Acme Desk") {
				t.Fatal("the page does not show the title")
			}
			if strings.Contains(response.body, "BackOffice Admin") || strings.Contains(response.body, "Admin Panel") {
				t.Fatal("the page still shows the default name")
			}
		})
	}
}

func newTitledPanel(t *testing.T, authConfig auth.AuthConfig, title string) *browser {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("opening database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec("CREATE TABLE notes (id INTEGER PRIMARY KEY, title TEXT)"); err != nil {
		t.Fatalf("creating notes: %v", err)
	}

	admin := core.New(sqladapter.New(db), authConfig).WithTitle(title)
	admin.RegisterResource(&Note{}).WithField("Title", func(*core.FieldBuilder) {})

	server := httptest.NewServer(Handler(admin, "/admin"))
	t.Cleanup(server.Close)
	return newBrowser(t, server.URL)
}
