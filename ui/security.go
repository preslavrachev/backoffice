package ui

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/preslavrachev/backoffice/middleware/auth"
)

// A state-changing request must send the token back in the header or in the
// form field.
const (
	CSRFHeaderName = "X-CSRF-Token"
	CSRFFieldName  = "_csrf"

	csrfCookieName = "backoffice_csrf"
)

type csrfContextKey struct{}

// CSRFToken returns the token of the request being served by Handler, or an
// empty string outside of one.
func CSRFToken(ctx context.Context) string {
	token, _ := ctx.Value(csrfContextKey{}).(string)
	return token
}

// csrfHeaders is the hx-headers value that makes HTMX requests carry the token.
func csrfHeaders(ctx context.Context) string {
	return jsonString(map[string]string{CSRFHeaderName: CSRFToken(ctx)})
}

// requireCSRFToken rejects every request that could change state unless it
// carries the token that was handed out to this browser.
func (h *BackOfficeHandler) requireCSRFToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, err := h.csrfToken(w, r)
		if err != nil {
			h.writeHTTPError(w, "Failed to create CSRF token", http.StatusInternalServerError)
			return
		}

		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			sent := r.Header.Get(CSRFHeaderName)
			if sent == "" {
				sent = r.PostFormValue(CSRFFieldName)
			}
			if subtle.ConstantTimeCompare([]byte(sent), []byte(token)) != 1 {
				h.rejectForgery(w, r)
				return
			}
		}

		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), csrfContextKey{}, token)))
	})
}

// csrfToken derives the token from the session, which another site can neither
// read nor replace. Without a session it falls back to a random token kept in a
// cookie of its own (double-submit).
func (h *BackOfficeHandler) csrfToken(w http.ResponseWriter, r *http.Request) (string, error) {
	authConfig := h.bo.GetAuth()
	if authConfig != nil && authConfig.Enabled {
		if session, err := r.Cookie(auth.SessionCookieName); err == nil && session.Value != "" {
			sum := sha256.Sum256([]byte("backoffice-csrf:" + session.Value))
			return hex.EncodeToString(sum[:]), nil
		}
	}

	if cookie, err := r.Cookie(csrfCookieName); err == nil && cookie.Value != "" {
		return cookie.Value, nil
	}

	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	token := hex.EncodeToString(random)
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil || (authConfig != nil && authConfig.SecureCookies),
		SameSite: http.SameSiteLaxMode,
	})
	return token, nil
}

func (h *BackOfficeHandler) rejectForgery(w http.ResponseWriter, r *http.Request) {
	const message = "Invalid or missing CSRF token. Reload the page and try again."
	if r.Header.Get("HX-Request") == "true" {
		h.writeHTTPErrorWithToast(w, message, http.StatusForbidden, "error")
		return
	}
	h.writeHTTPError(w, message, http.StatusForbidden)
}

// localRedirect returns target when it is a path on this site, and fallback
// otherwise. Browsers read a backslash as a slash and drop tabs and newlines,
// so either could turn a path into another host's address.
func localRedirect(target, fallback string) string {
	if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") ||
		strings.ContainsRune(target, '\\') || strings.ContainsFunc(target, unicode.IsControl) {
		return fallback
	}
	parsed, err := url.Parse(target)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" {
		return fallback
	}
	return target
}

// jsonString encodes a value for use in a header, an attribute or a script.
// Marshalling strings and maps of strings cannot fail, and the encoder escapes
// the characters that would end a script element.
func jsonString(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
