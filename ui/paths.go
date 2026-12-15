package ui

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/preslavrachev/backoffice/core"
)

// defaultBasePath is assumed by templates rendered outside of Handler, and by
// the redirect settings of the built-in auth configurations.
const defaultBasePath = "/admin"

// panel is what templates need to know about where they are served.
type mount struct {
	basePath   string // without a trailing slash, empty at the root
	logoutPath string
	title      string
	nav        []navLink
}

type navLink struct {
	Title string
	Path  string
}

type panelContextKey struct{}

// withPanel makes the mount point and the navigation known to each request.
func withPanel(bo *core.BackOffice, basePath string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := mount{basePath: basePath, logoutPath: "/logout", title: bo.GetConfig().Title}
		if config := bo.GetAuth(); config != nil {
			current.logoutPath = cmp.Or(config.LogoutPath, current.logoutPath)
		}
		current.nav = navigation(bo, basePath)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), panelContextKey{}, current)))
	})
}

// navigation links resources and custom pages. Panels without custom pages
// have none, as their index page already lists everything.
func navigation(bo *core.BackOffice, basePath string) []navLink {
	pages := bo.GetPages()
	if len(pages) == 0 {
		return nil
	}

	var links []navLink
	for _, resource := range bo.GetResources() {
		if !resource.Hidden {
			links = append(links, navLink{resource.PluralName, basePath + "/" + url.PathEscape(resource.Name)})
		}
	}
	for _, page := range pages {
		links = append(links, navLink{page.Title, basePath + "/pages/" + url.PathEscape(page.ID)})
	}
	return links
}

func currentMount(ctx context.Context) mount {
	if current, ok := ctx.Value(panelContextKey{}).(mount); ok {
		return current
	}
	return mount{basePath: defaultBasePath, logoutPath: "/logout"}
}

// adminPath is where the panel is mounted, ready to have "/..." appended.
func adminPath(ctx context.Context) string {
	return currentMount(ctx).basePath
}

// homePath is the address of the panel's index page.
func homePath(ctx context.Context) string {
	return cmp.Or(adminPath(ctx), "/")
}

// panelTitle is the name the panel was given.
func panelTitle(ctx context.Context) string {
	return cmp.Or(currentMount(ctx).title, core.DefaultTitle)
}

func logoutPath(ctx context.Context) string {
	current := currentMount(ctx)
	return current.basePath + current.logoutPath
}

// panelRedirect is where to go after logging in or out. The built-in auth
// configurations name the default mount point, which means this panel.
func panelRedirect(ctx context.Context, configured string) string {
	if strings.TrimSuffix(configured, "/") == defaultBasePath || configured == "" {
		return homePath(ctx)
	}
	return configured
}
