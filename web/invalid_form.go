package web

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// maxFormBytes is the limit that ParseForm has by default. Setting it here gives the error a type.
const maxFormBytes = 10 << 20

// rejectInvalidForm parses the query and the URL-encoded form for the handlers, which can read them without handling errors.
// It rejects requests that cannot be parsed, are too large, or have text that Postgres cannot store. The forms of the app do
// not send such requests. A route that takes a multipart form must call ParseMultipartForm and check its text itself.
// The size limit also applies to bodies that the handler reads itself.
func rejectInvalidForm(logger *slog.Logger, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
		err := r.ParseForm()

		reject := func(status int, msg string) {
			// The names of the fields are left out, because clients choose them too. So is the parse error, because it quotes
			// the input, which can be a password.
			logger.WarnContext(r.Context(), msg,
				slog.String("method", loggableValue(r.Method)),
				slog.String("path", loggableValue(r.URL.Path)),
			)
			http.Error(w, http.StatusText(status), status)
		}

		// A form with an error still has the values that could be parsed.
		if hasInvalidText(r.Form) {
			reject(http.StatusBadRequest, "rejected request with invalid text")
			return
		}

		// Links from other sites can have a malformed query, so pages still load with the values that could be parsed.
		if err == nil || r.Method == http.MethodGet || r.Method == http.MethodHead {
			next(w, r)
			return
		}

		var tooLarge *http.MaxBytesError
		switch {
		case r.Context().Err() != nil:
			// The connection ended or timed out while the form was read. The status is mostly for telemetry.
			http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		case errors.As(err, &tooLarge):
			reject(http.StatusRequestEntityTooLarge, "rejected request with too large form")
		default:
			reject(http.StatusBadRequest, "rejected request with unreadable form")
		}
	}
}

// hasInvalidText reports whether a value contains a NUL byte or invalid UTF-8. It skips passwords, because they are hashed
// instead of stored, and existing ones may contain any bytes.
func hasInvalidText(form url.Values) bool {
	for name, values := range form {
		if strings.HasSuffix(strings.ToLower(name), "password") {
			continue
		}
		for _, value := range values {
			if strings.ContainsRune(value, 0) || !utf8.ValidString(value) {
				return true
			}
		}
	}
	return false
}
