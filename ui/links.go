package ui

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/preslavrachev/backoffice/core"
)

// maxLinkOptions caps the records offered by the picker at once.
const maxLinkOptions = 20

// linkedRecord is a related record as the relation panel shows it.
type linkedRecord struct {
	ID    string
	Label string
}

// linksView is one many-to-many relation of one record.
type linksView struct {
	Relation core.ManyToMany
	Related  *core.Resource
	URL      string // where the panel's requests go
	ReadOnly bool
	Records  []linkedRecord
	Options  []linkedRecord
}

// linkTarget is what a request about a relation works on.
type linkTarget struct {
	adapter core.ManyToManyAdapter
	link    core.Link
	view    linksView
}

// linkError says why a relation cannot be served, and with which status.
type linkError struct {
	status  int
	message string
}

func (e *linkError) Error() string {
	return e.message
}

// handleLinks serves /api/{resource}/{id}/links/{field}[/{options or related ID}].
func (h *BackOfficeHandler) handleLinks(w http.ResponseWriter, r *http.Request, resource *core.Resource, idStr, name string, rest []string) {
	var serve func(*linkTarget) error
	switch {
	case len(rest) == 0 && r.Method == http.MethodGet:
		serve = func(target *linkTarget) error { return h.renderLinks(w, r, target) }
	case len(rest) == 0 && r.Method == http.MethodPost:
		serve = func(target *linkTarget) error { return h.attach(w, r, target) }
	case len(rest) == 1 && rest[0] == "options" && r.Method == http.MethodGet:
		serve = func(target *linkTarget) error { return h.renderLinkOptions(w, r, target) }
	case len(rest) == 1 && r.Method == http.MethodDelete:
		serve = func(target *linkTarget) error { return h.detach(w, r, target, rest[0]) }
	default:
		h.writeHTTPError(w, "Invalid API operation", http.StatusMethodNotAllowed)
		return
	}

	target, err := h.openLink(r, resource, idStr, name)
	if err == nil {
		err = serve(target)
	}
	if err == nil {
		return
	}

	var refused *linkError
	if !errors.As(err, &refused) {
		refused = &linkError{http.StatusInternalServerError, err.Error()}
	}
	// HTMX leaves an error response out of the page, so a panel that cannot be
	// shown says why in a successful one
	if len(rest) == 0 && r.Method == http.MethodGet && refused.status >= http.StatusInternalServerError {
		if err := linksMessage(refused.message).Render(r.Context(), w); err == nil {
			return
		}
	}
	h.writeHTTPErrorWithToast(w, refused.message, refused.status, "error")
}

func (h *BackOfficeHandler) openLink(r *http.Request, resource *core.Resource, idStr, name string) (*linkTarget, error) {
	index := slices.IndexFunc(resource.ManyToMany, func(relation core.ManyToMany) bool { return relation.Name == name })
	if index < 0 {
		return nil, &linkError{http.StatusNotFound, "Unknown relation"}
	}
	relation := resource.ManyToMany[index]

	id, err := resource.ParseID(idStr)
	if err != nil {
		return nil, &linkError{http.StatusBadRequest, "Invalid ID format"}
	}
	if _, err := h.bo.GetAdapter().GetByID(r.Context(), resource, id); err != nil {
		return nil, &linkError{http.StatusNotFound, resource.DisplayName + " not found"}
	}

	related, ok := h.bo.GetResource(relation.RelatedModel)
	if !ok {
		return nil, &linkError{http.StatusInternalServerError, relation.RelatedModel + " is not a registered resource"}
	}
	if relation.Through.Table == "" || relation.Through.OwnerColumn == "" || relation.Through.RelatedColumn == "" {
		return nil, &linkError{http.StatusInternalServerError, relation.Name + " has no join table, set one with Through"}
	}
	adapter, ok := h.bo.GetAdapter().(core.ManyToManyAdapter)
	if !ok {
		return nil, &linkError{http.StatusNotImplemented, "This data source does not support many-to-many relations"}
	}

	return &linkTarget{
		adapter: adapter,
		link:    core.Link{Related: related, Join: relation.Through, OwnerID: id},
		view: linksView{
			Relation: relation,
			Related:  related,
			URL:      adminPath(r.Context()) + "/api/" + resource.Name + "/" + url.PathEscape(idStr) + "/links/" + relation.Name,
			ReadOnly: resource.ReadOnly,
		},
	}, nil
}

