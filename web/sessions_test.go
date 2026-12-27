package web_test

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jm96441n/movieswithfriends/web"
)

func TestSessionAccessor_ClearSession(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.DiscardHandler)
	cookieStore := web.NewCookieStore([]byte("test-key"))
	accessor := web.NewSessionAccessor(cookieStore, logger)
	flashMessager := web.NewFlashMessager(logger, cookieStore)

	req := httptest.NewRequest(http.MethodPost, "/logout", nil)
	err := accessor.SetProfileSessionValues(req.Context(), httptest.NewRecorder(), req, 1, 1, 2, "Jane Doe", "jane@example.com")
	if err != nil {
		t.Fatalf("failed to create session: %v", err)
	}
	flashMessager.SetErrorFlashMessage(httptest.NewRecorder(), req, "meant for the logged in user")

	rec := httptest.NewRecorder()
	if err := accessor.ClearSession(rec, req); err != nil {
		t.Fatalf("failed to clear the session: %v", err)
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

func TestSessionAccessor_GetSessionVersionFromSession(t *testing.T) {
	t.Parallel()

	accessor := web.NewSessionAccessor(web.NewCookieStore([]byte("test-key")), slog.New(slog.DiscardHandler))

	t.Run("returns the version the session was created with", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		err := accessor.SetProfileSessionValues(req.Context(), httptest.NewRecorder(), req, 1, 3, 2, "Jane Doe", "jane@example.com")
		if err != nil {
			t.Fatalf("failed to create session: %v", err)
		}

		got, err := accessor.GetSessionVersionFromSession(req.Context(), req)
		if err != nil {
			t.Fatalf("failed to get session version: %v", err)
		}
		if got != 3 {
			t.Errorf("expected session version 3, got %d", got)
		}
	})

	t.Run("fails without a session", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if _, err := accessor.GetSessionVersionFromSession(req.Context(), req); !errors.Is(err, web.ErrFailedToGetSessionVersion) {
			t.Errorf("expected ErrFailedToGetSessionVersion, got %v", err)
		}
	})

	t.Run("fails for an undecodable cookie", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(&http.Cookie{Name: "moviesWithFriendsCookie", Value: "stale"})
		if _, err := accessor.GetSessionVersionFromSession(req.Context(), req); !errors.Is(err, web.ErrFailedToGetSessionVersion) {
			t.Errorf("expected ErrFailedToGetSessionVersion, got %v", err)
		}
	})
}

func TestSessionAccessor_GetSessionIDFromSession(t *testing.T) {
	t.Parallel()

	accessor := web.NewSessionAccessor(web.NewCookieStore([]byte("test-key")), slog.New(slog.DiscardHandler))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if _, err := accessor.GetSessionIDFromSession(req.Context(), req); !errors.Is(err, web.ErrFailedToGetSessionID) {
		t.Errorf("expected ErrFailedToGetSessionID, got %v", err)
	}

	// Logging in again in the same session replaces the ID.
	seen := map[string]bool{}
	for range 3 {
		if err := accessor.SetProfileSessionValues(req.Context(), httptest.NewRecorder(), req, 1, 1, 2, "", ""); err != nil {
			t.Fatalf("failed to create session: %v", err)
		}
		id, err := accessor.GetSessionIDFromSession(req.Context(), req)
		if err != nil {
			t.Fatalf("failed to get session id: %v", err)
		}
		if len(id) < 26 || seen[id] {
			t.Errorf("expected a new ID of at least 128 bits for each login, got one of length %d, repeated: %v", len(id), seen[id])
		}
		seen[id] = true
	}
}
