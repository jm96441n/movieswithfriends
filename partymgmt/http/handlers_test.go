package http_test

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	identityaccesshttp "github.com/jm96441n/movieswithfriends/identityaccess/http"
	partymgmthttp "github.com/jm96441n/movieswithfriends/partymgmt/http"
	"github.com/jm96441n/movieswithfriends/web"
)

func TestHandlers_SessionWithoutProfile(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.DiscardHandler)
	cookieStore := web.NewCookieStore([]byte("test-key"))
	accessor := web.NewSessionAccessor(cookieStore, logger)

	handlers := partymgmthttp.NewHandlers(partymgmthttp.Config{
		Logger:        logger,
		FlashMessager: web.NewFlashMessager(logger, cookieStore),
		SessionStore:  identityaccesshttp.NewSessionStore(accessor, nil, logger),
	})

	tests := map[string]struct {
		handler      http.HandlerFunc
		htmx         bool
		wantStatus   int
		wantLocation string
		wantHXHeader string
	}{
		"browser request is redirected": {
			handler:      handlers.PartiesIndexHandler,
			wantStatus:   http.StatusSeeOther,
			wantLocation: "/login",
		},
		"htmx request makes the whole page navigate": {
			handler:      handlers.GetUnreadNotificationCountHandler,
			htmx:         true,
			wantStatus:   http.StatusOK,
			wantHXHeader: "/login",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The session has an account but lost its profile.
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			session, err := cookieStore.Get(req, "moviesWithFriendsCookie")
			if err != nil {
				t.Fatalf("failed to create session: %v", err)
			}
			session.Values["accountID"] = 1
			if tc.htmx {
				req.Header.Set("HX-Request", "true")
			}

			rec := httptest.NewRecorder()
			tc.handler(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("expected status %d, got %d", tc.wantStatus, rec.Code)
			}
			if got := rec.Header().Get("Location"); got != tc.wantLocation {
				t.Errorf("expected Location %q, got %q", tc.wantLocation, got)
			}
			if got := rec.Header().Get("HX-Redirect"); got != tc.wantHXHeader {
				t.Errorf("expected HX-Redirect %q, got %q", tc.wantHXHeader, got)
			}

			// The browser keeps the last value set for a cookie.
			cookies := rec.Result().Cookies()
			if len(cookies) == 0 {
				t.Fatal("expected a session cookie")
			}
			last := cookies[len(cookies)-1]
			if last.MaxAge < 0 {
				t.Fatal("expected the cookie carrying the flash message to be kept")
			}

			next := httptest.NewRequest(http.MethodGet, "/login", nil)
			next.AddCookie(last)

			if _, err := accessor.GetAccountIDFromSession(next.Context(), next); !errors.Is(err, web.ErrFailedToGetAccountIDFromSession) {
				t.Errorf("expected the user to be logged out, got error %v", err)
			}

			session, err = cookieStore.Get(next, "moviesWithFriendsCookie")
			if err != nil {
				t.Fatalf("failed to read session: %v", err)
			}
			flashes := session.Flashes(web.FlashErrorKey)
			if len(flashes) != 1 || flashes[0] != "There was an issue authenticating you, please log in again." {
				t.Errorf("expected the authentication flash message, got %v", flashes)
			}
		})
	}
}
