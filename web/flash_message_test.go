package web_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

func TestFlashMessager_RepeatedMessages(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.DiscardHandler)
	cookieStore := web.NewCookieStore([]byte("test-key"))
	flashMessager := web.NewFlashMessager(logger, cookieStore)

	// Each request carries the cookie of the response before it, and no page shows the messages in between.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, msg := range []string{"first", "second", "first", "second"} {
		rec := httptest.NewRecorder()
		flashMessager.SetErrorFlashMessage(rec, req, msg)

		req = httptest.NewRequest(http.MethodGet, "/", nil)
		for _, c := range rec.Result().Cookies() {
			req.AddCookie(c)
		}
	}
	flashMessager.SetInfoFlashMessage(httptest.NewRecorder(), req, "first")

	data := web.NewBaseTemplateDataFactory(web.NewSessionAccessor(cookieStore, logger))(req, httptest.NewRecorder(), "/")
	testhelpers.Equals(t, []any{"first", "second"}, data.ErrorFlashes)
	testhelpers.Equals(t, []any{"first"}, data.InfoFlashes)
}
