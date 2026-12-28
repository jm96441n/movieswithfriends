package web

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// rejectInvalidText responds with a 400 to requests with text that Postgres cannot store, in the query or in a URL-encoded
// form. The forms of the app do not send such text. A route that takes a multipart form must call ParseMultipartForm and
// check its text itself.
func rejectInvalidText(logger *slog.Logger, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Only the first ParseForm reports an error, so keep what it reads to let the handler run into the error itself.
		var read bytes.Buffer
		body := &stickyErrorBody{ReadCloser: r.Body}
		r.Body = readCloser{io.TeeReader(body, &read), body}
		err := r.ParseForm()

		// A form with an error still has the values that could be parsed, and some handlers use them.
		if hasInvalidText(r.Form) {
			// The names of the fields are left out, because clients choose them too.
			logger.WarnContext(r.Context(), "rejected request with invalid text",
				slog.String("method", loggableValue(r.Method)),
				slog.String("path", loggableValue(r.URL.Path)),
			)
			http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			return
		}

		r.Body = body
		if err != nil {
			r.Form, r.PostForm = nil, nil
			r.Body = readCloser{io.MultiReader(&read, body), body}
		}
		next(w, r)
	}
}

type readCloser struct {
	io.Reader
	io.Closer
}

// stickyErrorBody keeps returning the error that ended the body. The body of a server request reports that it was cut short
// only once, and then looks complete.
type stickyErrorBody struct {
	io.ReadCloser
	err error
}

func (b *stickyErrorBody) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}
	n, err := b.ReadCloser.Read(p)
	b.err = err
	return n, err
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
