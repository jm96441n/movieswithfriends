package http_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/sessions"

	identityaccesshttp "github.com/jm96441n/movieswithfriends/identityaccess/http"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

const sessionCookieName = "moviesWithFriendsCookie"

func newAuthMiddlewares(cookieStore *sessions.CookieStore) *identityaccesshttp.AuthMiddlewares {
	logger := slog.New(slog.DiscardHandler)

	return identityaccesshttp.NewAuthMiddlewares(
		logger,
		newTestSessionStore(web.NewSessionAccessor(cookieStore, logger), &fakeRevoker{}),
		nil,
		nil,
		nil,
		web.NewFlashMessager(logger, cookieStore),
	)
}

// brokenSessionStore fails to read the account from any session.
type brokenSessionStore struct {
	*identityaccesshttp.SessionStore
}

func (brokenSessionStore) GetAccountIDFromSession(context.Context, *http.Request) (int, error) {
	return 0, errors.New("session store unavailable")
}

func TestAuthenticateMiddleware_UnreadableSession(t *testing.T) {
	t.Parallel()

	// Serves a request from a logged in user through both middlewares, as web.Routes does for authenticated routes.
	serve := func(t *testing.T, authenticatedRoute, htmx bool) (*httptest.ResponseRecorder, *web.SessionAccessor, bool) {
		t.Helper()

		var logs bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logs, nil))
		cookieStore := web.NewCookieStore([]byte("test-key"))
		accessor := web.NewSessionAccessor(cookieStore, logger)
		mw := identityaccesshttp.NewAuthMiddlewares(
			logger, brokenSessionStore{newTestSessionStore(accessor, &fakeRevoker{})}, nil, nil, nil, web.NewFlashMessager(logger, cookieStore),
		)

		called := false
		handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			called = true
			if web.IsAuthenticated(r.Context()) {
				t.Error("expected the request not to be authenticated")
			}
		})
		if authenticatedRoute {
			handler = mw.AuthenticatedMiddleware()(handler)
		}

		req := newLoggedInRequest(t, accessor, http.MethodGet, "/", 1)
		if htmx {
			req.Header.Set("HX-Request", "true")
		}
		rec := httptest.NewRecorder()
		mw.AuthenticateMiddleware()(handler)(rec, req)
		testhelpers.Assert(t, strings.Contains(logs.String(), `"level":"ERROR","msg":"error getting account id from session`),
			"expected the failure to be logged as an error, got %s", &logs)
		return rec, accessor, called
	}

	tests := map[string]func(t *testing.T){
		"public routes are served without redirecting": func(t *testing.T) {
			t.Parallel()

			rec, accessor, called := serve(t, false, false)

			if !called {
				t.Error("expected the handler to be called")
			}
			if loc := rec.Header().Get("Location"); loc != "" {
				t.Errorf("expected no redirect, got %q", loc)
			}
			assertLoggedOut(t, accessor, rec)
		},
		"authenticated routes redirect to login": func(t *testing.T) {
			t.Parallel()

			rec, accessor, called := serve(t, true, false)

			if called {
				t.Error("expected the protected handler not to be called")
			}
			assertLoginRedirect(t, rec, web.FlashErrorKey, "Please log in first.")
			assertLoggedOut(t, accessor, rec)
		},
		"authenticated routes make htmx open login": func(t *testing.T) {
			t.Parallel()

			rec, accessor, called := serve(t, true, true)

			if called {
				t.Error("expected the protected handler not to be called")
			}
			testhelpers.Equals(t, http.StatusOK, rec.Code)
			testhelpers.Equals(t, "/login", rec.Header().Get("HX-Redirect"))
			assertOnlyFlash(t, rec, web.FlashErrorKey, "Please log in first.")
			assertLoggedOut(t, accessor, rec)
		},
	}

	for name, test := range tests {
		t.Run(name, test)
	}
}

func TestAuthenticateMiddleware_UndecodableCookie(t *testing.T) {
	t.Parallel()

	discard := slog.New(slog.DiscardHandler)
	oldAccessor := web.NewSessionAccessor(web.NewCookieStore([]byte("old-key")), discard)
	oldCookie, err := newLoggedInRequest(t, oldAccessor, http.MethodGet, "/", 1).Cookie(sessionCookieName)
	testhelpers.Ok(t, err, "failed to get cookie")

	for cookieName, cookie := range map[string]string{"old key": oldCookie.Value, "garbage": "stale*cookie"} {
		for name, tc := range map[string]struct {
			authenticatedRoute bool
			htmx               bool
		}{
			"public route":                  {},
			"authenticated route":           {authenticatedRoute: true},
			"authenticated route with htmx": {authenticatedRoute: true, htmx: true},
		} {
			t.Run(cookieName+" on "+name, func(t *testing.T) {
				t.Parallel()

				var buf bytes.Buffer
				logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
				cookieStore := web.NewCookieStore([]byte("test-key"))
				accessor := web.NewSessionAccessor(cookieStore, logger)
				mw := identityaccesshttp.NewAuthMiddlewares(
					logger, newTestSessionStore(accessor, &fakeRevoker{}), nil, nil, nil, web.NewFlashMessager(logger, cookieStore),
				)

				called := false
				handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					called = true
					testhelpers.Assert(t, !web.IsAuthenticated(r.Context()), "expected the request not to be authenticated")
				})
				if tc.authenticatedRoute {
					handler = mw.AuthenticatedMiddleware()(handler)
				}

				req := httptest.NewRequest(http.MethodGet, "/", nil)
				req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookie})
				if tc.htmx {
					req.Header.Set("HX-Request", "true")
				}
				rec := httptest.NewRecorder()
				mw.AuthenticateMiddleware()(handler)(rec, req)

				logs := buf.String()
				testhelpers.Equals(t, !tc.authenticatedRoute, called)
				assertLoggedOut(t, accessor, rec)
				switch {
				case tc.htmx:
					testhelpers.Equals(t, http.StatusOK, rec.Code)
					testhelpers.Equals(t, "/login", rec.Header().Get("HX-Redirect"))
					assertOnlyFlash(t, rec, web.FlashErrorKey, "Please log in first.")
				case tc.authenticatedRoute:
					assertLoginRedirect(t, rec, web.FlashErrorKey, "Please log in first.")
				default:
					testhelpers.Equals(t, "", rec.Header().Get("Location"))
				}

				testhelpers.Assert(t, strings.Contains(logs, `"level":"INFO","msg":"could not decode existing session cookie`),
					"expected the undecodable cookie to be logged, got %s", logs)
				for _, unwanted := range []string{`"level":"ERROR"`, `"level":"WARN"`, "session has no", "accountID", cookie} {
					testhelpers.Assert(t, !strings.Contains(logs, unwanted), "expected %q not to be logged, got %s", unwanted, logs)
				}
			})
		}
	}
}

