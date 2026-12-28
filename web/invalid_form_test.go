package web_test

import (
	"bytes"
	"cmp"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"testing/iotest"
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

const (
	malformedLog = "rejected request with unreadable form"
	tooLargeLog  = "rejected request with too large form"
)

func TestRoutes_RejectsInvalidForm(t *testing.T) {
	t.Parallel()

	const formType = "application/x-www-form-urlencoded"
	tests := map[string]struct {
		method      string // defaults to POST
		query, body string
		contentType string // defaults to the type of a form, and "none" leaves it out
		want        int
		wantLog     string // defaults to the record for invalid text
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
		"valid Unicode":               {query: "a=%F0%9F%8E%AC", body: "b=e%CC%81+%D7%A9%D7%9C%EF%BF%BD", want: http.StatusOK},
		"other control characters":    {body: "b=%01%0A", want: http.StatusOK},
		"empty":                       {want: http.StatusOK},
		"no content type":             {body: "b=%zz", contentType: "none", want: http.StatusOK},
		"no content type and no body": {contentType: "none", want: http.StatusOK},
		"largest form":                {body: "b=" + strings.Repeat("x", 10<<20-2), want: http.StatusOK},
		"malformed query of GET":      {method: http.MethodGet, query: "a=ok&b=%zz&c=100%", want: http.StatusOK},
		"semicolon in query of GET":   {method: http.MethodGet, query: "a=ok;b=ok&c=ok", want: http.StatusOK},
		"malformed query of HEAD":     {method: http.MethodHead, query: "a=ok&b=%zz", want: http.StatusOK},
		"malformed query of GET with invalid text": {
			method: http.MethodGet, query: "a=%zz&b=%00", want: http.StatusBadRequest,
		},
		"malformed escape in the body":  {body: "a=ok&password=100%Secret", want: http.StatusBadRequest, wantLog: malformedLog},
		"malformed escape in the query": {query: "password=100%Secret", body: "a=ok", want: http.StatusBadRequest, wantLog: malformedLog},
		"malformed query of DELETE": {
			method: http.MethodDelete, query: "a=ok&b=%zz", want: http.StatusBadRequest, wantLog: malformedLog,
		},
		"malformed content type": {
			body: "a=ok", contentType: "a/b/c", want: http.StatusBadRequest, wantLog: malformedLog,
		},
		"malformed content type and no body": {
			contentType: "a/b/c", want: http.StatusBadRequest, wantLog: malformedLog,
		},
		"malformed content type parameter": {
			body: "a=ok", contentType: formType + "; charset", want: http.StatusBadRequest, wantLog: malformedLog,
		},
		"too large": {
			body: "b=" + strings.Repeat("x", 10<<20-1), want: http.StatusRequestEntityTooLarge, wantLog: tooLargeLog,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			method := cmp.Or(tc.method, http.MethodPost)
			newRequest := func() *http.Request {
				req := httptest.NewRequest(method, "/form?"+tc.query, strings.NewReader(tc.body))
				if tc.contentType != "none" {
					req.Header.Set("Content-Type", cmp.Or(tc.contentType, formType))
				}
				return req
			}

			var buf bytes.Buffer
			routes := &formRoutes{}
			rec := httptest.NewRecorder()
			web.Routes(slog.New(slog.NewJSONHandler(&buf, nil)), fstest.MapFS{}, passthroughMiddlewares{}, routes).ServeHTTP(rec, newRequest())
			testhelpers.Equals(t, tc.want, rec.Code)

			if tc.want != http.StatusOK {
				testhelpers.Equals(t, http.StatusText(tc.want)+"\n", rec.Body.String())
				testhelpers.Assert(t, routes.form == nil, "expected the handler not to run")
				testhelpers.Equals(t, map[string]string{
					"level": "WARN", "msg": cmp.Or(tc.wantLog, "rejected request with invalid text"), "method": method, "path": "/form",
				}, parseLogRecord(t, buf.Bytes()))
				return
			}

			// The handler must see the same form as without the check. A malformed query is an error only here.
			req := newRequest()
			_ = req.ParseForm()
			testhelpers.Ok(t, routes.err, "expected the handler to get no error")
			testhelpers.Equals(t, req.Form, routes.form)
			testhelpers.Equals(t, "", buf.String())
		})
	}
}

// A body that was cut short must not be handled as if it were complete. It is not logged, because the server cancels the
// request when the connection ends.
func TestRoutes_RejectsTruncatedBody(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	routes := &formRoutes{}
	handler := web.Routes(slog.New(slog.NewJSONHandler(&buf, nil)), fstest.MapFS{}, passthroughMiddlewares{}, routes)
	rec := httptest.NewRecorder()
	served := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		defer close(served)
		handler.ServeHTTP(rec, r)
	}))
	defer server.Close()

	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	testhelpers.Ok(t, err, "failed to connect")
	defer conn.Close()
	_, err = io.WriteString(conn, "POST /form HTTP/1.1\r\nHost: example.com\r\n"+
		"Content-Type: application/x-www-form-urlencoded\r\nContent-Length: 1000\r\n\r\nb=x")
	testhelpers.Ok(t, err, "failed to send request")
	testhelpers.Ok(t, conn.(*net.TCPConn).CloseWrite(), "failed to end request")

	select {
	case <-served:
	case <-time.After(10 * time.Second):
		t.Fatal("the request was not served")
	}
	testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
	testhelpers.Assert(t, routes.form == nil, "expected the handler not to run")
	testhelpers.Equals(t, "", buf.String())
}

func TestRoutes_LogsUnreadableBody(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	routes := &formRoutes{}
	req := httptest.NewRequest(http.MethodPost, "/form", iotest.ErrReader(io.ErrUnexpectedEOF))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	web.Routes(slog.New(slog.NewJSONHandler(&buf, nil)), fstest.MapFS{}, passthroughMiddlewares{}, routes).ServeHTTP(rec, req)

	testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
	testhelpers.Assert(t, routes.form == nil, "expected the handler not to run")
	testhelpers.Equals(t, map[string]string{
		"level": "WARN", "msg": malformedLog, "method": http.MethodPost, "path": "/form",
	}, parseLogRecord(t, buf.Bytes()))
}

func TestRoutes_UnreadableBodyOfCanceledRequest(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var buf bytes.Buffer
	routes := &formRoutes{}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/form", iotest.ErrReader(context.Canceled))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	web.Routes(slog.New(slog.NewJSONHandler(&buf, nil)), fstest.MapFS{}, passthroughMiddlewares{}, routes).ServeHTTP(rec, req)

	testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
	testhelpers.Assert(t, routes.form == nil, "expected the handler not to run")
	testhelpers.Equals(t, "", buf.String())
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

func TestRoutes_InvalidFormWhileLoggedOut(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{"invalid text": "b=%00", "malformed": "b=%zz"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			web.Routes(slog.New(slog.DiscardHandler), fstest.MapFS{}, loggedOutMiddlewares{}, &authenticatedRoutes{}).
				ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/form?"+query, nil))
			testhelpers.Equals(t, http.StatusSeeOther, rec.Code)
			testhelpers.Equals(t, "/login", rec.Header().Get("Location"))
		})
	}
}
