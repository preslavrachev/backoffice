package ui

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/preslavrachev/backoffice/core"
	"github.com/preslavrachev/backoffice/middleware/auth"
)

// Handler returns an HTTP handler for the admin panel
func Handler(bo *core.BackOffice, basePath string) http.Handler {
	// Create a wrapper struct to hold the BackOffice instance and provide the handler methods
	handler := &BackOfficeHandler{bo: bo}
	basePath = strings.TrimRight(basePath, "/")

	mux := http.NewServeMux()

	// Authentication routes (if auth is enabled)
	authConfig := bo.GetAuth()
	if authConfig != nil && authConfig.Enabled {
		mux.HandleFunc(basePath+authConfig.LoginPath, handler.loginHandler)
		mux.HandleFunc(basePath+authConfig.LogoutPath, handler.logoutHandler)
	}

	// HTML routes
	mux.HandleFunc(basePath+"/", handler.indexHandler)
	mux.HandleFunc(basePath+"/api/", handler.apiRouter) // Keep API for HTMX operations
	mux.HandleFunc(basePath+"/pages/", handler.pageHandler)

	// Apply auth middleware outside the CSRF check, so login and logout are covered too
	finalHandler := handler.requireCSRFToken(mux)
	if authConfig != nil {
		authMiddleware := auth.CreateAuthMiddlewareAt(authConfig, basePath)
		finalHandler = authMiddleware(finalHandler)
	}

	return withPanel(bo, basePath, finalHandler)
}

// BackOfficeHandler wraps BackOffice to provide HTTP handler methods
type BackOfficeHandler struct {
	bo *core.BackOffice
}

// indexHandler serves the main index page
func (h *BackOfficeHandler) indexHandler(w http.ResponseWriter, r *http.Request) {
	segments := pathSegments(r, adminPath(r.Context()))
	if len(segments) == 0 {
		// Main admin index
		h.renderIndex(w, r)
		return
	}

	// Parse path segments for resource routing
	resourceName := segments[0]

	resource, exists := h.bo.GetResource(resourceName)
	if !exists {
		http.NotFound(w, r)
		return
	}

	switch len(segments) {
	case 1:
		// /admin/users - resource list
		h.renderResourceList(w, r, resource)
	case 2:
		if segments[1] == "new" {
			// /admin/users/new - create form
			h.renderCreateForm(w, r, resource)
		} else {
			// /admin/users/123 - resource detail
			// Handle DELETE method (via form with _method=DELETE)
			if r.Method == http.MethodPost && r.FormValue("_method") == "DELETE" {
				h.handleDeleteResourceFromDetail(w, r, resource, segments[1])
				return
			}
			h.renderResourceDetail(w, r, resource, segments[1])
		}
	case 3:
		if segments[2] == "edit" {
			// /admin/users/123/edit - edit form
			h.renderEditForm(w, r, resource, segments[1])
		} else {
			http.NotFound(w, r)
		}
	default:
		http.NotFound(w, r)
	}
}

// pathSegments splits what follows the prefix. It splits before unescaping, so
// that an ID may contain a slash.
func pathSegments(r *http.Request, prefix string) []string {
	path := strings.Trim(strings.TrimPrefix(r.URL.EscapedPath(), prefix), "/")
	if path == "" {
		return nil
	}

	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if unescaped, err := url.PathUnescape(segment); err == nil {
			segments[i] = unescaped
		}
	}
	return segments
}

// renderIndex renders the main admin index page
func (h *BackOfficeHandler) renderIndex(w http.ResponseWriter, r *http.Request) {
	// Get resources in registration order and filter visible ones
	var visibleResources []*core.Resource
	for _, resource := range h.bo.GetResources() {
		if !resource.Hidden {
			visibleResources = append(visibleResources, resource)
		}
	}

	indexComponent := Index(visibleResources)

	// Get user from context for auth-aware layout
	user, _ := auth.GetAuthUser(r.Context())
	layoutComponent := LayoutWithAuth(h.bo.GetConfig().Title, indexComponent, user)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := layoutComponent.Render(r.Context(), w); err != nil {
		h.writeHTTPError(w, "Template rendering error", http.StatusInternalServerError)
	}
}