func TestAuthenticatedMiddleware(t *testing.T) {
	t.Parallel()

	assertRedirectedToLogin := func(t *testing.T, rec *httptest.ResponseRecorder) {
		t.Helper()

		if rec.Code != http.StatusSeeOther {
			t.Errorf("expected status %d, got %d", http.StatusSeeOther, rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/login" {
			t.Errorf("expected redirect to /login, got %q", loc)
		}
	}

	// Replays the response cookie to read the flash the login page would show.
	assertLoginFlash := func(t *testing.T, cookieStore *sessions.CookieStore, rec *httptest.ResponseRecorder) {
		t.Helper()

		loginReq := httptest.NewRequest(http.MethodGet, "/login", nil)
		for _, c := range rec.Result().Cookies() {
			loginReq.AddCookie(c)
		}
		session, err := cookieStore.Get(loginReq, sessionCookieName)
		if err != nil {
			t.Fatalf("failed to read session: %v", err)
		}
		flashes := session.Flashes(web.FlashErrorKey)
		if len(flashes) != 1 || flashes[0] != "Please log in first." {
			t.Errorf("expected the log in flash message, got %v", flashes)
		}
	}

	unreachable := func(t *testing.T) http.HandlerFunc {
		return func(http.ResponseWriter, *http.Request) {
			t.Error("expected the protected handler not to be called")
		}
	}

	tests := map[string]func(t *testing.T){
		"redirects to login with a flash message when there is no session": func(t *testing.T) {
			t.Parallel()

			cookieStore := sessions.NewCookieStore([]byte("test-key"))
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/parties/", nil)

			newAuthMiddlewares(cookieStore).AuthenticatedMiddleware()(unreachable(t))(rec, req)

			assertRedirectedToLogin(t, rec)
			assertLoginFlash(t, cookieStore, rec)
		},
		"redirects to login with a flash message when the session cookie is invalid": func(t *testing.T) {
			t.Parallel()

			cookieStore := sessions.NewCookieStore([]byte("test-key"))
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/parties/", nil)
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "stale"})

			newAuthMiddlewares(cookieStore).AuthenticatedMiddleware()(unreachable(t))(rec, req)

			assertRedirectedToLogin(t, rec)
			assertLoginFlash(t, cookieStore, rec)
		},
		"makes htmx open login with one flash message": func(t *testing.T) {
			t.Parallel()

			cookieStore := sessions.NewCookieStore([]byte("test-key"))

			// The second request is sent before the login page has shown the message of the first.
			rec := httptest.NewRecorder()
			for range 2 {
				req := followUpRequest(http.MethodGet, "/notifications", rec)
				req.Header.Set("HX-Request", "true")
				rec = httptest.NewRecorder()

				newAuthMiddlewares(cookieStore).AuthenticatedMiddleware()(unreachable(t))(rec, req)

				// htmx does not see the headers of a redirect, because the browser follows it.
				if rec.Code != http.StatusOK {
					t.Errorf("expected status %d, got %d", http.StatusOK, rec.Code)
				}
				if path := rec.Header().Get("HX-Redirect"); path != "/login" {
					t.Errorf("expected HX-Redirect to /login, got %q", path)
				}
				if rec.Body.Len() != 0 {
					t.Errorf("expected no body, got %q", rec.Body)
				}
				assertLoginFlash(t, cookieStore, rec)
			}
		},
		"calls the next handler when authenticated": func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/parties/", nil)
			req = req.WithContext(context.WithValue(req.Context(), web.IsAuthenticatedContextKey, true))

			called := false
			next := func(http.ResponseWriter, *http.Request) { called = true }

			mw := newAuthMiddlewares(sessions.NewCookieStore([]byte("test-key")))
			mw.AuthenticatedMiddleware()(next)(rec, req)

			if !called {
				t.Error("expected the protected handler to be called")
			}
		},
	}

	for name, test := range tests {
		t.Run(name, test)
	}
}
