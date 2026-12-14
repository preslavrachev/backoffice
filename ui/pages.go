package ui

import (
	"bytes"
	"net/http"
	"slices"

	"github.com/a-h/templ"
	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
)

// pageHandler serves the host app's own pages under /pages/{id}. What a page
// writes is sent as it is; RenderPage puts content inside the panel's layout.
func (h *BackOfficeHandler) pageHandler(w http.ResponseWriter, r *http.Request) {
	segments := pathSegments(r, adminPath(r.Context())+"/pages/")
	pages := h.bo.GetPages()
	index := slices.IndexFunc(pages, func(page core.Page) bool {
		return len(segments) > 0 && page.ID == segments[0]
	})
	if index < 0 {
		http.NotFound(w, r)
		return
	}

	pages[index].Handler.ServeHTTP(w, r)
}

// RenderPage writes content inside the panel's layout, for a page registered
// with WithPage. To answer with another status, call w.WriteHeader first.
// Nothing is written when rendering fails.
func RenderPage(w http.ResponseWriter, r *http.Request, title string, content templ.Component) error {
	user, _ := auth.GetAuthUser(r.Context())

	var document bytes.Buffer
	if err := LayoutWithAuth(title, content, user).Render(r.Context(), &document); err != nil {
		return err
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, err := w.Write(document.Bytes())
	return err
}
