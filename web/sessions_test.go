package web_test

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jm96441n/movieswithfriends/web"
)

func TestSessionAccessor_Logout(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.DiscardHandler)
	cookieStore := web.NewCookieStore([]byte("test-key"))
	accessor := web.NewSessionAccessor(cookieStore, logger)
	flashMessager := web.NewFlashMessager(logger, cookieStore)

	req := httptest.NewRequest(http.MethodPost, "/logout", nil)
	err := accessor.SetProfileSessionValues(req.Context(), httptest.NewRecorder(), req, 1, 2, "Jane Doe", "jane@example.com")
	if err != nil {
		t.Fatalf("failed to create session: %v", err)
	}
	flashMessager.SetErrorFlashMessage(httptest.NewRecorder(), req, "meant for the logged in user")

	rec := httptest.NewRecorder()
	if err := accessor.Logout(rec, req); err != nil {
		t.Fatalf("failed to log out: %v", err)
	}

	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 cookie, got %d", len(cookies))
	}
	if cookies[0].MaxAge < 0 {
		t.Error("expected the cookie to be kept for later flash messages")
	}

	next := httptest.NewRequest(http.MethodGet, "/login", nil)
	next.AddCookie(cookies[0])

	if _, err := accessor.GetAccountIDFromSession(next.Context(), next); !errors.Is(err, web.ErrFailedToGetAccountIDFromSession) {
		t.Errorf("expected no account in the session, got error %v", err)
	}

	session, err := cookieStore.Get(next, "moviesWithFriendsCookie")
	if err != nil {
		t.Fatalf("failed to read session: %v", err)
	}
	if len(session.Values) != 0 {
		t.Errorf("expected an empty session, got %v", session.Values)
	}
}
