package http_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/sessions"

	identityaccesshttp "github.com/jm96441n/movieswithfriends/identityaccess/http"
	"github.com/jm96441n/movieswithfriends/web"
)

const sessionCookieName = "moviesWithFriendsCookie"

func newAuthMiddlewares(cookieStore *sessions.CookieStore) *identityaccesshttp.AuthMiddlewares {
	logger := slog.New(slog.DiscardHandler)

	return identityaccesshttp.NewAuthMiddlewares(
		logger,
		web.NewSessionAccessor(cookieStore, logger),
		nil,
		nil,
		nil,
		web.NewFlashMessager(logger, cookieStore),
	)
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