// renderResourceList renders the resource list page
func (h *BackOfficeHandler) renderResourceList(w http.ResponseWriter, r *http.Request, resource *core.Resource) {
	// Handle POST for create operations
	if r.Method == http.MethodPost {
		h.handleCreateResource(w, r, resource)
		return
	}

	// Parse query from request parameters
	query := parseQueryFromRequest(r, resource)

	// Check if this is a "load more" request (HTMX partial response)
	isLoadMore := r.URL.Query().Get("load_more") == "true"

	// Execute query using the new Find method
	result, err := h.bo.GetAdapter().Find(r.Context(), resource, query)
	if err != nil {
		h.writeHTTPError(w, fmt.Sprintf("Failed to get items: %v", err), http.StatusInternalServerError)
		return
	}

	if isLoadMore {
		// Return only the additional rows for HTMX append
		h.renderLoadMoreRows(w, r, resource, result)
		return
	}

	// Create context with sort information for templates
	ctx := r.Context()
	if primarySort := query.GetPrimarySort(); primarySort != nil {
		ctx = context.WithValue(ctx, "currentSortField", primarySort.Field)
		ctx = context.WithValue(ctx, "currentSortDirection", string(primarySort.Direction))
	}

	// Generate Load More URL if needed
	var loadMoreURL string
	if result.HasMore {
		nextQuery := result.Query.NextPage()
		loadMoreURL = newAdminURL(adminPath(r.Context()), resource.Name).
			PreserveFromRequest(r).
			WithPagination(nextQuery.Pagination.Offset, nextQuery.Pagination.Limit).
			WithLoadMore().
			String()
	}

	// Render full list page
	listComponent := List(resource, result.Items, int(result.TotalCount), loadMoreURL)

	// Get user from context for auth-aware layout
	user, _ := auth.GetAuthUser(ctx)
	layoutComponent := LayoutWithAuth(resource.PluralName, listComponent, user)

	// Check for success messages
	if successType := r.URL.Query().Get("success"); successType == "delete" {
		if resourceName := r.URL.Query().Get("resource"); resourceName != "" {
			setToast(w, resourceName+" deleted successfully", "success")
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := layoutComponent.Render(ctx, w); err != nil {
		h.writeHTTPError(w, "Template rendering error", http.StatusInternalServerError)
	}
}

// renderResourceDetail renders the resource detail page
func (h *BackOfficeHandler) renderResourceDetail(w http.ResponseWriter, r *http.Request, resource *core.Resource, idStr string) {
	id, err := resource.ParseID(idStr)
	if err != nil {
		h.writeHTTPError(w, "Invalid ID format", http.StatusBadRequest)
		return
	}

	item, err := h.bo.GetAdapter().GetByID(r.Context(), resource, id)
	if err != nil {
		h.writeHTTPError(w, fmt.Sprintf("Failed to get item: %v", err), http.StatusNotFound)
		return
	}

	detailComponent := Detail(resource, item)
	layoutComponent := Layout(resource.DisplayName+" Detail", detailComponent)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := layoutComponent.Render(r.Context(), w); err != nil {
		h.writeHTTPError(w, "Template rendering error", http.StatusInternalServerError)
	}
}

// renderCreateForm renders the create form page
func (h *BackOfficeHandler) renderCreateForm(w http.ResponseWriter, r *http.Request, resource *core.Resource) {
	if !resource.CanCreate() {
		h.writeHTTPError(w, "Creating is not allowed", http.StatusForbidden)
		return
	}

	h.renderForm(w, r, resource, newFormState(resource, nil), http.StatusOK)
}

// renderEditForm renders the edit form page
func (h *BackOfficeHandler) renderEditForm(w http.ResponseWriter, r *http.Request, resource *core.Resource, idStr string) {
	if !resource.CanUpdate() {
		h.writeHTTPError(w, "Resource is read-only", http.StatusForbidden)
		return
	}

	// Handle PUT for update operations
	if r.Method == http.MethodPost {
		method := r.FormValue("_method")
		if method == "PUT" {
			h.handleUpdateResource(w, r, resource, idStr)
			return
		}
	}

	id, err := resource.ParseID(idStr)
	if err != nil {
		h.writeHTTPError(w, "Invalid ID format", http.StatusBadRequest)
		return
	}

	item, err := h.bo.GetAdapter().GetByID(r.Context(), resource, id)
	if err != nil {
		h.writeHTTPError(w, fmt.Sprintf("Failed to get item: %v", err), http.StatusNotFound)
		return
	}

	h.renderForm(w, r, resource, newFormState(resource, item), http.StatusOK)
}

func (h *BackOfficeHandler) renderForm(w http.ResponseWriter, r *http.Request, resource *core.Resource, state formState, status int) {
	title := "Create " + resource.DisplayName
	if state.IsEdit() {
		title = "Edit " + resource.DisplayName
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := Layout(title, formPage(resource, state)).Render(r.Context(), w); err != nil {
		h.writeHTTPError(w, "Template rendering error", http.StatusInternalServerError)
	}
}

// handleCreateResource handles POST requests for creating resources
func (h *BackOfficeHandler) handleCreateResource(w http.ResponseWriter, r *http.Request, resource *core.Resource) {
	if !resource.CanCreate() {
		h.writeHTTPError(w, "Creating is not allowed", http.StatusForbidden)
		return
	}

	// Parse form data
	if err := r.ParseForm(); err != nil {
		h.writeHTTPError(w, "Invalid form data", http.StatusBadRequest)
		return
	}

	if _, state := h.createRecord(r, resource); !state.valid() {
		h.renderForm(w, r, resource, state, http.StatusUnprocessableEntity)
		return
	}

	// Redirect to list view
	http.Redirect(w, r, adminPath(r.Context())+"/"+resource.Name, http.StatusSeeOther)
}

// handleUpdateResource handles PUT requests for updating resources
func (h *BackOfficeHandler) handleUpdateResource(w http.ResponseWriter, r *http.Request, resource *core.Resource, idStr string) {
	if !resource.CanUpdate() {
		h.writeHTTPError(w, "Resource is read-only", http.StatusForbidden)
		return
	}

	id, err := resource.ParseID(idStr)
	if err != nil {
		h.writeHTTPError(w, "Invalid ID format", http.StatusBadRequest)
		return
	}

	// Parse form data
	if err := r.ParseForm(); err != nil {
		h.writeHTTPError(w, "Invalid form data", http.StatusBadRequest)
		return
	}

	stored, err := h.bo.GetAdapter().GetByID(r.Context(), resource, id)
	if err != nil {
		h.writeHTTPError(w, fmt.Sprintf("Failed to get item: %v", err), http.StatusNotFound)
		return
	}

	if state := h.updateRecord(r, resource, id, url.PathEscape(idStr), stored); !state.valid() {
		h.renderForm(w, r, resource, state, http.StatusUnprocessableEntity)
		return
	}

	// Redirect to detail view
	http.Redirect(w, r, adminPath(r.Context())+"/"+resource.Name+"/"+url.PathEscape(idStr), http.StatusSeeOther)
}

// createRecord saves the submitted form as a new record. The returned state
// says what was wrong when it could not.
func (h *BackOfficeHandler) createRecord(r *http.Request, resource *core.Resource) (any, formState) {
	item, _, state := readForm(r, resource, "", nil)
	if !state.valid() {
		return item, state
	}

	adapter := h.bo.GetAdapter()
	err := resource.AssignID(item)
	if err == nil && resource.BeforeSave != nil {
		if hookErr := resource.BeforeSave(r.Context(), item, true); hookErr != nil {
			state.Error = hookErr.Error()
			return item, state
		}
	}
	if err == nil {
		err = adapter.ValidateData(resource, item)
	}
	if err == nil {
		err = adapter.Create(r.Context(), resource, item)
	}
	if err != nil {
		state.Error = fmt.Sprintf("Failed to create item: %v", err)
	}
	return item, state
}

// updateRecord writes the submitted form to the record, which is stored as it
// is now. Adapters that cannot
// write named fields fall back to Update, which skips zero values.
func (h *BackOfficeHandler) updateRecord(r *http.Request, resource *core.Resource, id any, recordID string, stored any) formState {
	item, fields, state := readForm(r, resource, recordID, stored)
	if !state.valid() {
		return state
	}

	var err error
	if resource.BeforeSave != nil {
		if item, fields, err = h.beforeUpdate(r, resource, id, recordID); err != nil {
			state.Error = err.Error()
			return state
		}
	}
	if updater, ok := h.bo.GetAdapter().(core.FieldUpdater); ok {
		err = updater.UpdateFields(r.Context(), resource, id, item, fields)
	} else {
		err = h.bo.GetAdapter().Update(r.Context(), resource, id, item)
	}
	if err != nil {
		state.Error = fmt.Sprintf("Failed to update item: %v", err)
	}
	return state
}

// apiRouter routes API requests (for HTMX operations)
func (h *BackOfficeHandler) apiRouter(w http.ResponseWriter, r *http.Request) {
	segments := pathSegments(r, adminPath(r.Context())+"/api/")

	if len(segments) < 1 || segments[0] == "" {
		h.writeHTTPError(w, "Invalid API path", http.StatusBadRequest)
		return
	}

	resourceName := segments[0]
	resource, exists := h.bo.GetResource(resourceName)
	if !exists {
		h.writeHTTPError(w, fmt.Sprintf("Resource '%s' not found", resourceName), http.StatusNotFound)
		return
	}

	switch len(segments) {
	case 1:
		if r.Method == http.MethodPost {
			// POST /api/users - handle create
			h.handleCreateResourceAPI(w, r, resource)
		} else {
			h.writeHTTPError(w, "Invalid API operation", http.StatusMethodNotAllowed)
		}
	case 2:
		if segments[1] == "new" && r.Method == http.MethodGet {
			// GET /api/users/new - return create form side pane
			h.renderCreateSidePane(w, r, resource)
		} else if r.Method == http.MethodDelete {
			// DELETE /api/users/123
			h.handleDeleteResource(w, r, resource, segments[1])
		} else if r.Method == http.MethodPost {
			// POST /api/users/123 - handle update
			h.handleUpdateResourceAPI(w, r, resource, segments[1])
		} else {
			h.writeHTTPError(w, "Invalid API operation", http.StatusMethodNotAllowed)
		}
	case 3:
		if segments[2] == "edit" && r.Method == http.MethodGet {
			// GET /api/users/123/edit - return edit form side pane
			h.renderEditSidePane(w, r, resource, segments[1])
		} else if segments[2] == "action" && r.Method == http.MethodGet {
			// GET /api/users/123/action?action_id=x - form of an action with input
			h.renderActionForm(w, r, resource, segments[1])
		} else if segments[2] == "action" && r.Method == http.MethodPost {
			// POST /api/users/123/action - execute custom action
			h.handleCustomAction(w, r, resource, segments[1])
		} else {
			h.writeHTTPError(w, "Invalid API operation", http.StatusMethodNotAllowed)
		}
	case 4:
		if segments[2] == "links" {
			h.handleLinks(w, r, resource, segments[1], segments[3], nil)
		} else if segments[2] == "related" && r.Method == http.MethodGet {
			// GET /api/Category/123/related/Children - return related items modal
			h.handleRelatedItemsModal(w, r, resource, segments[1], segments[3])
		} else {
			h.writeHTTPError(w, "Invalid API operation", http.StatusMethodNotAllowed)
		}
	case 5:
		if segments[2] == "links" {
			h.handleLinks(w, r, resource, segments[1], segments[3], segments[4:])
		} else {
			h.writeHTTPError(w, "Invalid API path", http.StatusBadRequest)
		}
	default:
		h.writeHTTPError(w, "Invalid API path", http.StatusBadRequest)
	}
}

// handleDeleteResource handles DELETE requests
func (h *BackOfficeHandler) handleDeleteResource(w http.ResponseWriter, r *http.Request, resource *core.Resource, idStr string) {
	if !resource.CanDelete() {
		h.writeHTTPErrorWithToast(w, "Deleting is not allowed", http.StatusForbidden, "error")
		return
	}

	id, err := resource.ParseID(idStr)
	if err != nil {
		h.writeHTTPErrorWithToast(w, "Invalid ID format", http.StatusBadRequest, "error")
		return
	}

	// First check if the resource exists
	_, err = h.bo.GetAdapter().GetByID(r.Context(), resource, id)
	if err != nil {
		h.writeHTTPErrorWithToast(w, fmt.Sprintf("%s not found", resource.DisplayName), http.StatusNotFound, "error")
		return
	}

	// Perform the deletion
	if err := h.bo.GetAdapter().Delete(r.Context(), resource, id); err != nil {
		h.writeHTTPErrorWithToast(w, fmt.Sprintf("Failed to delete %s: %v", resource.DisplayName, err), http.StatusInternalServerError, "error")
		return
	}

	// Return success response with toast notification
	setToast(w, resource.DisplayName+" deleted successfully", "success")
	w.WriteHeader(http.StatusOK)
}

// writeHTTPError writes an HTTP error response
func (h *BackOfficeHandler) writeHTTPError(w http.ResponseWriter, message string, statusCode int) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(statusCode)
	fmt.Fprintf(w, "<html><body><h1>Error %d</h1><p>%s</p></body></html>", statusCode, html.EscapeString(message))
}

// writeHTTPErrorWithToast writes an HTTP error response with toast notification
func (h *BackOfficeHandler) writeHTTPErrorWithToast(w http.ResponseWriter, message string, statusCode int, toastType string) {
	setToast(w, message, toastType)
	w.WriteHeader(statusCode)
}

// setToast asks the page to show a notification once HTMX gets the response.
func setToast(w http.ResponseWriter, message, toastType string) {
	w.Header().Set("HX-Trigger", jsonString(map[string]any{
		"showToast": map[string]string{"message": message, "type": toastType},
	}))
}

// writeSavedScript closes the side pane after a create or update, then reloads
// the page with the saved record highlighted.
func writeSavedScript(w http.ResponseWriter, resource *core.Resource, id, action string) {
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, `<script>
		console.log('✅ DEBUG: Save successful, closing side pane and reloading');
		// Close side pane
		const sidePane = document.getElementById('sidepane-overlay');
		if (sidePane) {
			const alpineData = Alpine.$data(sidePane.querySelector('[x-data]'));
			if (alpineData) {
				alpineData.show = false;
				setTimeout(() => sidePane.remove(), 300);
			}
		}
		// Show toast
		showToast(%s, 'success');
		// Store the ID to highlight after reload
		sessionStorage.setItem('highlightItemId', %s);
		sessionStorage.setItem('highlightAction', %s);
		// Reload page after short delay
		setTimeout(() => {
			console.log('🔄 Reloading page...');
			window.location.reload();
		}, 500);
	</script>`, jsonString(resource.DisplayName+" "+action+" successfully"), jsonString(id), jsonString(action))
}

// handleDeleteResourceFromDetail handles DELETE requests from the detail view
func (h *BackOfficeHandler) handleDeleteResourceFromDetail(w http.ResponseWriter, r *http.Request, resource *core.Resource, idStr string) {
	if !resource.CanDelete() {
		h.writeHTTPError(w, "Deleting is not allowed", http.StatusForbidden)
		return
	}

	id, err := resource.ParseID(idStr)
	if err != nil {
		h.writeHTTPError(w, "Invalid ID format", http.StatusBadRequest)
		return
	}

	// First check if the resource exists
	_, err = h.bo.GetAdapter().GetByID(r.Context(), resource, id)
	if err != nil {
		h.writeHTTPError(w, fmt.Sprintf("%s not found", resource.DisplayName), http.StatusNotFound)
		return
	}

	// Perform the deletion
	if err := h.bo.GetAdapter().Delete(r.Context(), resource, id); err != nil {
		h.writeHTTPError(w, fmt.Sprintf("Failed to delete %s: %v", resource.DisplayName, err), http.StatusInternalServerError)
		return
	}

	// Redirect to list view with success message
	http.Redirect(w, r, adminPath(r.Context())+"/"+resource.Name+"?success=delete&resource="+resource.DisplayName, http.StatusSeeOther)
}

// newInstance creates a new instance of the given type
func newInstance(t reflect.Type) interface{} {
	if t.Kind() == reflect.Ptr {
		return reflect.New(t.Elem()).Interface()
	}
	return reflect.New(t).Interface()
}

// renderCreateSidePane renders the create form in a side pane
func (h *BackOfficeHandler) renderCreateSidePane(w http.ResponseWriter, r *http.Request, resource *core.Resource) {
	if !resource.CanCreate() {
		h.writeHTTPErrorWithToast(w, "Creating is not allowed", http.StatusForbidden, "error")
		return
	}

	h.renderSidePane(w, r, resource, newFormState(resource, nil))
}

// renderEditSidePane renders the edit form in a side pane
func (h *BackOfficeHandler) renderEditSidePane(w http.ResponseWriter, r *http.Request, resource *core.Resource, idStr string) {
	if !resource.CanUpdate() {
		h.writeHTTPErrorWithToast(w, "Resource is read-only", http.StatusForbidden, "error")
		return
	}

	id, err := resource.ParseID(idStr)
	if err != nil {
		h.writeHTTPError(w, "Invalid ID format", http.StatusBadRequest)
		return
	}

	item, err := h.bo.GetAdapter().GetByID(r.Context(), resource, id)
	if err != nil {
		h.writeHTTPError(w, fmt.Sprintf("Failed to get item: %v", err), http.StatusNotFound)
		return
	}

	h.renderSidePane(w, r, resource, newFormState(resource, item))
}

// renderSidePane answers with status 200 even when the form holds errors,
// because HTMX only swaps successful responses into the page.
func (h *BackOfficeHandler) renderSidePane(w http.ResponseWriter, r *http.Request, resource *core.Resource, state formState) {
	title := "Create " + resource.DisplayName
	if state.IsEdit() {
		title = "Edit " + resource.DisplayName
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := SidePane(title, sidePaneForm(resource, state)).Render(r.Context(), w); err != nil {
		h.writeHTTPError(w, "Template rendering error", http.StatusInternalServerError)
	}
}

// handleCreateResourceAPI handles API POST requests for creating resources with HTMX response
func (h *BackOfficeHandler) handleCreateResourceAPI(w http.ResponseWriter, r *http.Request, resource *core.Resource) {
	if !resource.CanCreate() {
		h.writeHTTPErrorWithToast(w, "Creating is not allowed", http.StatusForbidden, "error")
		return
	}

	// Parse form data
	if err := r.ParseForm(); err != nil {
		h.writeHTTPErrorWithToast(w, "Invalid form data", http.StatusBadRequest, "error")
		return
	}

	item, state := h.createRecord(r, resource)
	if !state.valid() {
		h.renderSidePane(w, r, resource, state)
		return
	}

	writeSavedScript(w, resource, recordID(resource, item), "created")
}

// handleUpdateResourceAPI handles API PUT/POST requests for updating resources with HTMX response
func (h *BackOfficeHandler) handleUpdateResourceAPI(w http.ResponseWriter, r *http.Request, resource *core.Resource, idStr string) {
	if !resource.CanUpdate() {
		h.writeHTTPErrorWithToast(w, "Resource is read-only", http.StatusForbidden, "error")
		return
	}

	id, err := resource.ParseID(idStr)
	if err != nil {
		h.writeHTTPErrorWithToast(w, "Invalid ID format", http.StatusBadRequest, "error")
		return
	}

	// Parse form data
	if err := r.ParseForm(); err != nil {
		h.writeHTTPErrorWithToast(w, "Invalid form data", http.StatusBadRequest, "error")
		return
	}

	stored, err := h.bo.GetAdapter().GetByID(r.Context(), resource, id)
	if err != nil {
		h.writeHTTPErrorWithToast(w, fmt.Sprintf("Failed to get item: %v", err), http.StatusNotFound, "error")
		return
	}

	if state := h.updateRecord(r, resource, id, url.PathEscape(idStr), stored); !state.valid() {
		h.renderSidePane(w, r, resource, state)
		return
	}

	writeSavedScript(w, resource, url.PathEscape(idStr), "updated")
}

// handleRelatedItemsModal handles requests for showing related items in a modal
func (h *BackOfficeHandler) handleRelatedItemsModal(w http.ResponseWriter, r *http.Request, resource *core.Resource, idStr, fieldName string) {
	id, err := resource.ParseID(idStr)
	if err != nil {
		h.writeHTTPError(w, "Invalid ID format", http.StatusBadRequest)
		return
	}

	// Get the parent item with preloaded relationships
	item, err := h.bo.GetAdapter().GetByID(r.Context(), resource, id)
	if err != nil {
		h.writeHTTPError(w, fmt.Sprintf("Failed to get item: %v", err), http.StatusNotFound)
		return
	}

	// Extract the related items from the specified field
	relatedItems := core.GetFieldValue(item, fieldName)
	if relatedItems == nil {
		relatedItems = []interface{}{}
	}

	// Convert to slice of interfaces
	var items []interface{}
	reflectVal := reflect.ValueOf(relatedItems)
	if reflectVal.Kind() == reflect.Slice || reflectVal.Kind() == reflect.Array {
		for i := 0; i < reflectVal.Len(); i++ {
			items = append(items, reflectVal.Index(i).Interface())
		}
	}

	// Determine the related resource (for proper display and actions)
	var relatedResource *core.Resource
	if fieldName == "Children" {
		// Children are of the same type as parent
		relatedResource = resource
	} else {
		// Try to find the related resource by field name
		for _, res := range h.bo.GetResources() {
			// Match field name with resource name (e.g., "Products" -> "Product")
			if fieldName == res.PluralName || fieldName == res.Name+"s" {
				relatedResource = res
				break
			}
		}
	}

	// Generate modal title
	title := fmt.Sprintf("%s for %s", fieldName, core.GetFieldValue(item, getDisplayFieldName(resource)))

	// Render modal
	modalComponent := RelatedItemsModal(title, items, relatedResource, fieldName)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := modalComponent.Render(r.Context(), w); err != nil {
		h.writeHTTPError(w, "Template rendering error", http.StatusInternalServerError)
	}
}

// Helper function to get the best display field name for a resource
func getDisplayFieldName(resource *core.Resource) string {
	// Try common display field names in order of preference
	possibleFields := []string{"Name", "Title", "DisplayName"}

	for _, fieldName := range possibleFields {
		for _, field := range resource.Fields {
			if field.Name == fieldName {
				return fieldName
			}
		}
	}

	// Fallback to ID field
	return resource.IDField
}

// loginHandler handles login requests
func (h *BackOfficeHandler) loginHandler(w http.ResponseWriter, r *http.Request) {
	authConfig := h.bo.GetAuth()
	if authConfig == nil || !authConfig.Enabled {
		http.NotFound(w, r)
		return
	}

	if r.Method == http.MethodGet {
		// Show login form
		h.renderLoginForm(w, r)
		return
	}

	if r.Method == http.MethodPost {
		// Process login
		if err := r.ParseForm(); err != nil {
			h.writeHTTPError(w, "Invalid form data", http.StatusBadRequest)
			return
		}

		username := r.FormValue("username")
		password := r.FormValue("password")

		// Authenticate user
		user, err := authConfig.Authenticator(r.Context(), username, password)
		if err != nil {
			slog.Warn("login failed", "username", username, "reason", err)
			// Login failed - show form with error
			h.renderLoginFormWithError(w, r, "Invalid username or password")
			return
		}

		// Create session
		sessionID, err := authConfig.SessionStore.CreateSession(r.Context(), user)
		if err != nil {
			slog.Error("creating session", "username", user.Username, "reason", err)
			h.writeHTTPError(w, "Failed to create session", http.StatusInternalServerError)
			return
		}

		// Set session cookie
		cookie := auth.CreateSessionCookie(sessionID)
		cookie.Secure = authConfig.SecureCookies
		http.SetCookie(w, cookie)

		// Redirect to original page or admin home
		redirectURL := localRedirect(r.FormValue("return"), panelRedirect(r.Context(), authConfig.LoginRedirect))
		http.Redirect(w, r, redirectURL, http.StatusSeeOther)
		return
	}

	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
}

// logoutHandler handles logout requests
func (h *BackOfficeHandler) logoutHandler(w http.ResponseWriter, r *http.Request) {
	authConfig := h.bo.GetAuth()
	if authConfig == nil || !authConfig.Enabled {
		http.NotFound(w, r)
		return
	}

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Get current session to delete it
	if cookie, err := r.Cookie(auth.SessionCookieName); err == nil {
		authConfig.SessionStore.DeleteSession(r.Context(), cookie.Value)
	}

	// Delete session cookie
	http.SetCookie(w, auth.DeleteSessionCookie())

	// Redirect to logout page
	http.Redirect(w, r, panelRedirect(r.Context(), authConfig.LogoutRedirect), http.StatusSeeOther)
}

// renderLoginForm renders the login form
func (h *BackOfficeHandler) renderLoginForm(w http.ResponseWriter, r *http.Request) {
	h.renderLoginFormWithError(w, r, "")
}

// renderLoginFormWithError renders the login form with an error message
func (h *BackOfficeHandler) renderLoginFormWithError(w http.ResponseWriter, r *http.Request, errorMsg string) {
	returnURL := r.URL.Query().Get("return")

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := LoginPage(h.bo.GetConfig().Title, errorMsg, returnURL).Render(r.Context(), w); err != nil {
		h.writeHTTPError(w, "Template rendering error", http.StatusInternalServerError)
	}
}

// parseQueryFromRequest parses HTTP request parameters into a Query struct
func parseQueryFromRequest(r *http.Request, resource *core.Resource) *core.Query {
	query := core.NewQuery()

	// Parse filters (exclude UI and pagination parameters)
	filters := make(map[string]any)
	for key, values := range r.URL.Query() {
		if len(values) > 0 && !isReservedParam(key) {
			filters[key] = values[0]
		}
	}
	query.WithFilters(filters)

	// Parse sorting
	if sortBy := r.URL.Query().Get("sort"); sortBy != "" {
		direction := core.SortAsc // default
		if sortDir := r.URL.Query().Get("direction"); sortDir == "desc" {
			direction = core.SortDesc
		}
		query.WithSort(sortBy, direction)
	}

	// Parse pagination
	limit := core.DefaultPageSize
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if parsedLimit, err := strconv.Atoi(limitStr); err == nil {
			limit = parsedLimit
		}
	}

	offset := 0
	if offsetStr := r.URL.Query().Get("offset"); offsetStr != "" {
		if parsedOffset, err := strconv.Atoi(offsetStr); err == nil {
			offset = parsedOffset
		}
	}

	query.WithPagination(limit, offset)

	return query
}

// isReservedParam checks if a parameter is reserved for UI functionality
func isReservedParam(param string) bool {
	reserved := []string{
		"limit", "offset", "sort", "direction",
		"success", "resource", "page", "load_more",
	}

	for _, r := range reserved {
		if param == r {
			return true
		}
	}
	return false
}

// handleCustomAction handles execution of custom actions
func (h *BackOfficeHandler) handleCustomAction(w http.ResponseWriter, r *http.Request, resource *core.Resource, idStr string) {
	// Parse form to get action ID
	if err := r.ParseForm(); err != nil {
		h.writeHTTPErrorWithToast(w, "Invalid form data", http.StatusBadRequest, "error")
		return
	}

	actionID := r.FormValue("action_id")
	if actionID == "" {
		h.writeHTTPErrorWithToast(w, "Action ID is required", http.StatusBadRequest, "error")
		return
	}

	// Find the action
	var action *core.CustomAction
	for i := range resource.Actions {
		if resource.Actions[i].ID == actionID {
			action = &resource.Actions[i]
			break
		}
	}

	if action == nil {
		h.writeHTTPErrorWithToast(w, "Action not found", http.StatusNotFound, "error")
		return
	}

	// Parse ID
	id, err := resource.ParseID(idStr)
	if err != nil {
		h.writeHTTPErrorWithToast(w, "Invalid ID format", http.StatusBadRequest, "error")
		return
	}

	if action.Input != nil {
		h.runInputAction(w, r, resource, *action, id, idStr)
		return
	}

	// Execute the action
	if err := action.Handler(r.Context(), id); err != nil {
		h.writeHTTPErrorWithToast(w, fmt.Sprintf("Action failed: %v", err), http.StatusInternalServerError, "error")
		return
	}

	// Success - send toast notification
	setToast(w, action.Title+" completed successfully", "success")
	w.WriteHeader(http.StatusOK)
}

// renderLoadMoreRows renders additional rows for HTMX "Load More" functionality
func (h *BackOfficeHandler) renderLoadMoreRows(w http.ResponseWriter, r *http.Request, resource *core.Resource, result *core.Result) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	// Render only the additional rows
	for _, item := range result.Items {
		rowComponent := ListRow(resource, item)
		if err := rowComponent.Render(r.Context(), w); err != nil {
			h.writeHTTPError(w, "Template rendering error", http.StatusInternalServerError)
			return
		}
	}

	// If there are more results, include a new "Load More" button
	if result.HasMore {
		nextQuery := result.Query.NextPage()
		// Use AdminURLBuilder to construct URL, preserving all user parameters
		loadMoreURL := newAdminURL(adminPath(r.Context()), resource.Name).
			PreserveFromRequest(r).
			WithPagination(nextQuery.Pagination.Offset, nextQuery.Pagination.Limit).
			WithLoadMore().
			String()

		fmt.Fprintf(w, `
		<tr id="load-more-row">
			<td colspan="%d" class="px-6 py-4 text-center">
				<button hx-get="%s" 
				        hx-target="#load-more-row" 
				        hx-swap="outerHTML"
				        class="bg-blue-600 text-white px-4 py-2 rounded hover:bg-blue-700 transition-colors">
					Load More (%d more available)
				</button>
			</td>
		</tr>`, len(resource.Fields)+1, html.EscapeString(loadMoreURL), result.TotalCount-int64(result.Query.Pagination.Offset+len(result.Items)))
	}
}
