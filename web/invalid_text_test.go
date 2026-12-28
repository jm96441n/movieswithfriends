package web_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

// formRoutes record the form that reaches the handler, and the error from parsing it.
type formRoutes struct {
	form url.Values
	err  error
}

func (f *formRoutes) RegisterRoutes() []web.Route {
	return []web.Route{{Path: "/form", Handler: func(_ http.ResponseWriter, r *http.Request) {
		f.err = r.ParseForm()
		f.form = r.Form
	}}}
}

func TestRoutes_RejectsInvalidText(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		query, body string
		want        int
	}{
		"NUL in the body":                         {body: "a=ok&b=x%00", want: http.StatusBadRequest},
		"invalid UTF-8 in the body":               {body: "b=x%ff", want: http.StatusBadRequest},
		"raw invalid UTF-8 in the body":           {body: "b=x\xff", want: http.StatusBadRequest},
		"surrogate in the body":                   {body: "b=%ed%a0%80", want: http.StatusBadRequest},
		"second value of a field":                 {body: "b=ok&b=%00", want: http.StatusBadRequest},
		"query":                                   {query: "b=%00", want: http.StatusBadRequest},
		"query and body have the same field":      {query: "b=%00", body: "b=ok", want: http.StatusBadRequest},
		"body with another value that is invalid": {body: "b=%00&c=%zz", want: http.StatusBadRequest},
		"passwords": {
			body: "password=%00&currentPassword=%ff&newPassword=%00&confirmPassword=%ff", want: http.StatusOK,
		},
		"valid Unicode":                 {query: "a=%F0%9F%8E%AC", body: "b=e%CC%81+%D7%A9%D7%9C%EF%BF%BD", want: http.StatusOK},
		"other control characters":      {body: "b=%01%0A", want: http.StatusOK},
		"empty":                         {want: http.StatusOK},
		"malformed escape in the body":  {body: "a=ok&b=%zz&c=ok", want: http.StatusOK},
		"malformed escape in the query": {query: "b=%zz", body: "a=ok", want: http.StatusOK},
		"too large":                     {body: "b=" + strings.Repeat("x", 10<<20), want: http.StatusOK},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			newRequest := func() *http.Request {
				req := httptest.NewRequest(http.MethodPost, "/form?"+tc.query, strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				return req
			}

			var buf bytes.Buffer
			routes := &formRoutes{}
			rec := httptest.NewRecorder()
			web.Routes(slog.New(slog.NewJSONHandler(&buf, nil)), fstest.MapFS{}, passthroughMiddlewares{}, routes).ServeHTTP(rec, newRequest())
			testhelpers.Equals(t, tc.want, rec.Code)

			if tc.want == http.StatusBadRequest {
				testhelpers.Equals(t, "Bad Request\n", rec.Body.String())
				testhelpers.Assert(t, routes.form == nil, "expected the handler not to run")
				testhelpers.Equals(t, map[string]string{
					"level": "WARN", "msg": "rejected request with invalid text", "method": http.MethodPost, "path": "/form",
				}, parseLogRecord(t, buf.Bytes()))
				return
			}

			// The handler must see the same form and error as without the check.
			req := newRequest()
			err := req.ParseForm()
			testhelpers.Equals(t, fmt.Sprint(err), fmt.Sprint(routes.err))
			testhelpers.Equals(t, req.Form, routes.form)
			testhelpers.Equals(t, "", buf.String())
		})
	}
}

// The body of a request from a real connection reports only once that it was cut short.
func TestRoutes_TruncatedBodyIsStillAnError(t *testing.T) {
	t.Parallel()

	routes := &formRoutes{}
	handler := web.Routes(slog.New(slog.DiscardHandler), fstest.MapFS{}, passthroughMiddlewares{}, routes)
	served := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(served)
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()

	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	testhelpers.Ok(t, err, "failed to connect")
	defer conn.Close()
	_, err = io.WriteString(conn, "POST /form HTTP/1.1\r\nHost: example.com\r\n"+
		"Content-Type: application/x-www-form-urlencoded\r\nContent-Length: 1000\r\n\r\nb=x%00")
	testhelpers.Ok(t, err, "failed to send request")
	testhelpers.Ok(t, conn.(*net.TCPConn).CloseWrite(), "failed to end request")

	select {
	case <-served:
	case <-time.After(10 * time.Second):
		t.Fatal("the request was not served")
	}
	testhelpers.Assert(t, errors.Is(routes.err, io.ErrUnexpectedEOF), "expected the handler to get the error, got %v", routes.err)
	testhelpers.Equals(t, "", routes.form.Get("b"))
}

func TestRoutes_InvalidTextLogsShortMethod(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	web.Routes(slog.New(slog.NewJSONHandler(&buf, nil)), fstest.MapFS{}, passthroughMiddlewares{}, &formRoutes{}).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(strings.Repeat("M", 1000), "/form?b=%00", nil))
	testhelpers.Equals(t, strings.Repeat("M", 256), parseLogRecord(t, buf.Bytes())["method"])
}

type loggedOutMiddlewares struct{ passthroughMiddlewares }

func (loggedOutMiddlewares) AuthenticatedMiddleware() func(http.HandlerFunc) http.HandlerFunc {
	return func(http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { web.Redirect(w, r, "/login") }
	}
}

type authenticatedRoutes struct{ formRoutes }

func (a *authenticatedRoutes) RegisterRoutes() []web.Route {
	routes := a.formRoutes.RegisterRoutes()
	routes[0].AuthenticatedRoute = true
	return routes
}

func TestRoutes_InvalidTextWhileLoggedOut(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	web.Routes(slog.New(slog.DiscardHandler), fstest.MapFS{}, loggedOutMiddlewares{}, &authenticatedRoutes{}).
		ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/form?b=%00", nil))
	testhelpers.Equals(t, http.StatusSeeOther, rec.Code)
	testhelpers.Equals(t, "/login", rec.Header().Get("Location"))
}
