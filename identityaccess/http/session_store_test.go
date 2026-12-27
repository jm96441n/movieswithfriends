package http_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	identityaccesshttp "github.com/jm96441n/movieswithfriends/identityaccess/http"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

// save returns the response of a page that keeps the session, which signs its cookie again.
func save(t *testing.T, prev *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()

	rec := httptest.NewRecorder()
	req := followUpRequest(http.MethodGet, "/", prev)
	accessor := web.NewSessionAccessor(web.NewCookieStore([]byte("test-key")), slog.New(slog.DiscardHandler))
	web.NewBaseTemplateDataFactory(accessor)(req, rec, "/")
	return rec
}

func isUsable(accessor *web.SessionAccessor, rec *httptest.ResponseRecorder) bool {
	req := followUpRequest(http.MethodGet, "/", rec)
	_, err := accessor.GetSessionIDFromSession(req.Context(), req)
	return err == nil
}

// The clock is fake, because the age of a cookie is checked against the time at which it was signed.
func TestSessionStore_RevocationOutlivesCookies(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		revoker := &fakeRevoker{}
		accessor := web.NewSessionAccessor(web.NewCookieStore([]byte("test-key")), slog.New(slog.DiscardHandler))
		sessionStore := newTestSessionStore(accessor, revoker)

		login := httptest.NewRecorder()
		err := accessor.SetProfileSessionValues(t.Context(), login, httptest.NewRequest(http.MethodPost, "/login", nil), 1, 1, 1, "", "")
		testhelpers.Ok(t, err, "failed to create session")

		// Every rendered page extends the session, but not the older copies of its cookie.
		time.Sleep(20 * 24 * time.Hour)
		renewed := save(t, login)
		time.Sleep(20 * 24 * time.Hour)
		if isUsable(accessor, login) {
			t.Error("expected the cookie from the login to have expired")
		}
		if !isUsable(accessor, renewed) {
			t.Fatal("expected the renewed cookie to work")
		}

		// The longest lived copy is signed by a request that was in flight during the logout.
		testhelpers.Ok(t, sessionStore.Logout(httptest.NewRecorder(), followUpRequest(http.MethodPost, "/logout", renewed)), "failed to log out")
		time.Sleep(time.Minute)
		last := save(t, renewed)

		if len(revoker.expiries) != 1 {
			t.Fatalf("expected 1 revocation, got %d", len(revoker.expiries))
		}
		for _, expiresAt := range revoker.expiries {
			time.Sleep(web.SessionMaxAge - time.Minute)
			if !isUsable(accessor, last) {
				t.Error("expected the last copy to be accepted for its whole lifetime")
			}
			time.Sleep(time.Until(expiresAt))
			if isUsable(accessor, last) {
				t.Error("expected every copy to have expired before the revocation")
			}
		}
	})
}

// hangingRevoker waits until its context is done, like a database that does not respond.
type hangingRevoker struct{}

func (hangingRevoker) RevokeSession(ctx context.Context, _ *slog.Logger, _ string, _ time.Time) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestSessionStore_LogoutDoesNotDependOnTheRequest(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		accessor := web.NewSessionAccessor(web.NewCookieStore([]byte("test-key")), slog.New(slog.DiscardHandler))
		req := newLoggedInRequest(t, accessor, http.MethodPost, "/logout", 1)
		ctx, cancel := context.WithCancel(req.Context())
		cancel()

		start := time.Now()
		rec := httptest.NewRecorder()
		err := newTestSessionStore(accessor, hangingRevoker{}).Logout(rec, req.WithContext(ctx))

		// The deadline, not the canceled request, ends the attempt. It has to leave time to send the response.
		if !errors.Is(err, identityaccesshttp.ErrSessionNotRevoked) || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("expected the revocation to time out, got %v", err)
		}
		if took := time.Since(start); took <= 0 || took > 5*time.Second {
			t.Errorf("expected the logout to give up within 5 seconds, took %v", took)
		}
		assertLoggedOut(t, accessor, rec)
	})
}