func (h *BackOfficeHandler) renderLinks(w http.ResponseWriter, r *http.Request, target *linkTarget) error {
	records, err := target.adapter.Related(r.Context(), target.link)
	if err != nil {
		return fmt.Errorf("Failed to list related records: %w", err)
	}
	view := target.view
	view.Records = linkedRecords(view, records)

	if !view.ReadOnly {
		if view.Options, err = linkOptions(r, target, ""); err != nil {
			return err
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	return linksPanel(view).Render(r.Context(), w)
}

func (h *BackOfficeHandler) renderLinkOptions(w http.ResponseWriter, r *http.Request, target *linkTarget) error {
	view := target.view
	if view.ReadOnly {
		return &linkError{http.StatusForbidden, "Resource is read-only"}
	}
	options, err := linkOptions(r, target, r.URL.Query().Get("q"))
	if err != nil {
		return err
	}
	view.Options = options

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	return linkOptionList(view).Render(r.Context(), w)
}

func (h *BackOfficeHandler) attach(w http.ResponseWriter, r *http.Request, target *linkTarget) error {
	if target.view.ReadOnly {
		return &linkError{http.StatusForbidden, "Resource is read-only"}
	}
	related := target.link.Related
	id, err := related.ParseID(r.PostFormValue("related_id"))
	if err != nil {
		return &linkError{http.StatusBadRequest, "Invalid ID format"}
	}
	// The join table may have no foreign keys to stop a link to nothing
	if _, err := h.bo.GetAdapter().GetByID(r.Context(), related, id); err != nil {
		return &linkError{http.StatusNotFound, related.DisplayName + " not found"}
	}

	if err := target.adapter.Attach(r.Context(), target.link, id); err != nil {
		return fmt.Errorf("Failed to attach: %w", err)
	}
	return h.renderLinks(w, r, target)
}

func (h *BackOfficeHandler) detach(w http.ResponseWriter, r *http.Request, target *linkTarget, relatedID string) error {
	if target.view.ReadOnly {
		return &linkError{http.StatusForbidden, "Resource is read-only"}
	}
	id, err := target.link.Related.ParseID(relatedID)
	if err != nil {
		return &linkError{http.StatusBadRequest, "Invalid ID format"}
	}

	if err := target.adapter.Detach(r.Context(), target.link, id); err != nil {
		return fmt.Errorf("Failed to detach: %w", err)
	}
	return h.renderLinks(w, r, target)
}

// linkOptions searches the display field and the related resource's searchable
// fields, or its ID when it has neither.
func linkOptions(r *http.Request, target *linkTarget, term string) ([]linkedRecord, error) {
	related := target.link.Related
	var fields []string
	// A display field that is not a column cannot be searched
	display, ok := related.ModelType.Elem().FieldByName(target.view.Relation.DisplayField)
	if ok && display.IsExported() && display.Tag.Get("db") != "-" && !core.IsJSONType(display.Type) {
		fields = append(fields, target.view.Relation.DisplayField)
	}
	for _, field := range related.Fields {
		if field.Searchable && field.Type == "string" && !slices.Contains(fields, field.Name) {
			fields = append(fields, field.Name)
		}
	}
	if len(fields) == 0 {
		fields = []string{related.IDField}
	}

	records, err := target.adapter.Attachable(r.Context(), target.link, core.Lookup{Term: term, Fields: fields, Limit: maxLinkOptions})
	if err != nil {
		return nil, fmt.Errorf("Failed to search: %w", err)
	}
	return linkedRecords(target.view, records), nil
}

func linkedRecords(view linksView, items []any) []linkedRecord {
	records := make([]linkedRecord, 0, len(items))
	for _, item := range items {
		id := fmt.Sprint(core.GetFieldValue(item, view.Related.IDField))
		var label string
		if value := core.GetFieldValue(item, view.Relation.DisplayField); value != nil {
			label = fmt.Sprint(value)
		}
		records = append(records, linkedRecord{ID: id, Label: cmp.Or(label, id)})
	}
	return records
}
