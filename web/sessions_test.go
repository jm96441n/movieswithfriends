package web_test

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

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

func TestSessionAccessor_UndecodableCookie(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.DiscardHandler)
	key := []byte("test-key")

	signedWith := func(t *testing.T, key []byte) string {
		t.Helper()

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		err := web.NewSessionAccessor(web.NewCookieStore(key), logger).
			SetProfileSessionValues(req.Context(), rec, req, 1, 1, 2, "Jane Doe", "jane@example.com")
		if err != nil {
			t.Fatalf("failed to create session: %v", err)
		}
		return rec.Result().Cookies()[0].Value
	}

	tests := map[string]struct {
		serverKey   []byte
		cookie      string
		serverFault bool
	}{
		"signed with another key":  {serverKey: key, cookie: signedWith(t, []byte("old-key"))},
		"not base64":               {serverKey: key, cookie: "not*base64"},
		"too long":                 {serverKey: key, cookie: strings.Repeat("abcd", 2000)},
		"server has no key to use": {serverKey: nil, cookie: signedWith(t, key), serverFault: true},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			accessor := web.NewSessionAccessor(web.NewCookieStore(tc.serverKey), logger)
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.AddCookie(&http.Cookie{Name: "moviesWithFriendsCookie", Value: tc.cookie})

			_, accountErr := accessor.GetAccountIDFromSession(req.Context(), req)
			_, profileErr := accessor.GetProfileIDFromSession(req.Context(), req)
			_, versionErr := accessor.GetSessionVersionFromSession(req.Context(), req)
			_, idErr := accessor.GetSessionIDFromSession(req.Context(), req)

			for getter, err := range map[string]error{"account": accountErr, "profile": profileErr, "version": versionErr, "id": idErr} {
				if err == nil {
					t.Errorf("%s: expected an error", getter)
					continue
				}
				if got := errors.Is(err, web.ErrUndecodableSession); got == tc.serverFault {
					t.Errorf("%s: expected ErrUndecodableSession: %v, got %v", getter, !tc.serverFault, err)
				}
				if strings.Contains(err.Error(), tc.cookie) {
					t.Errorf("%s: expected the error not to contain the cookie, got %v", getter, err)
				}
			}

			// Callers treat these as a request without a login, which would keep the bad cookie.
			if errors.Is(accountErr, web.ErrFailedToGetAccountIDFromSession) || errors.Is(profileErr, web.ErrFailedToGetProfileIDFromSession) {
				t.Errorf("expected the errors to differ from those of an empty session, got %v and %v", accountErr, profileErr)
			}
		})
	}
}

func TestSessionAccessor_ReturnPath(t *testing.T) {
	t.Parallel()

	// In a bubble, so that time passes at once.
	synctest.Test(t, func(t *testing.T) {
		accessor := web.NewSessionAccessor(web.NewCookieStore([]byte("test-key")), slog.New(slog.DiscardHandler))

		// next returns a request with the last cookie of the response.
		next := func(rec *httptest.ResponseRecorder) *http.Request {
			req := httptest.NewRequest(http.MethodPost, "/login", nil)
			for _, cookie := range rec.Result().Cookies() {
				req.AddCookie(cookie)
			}
			return req
		}

		for wait, want := range map[time.Duration]string{0: "/join", 59 * time.Minute: "/join", time.Hour: "", 24 * time.Hour: ""} {
			set := httptest.NewRecorder()
			if err := accessor.SetReturnPath(set, httptest.NewRequest(http.MethodGet, "/join", nil), "/join"); err != nil {
				t.Fatalf("failed to set the path: %v", err)
			}
			time.Sleep(wait)

			taken := httptest.NewRecorder()
			if got := accessor.TakeReturnPath(taken, next(set)); got != want {
				t.Errorf("after %s: expected %q, got %q", wait, want, got)
			}
			if got := accessor.TakeReturnPath(httptest.NewRecorder(), next(taken)); got != "" {
				t.Errorf("after %s: expected the path to work once, got %q", wait, got)
			}
		}

		undecodable := httptest.NewRequest(http.MethodPost, "/login", nil)
		undecodable.AddCookie(&http.Cookie{Name: "moviesWithFriendsCookie", Value: "stale"})
		if got := accessor.TakeReturnPath(httptest.NewRecorder(), undecodable); got != "" {
			t.Errorf("expected no path from an undecodable cookie, got %q", got)
		}
	})
}
