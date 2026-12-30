package web_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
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
	flashMessager.SetFocusedErrorFlashMessage(httptest.NewRecorder(), req, "first")

	data := web.NewBaseTemplateDataFactory(web.NewSessionAccessor(cookieStore, logger))(req, httptest.NewRecorder(), "/")
	testhelpers.Equals(t, []any{"first", "second"}, data.ErrorFlashes)
	testhelpers.Equals(t, []any{"first"}, data.InfoFlashes)
	testhelpers.Equals(t, []any{"first"}, data.FocusedErrorFlashes)
}

func TestBaseTemplateData_FlashesOnlyForFullPages(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		headers []string
		want    []any
	}{
		"browser request":      {want: []any{"message"}},
		"htmx request":         {headers: []string{"HX-Request"}},
		"htmx history request": {headers: []string{"HX-Request", "HX-History-Restore-Request"}, want: []any{"message"}},
		"htmx boosted request": {headers: []string{"HX-Request", "HX-Boosted"}, want: []any{"message"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			logger := slog.New(slog.DiscardHandler)
			cookieStore := web.NewCookieStore([]byte("test-key"))
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			for _, header := range tc.headers {
				req.Header.Set(header, "true")
			}
			web.NewFlashMessager(logger, cookieStore).SetInfoFlashMessage(httptest.NewRecorder(), req, "message")

			rec := httptest.NewRecorder()
			data := web.NewBaseTemplateDataFactory(web.NewSessionAccessor(cookieStore, logger))(req, rec, "/")
			testhelpers.Equals(t, tc.want, data.InfoFlashes)
			testhelpers.Equals(t, len(tc.want), len(rec.Result().Cookies()))
		})
	}
}

func TestBaseTemplateData_FlashesWithUnusableSession(t *testing.T) {
	t.Parallel()

	const staleCookie = "stale*cookie"

	for name, tc := range map[string]struct {
		key         []byte
		setMessage  bool
		wantCookies []string
		wantErrors  int
	}{
		"undecodable cookie":                 {key: []byte("test-key"), wantCookies: []string{"other", "moviesWithFriendsCookie"}},
		"undecodable cookie and new message": {key: []byte("test-key"), setMessage: true, wantCookies: []string{"other", "moviesWithFriendsCookie"}},
		// Reading and saving the session both fail.
		"server has no key": {wantCookies: []string{"other"}, wantErrors: 2},
		// Saving the message fails too, but the page can still show it.
		"server has no key and new message": {setMessage: true, wantCookies: []string{"other"}, wantErrors: 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			cookieStore := web.NewCookieStore(tc.key)
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.AddCookie(&http.Cookie{Name: "moviesWithFriendsCookie", Value: staleCookie})
			rec := httptest.NewRecorder()
			http.SetCookie(rec, &http.Cookie{Name: "other", Value: "kept"})

			var want []any
			if tc.setMessage {
				want = []any{"message"}
				web.NewFlashMessager(logger, cookieStore).SetErrorFlashMessage(rec, req, "message")
			}
			data := web.NewBaseTemplateDataFactory(web.NewSessionAccessor(cookieStore, logger))(req, rec, "/")
			testhelpers.Equals(t, want, data.ErrorFlashes)

			var cookies []string
			for _, c := range rec.Result().Cookies() {
				cookies = append(cookies, c.Name)
			}
			testhelpers.Equals(t, tc.wantCookies, cookies)

			logs := buf.String()
			testhelpers.Equals(t, tc.wantErrors, strings.Count(logs, `"level":"ERROR"`))
			testhelpers.Assert(t, !strings.Contains(logs, staleCookie), "expected the cookie not to be logged, got %s", logs)
		})
	}
}

func TestFlashMessager_FailedSaveKeepsEarlierCookie(t *testing.T) {
	t.Parallel()

	cookieStore := web.NewCookieStore([]byte("test-key"))
	flashMessager := web.NewFlashMessager(slog.New(slog.DiscardHandler), cookieStore)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()

	flashMessager.SetErrorFlashMessage(rec, req, "first")
	want := slices.Clone(rec.Header().Values("Set-Cookie"))
	testhelpers.Equals(t, 1, len(want))

	// Too long for a cookie, so saving it fails.
	flashMessager.SetErrorFlashMessage(rec, req, strings.Repeat("a", 5000))
	testhelpers.Equals(t, want, rec.Header().Values("Set-Cookie"))
}
