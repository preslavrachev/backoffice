package ui

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"

	"github.com/preslavrachev/backoffice/core"
)

// actionForm is the side pane of an action that asks for input.
type actionForm struct {
	Action core.CustomAction
	URL    string
	Fields []core.FieldInfo
	State  formState
}

func findAction(resource *core.Resource, id string) (core.CustomAction, bool) {
	index := slices.IndexFunc(resource.Actions, func(action core.CustomAction) bool { return action.ID == id })
	if index < 0 {
		return core.CustomAction{}, false
	}
	return resource.Actions[index], true
}

// newActionForm prepares an empty form for the record's action.
func newActionForm(r *http.Request, resource *core.Resource, action core.CustomAction, idStr string) (actionForm, error) {
	fields, err := action.Input.Fields()
	return actionForm{
		Action: action,
		URL:    adminPath(r.Context()) + "/api/" + resource.Name + "/" + url.PathEscape(idStr) + "/action",
		Fields: fields,
		State:  formState{Values: map[string]string{}, Errors: map[string]string{}},
	}, err
}

// renderActionForm serves the empty form of an action that asks for input.
func (h *BackOfficeHandler) renderActionForm(w http.ResponseWriter, r *http.Request, resource *core.Resource, idStr string) {
	action, ok := findAction(resource, r.URL.Query().Get("action_id"))
	if !ok || action.Input == nil {
		h.writeHTTPErrorWithToast(w, "Action not found", http.StatusNotFound, "error")
		return
	}
	if _, err := resource.ParseID(idStr); err != nil {
		h.writeHTTPErrorWithToast(w, "Invalid ID format", http.StatusBadRequest, "error")
		return
	}

	form, err := newActionForm(r, resource, action, idStr)
	if err != nil {
		h.writeHTTPErrorWithToast(w, err.Error(), http.StatusInternalServerError, "error")
		return
	}
	h.renderActionPane(w, r, form)
}

func (h *BackOfficeHandler) renderActionPane(w http.ResponseWriter, r *http.Request, form actionForm) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := SidePane(form.Action.Title, actionInputForm(form)).Render(r.Context(), w); err != nil {
		h.writeHTTPError(w, "Template rendering error", http.StatusInternalServerError)
	}
}

// runInputAction reads the submitted input and runs the action with it. A
// successful response is empty, which closes the side pane.
func (h *BackOfficeHandler) runInputAction(w http.ResponseWriter, r *http.Request, resource *core.Resource, action core.CustomAction, id any, idStr string) {
	form, err := newActionForm(r, resource, action, idStr)
	if err != nil {
		h.writeHTTPErrorWithToast(w, err.Error(), http.StatusInternalServerError, "error")
		return
	}

	input := readActionInput(r, &form)
	if !form.State.valid() {
		h.renderActionPane(w, r, form)
		return
	}

	if err := action.Input.Run(r.Context(), id, input); err != nil {
		h.writeHTTPErrorWithToast(w, fmt.Sprintf("Action failed: %v", err), http.StatusInternalServerError, "error")
		return
	}

	setToast(w, action.Title+" completed successfully", "success")
	w.WriteHeader(http.StatusOK)
}

// readActionInput fills a new input struct from the form, noting what is wrong
// with it, and returns a pointer to it.
func readActionInput(r *http.Request, form *actionForm) any {
	input := reflect.New(form.Action.Input.Type)
	for _, field := range form.Fields {
		submitted := r.PostForm[field.Name]
		if len(submitted) == 0 {
			continue
		}
		form.State.Values[field.Name] = submitted[0]

		err := parseFieldValue(input.Elem().FieldByName(field.Name), submitted[0], field.IsJSON)
		if err != nil && !errors.Is(err, errNotEditable) {
			form.State.Errors[field.Name] = err.Error()
		}
	}

	// The pointer has the methods of both kinds of receiver
	if validator, ok := input.Interface().(interface{ Validate() error }); ok && form.State.valid() {
		if err := validator.Validate(); err != nil {
			form.State.Error = err.Error()
		}
	}
	return input.Interface()
}
