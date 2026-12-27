package http_test

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/identityaccess"
	identityaccesshttp "github.com/jm96441n/movieswithfriends/identityaccess/http"
	"github.com/jm96441n/movieswithfriends/identityaccess/services"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	partymgmtstore "github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

const loadProfileErrMsg = "There was an error loading your profile, please try logging in again"

// newLoggedInRequest returns a request carrying the session cookie of a logged in user.
func newLoggedInRequest(t *testing.T, accessor *web.SessionAccessor, method, target string, profileID int) *http.Request {
	t.Helper()

	rec := httptest.NewRecorder()
	loginReq := httptest.NewRequest(http.MethodPost, "/login", nil)
	err := accessor.SetProfileSessionValues(context.Background(), rec, loginReq, 1, 1, profileID, "Jane Doe", "jane@example.com")
	testhelpers.Ok(t, err, "failed to create session")

	return followUpRequest(method, target, rec)
}

// followUpRequest returns the request a browser would send next: when a cookie is set more than once the last one wins,
// and expired cookies are dropped.
func followUpRequest(method, target string, rec *httptest.ResponseRecorder) *http.Request {
	cookies := map[string]*http.Cookie{}
	for _, c := range rec.Result().Cookies() {
		cookies[c.Name] = c
	}

	req := httptest.NewRequest(method, target, nil)
	for _, c := range cookies {
		if c.MaxAge >= 0 {
			req.AddCookie(c)
		}
	}
	return req
}

func assertLoggedOut(t *testing.T, accessor *web.SessionAccessor, rec *httptest.ResponseRecorder) {
	t.Helper()

	if len(rec.Result().Cookies()) == 0 {
		t.Fatal("expected the response to replace the session cookie")
	}

	req := followUpRequest(http.MethodGet, "/", rec)
	if _, err := accessor.GetAccountIDFromSession(req.Context(), req); !errors.Is(err, web.ErrFailedToGetAccountIDFromSession) {
		t.Errorf("expected no account in the session, got error %v", err)
	}
	if _, err := accessor.GetProfileIDFromSession(req.Context(), req); !errors.Is(err, web.ErrFailedToGetProfileIDFromSession) {
		t.Errorf("expected no profile in the session, got error %v", err)
	}
}

// assertLoginRedirect checks that a browser is sent to the login page and shown only the given flash message there.
func assertLoginRedirect(t *testing.T, rec *httptest.ResponseRecorder, flashKey, wantFlash string) {
	t.Helper()

	if rec.Code != http.StatusSeeOther {
		t.Errorf("expected status %d, got %d", http.StatusSeeOther, rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/login" {
		t.Errorf("expected redirect to /login, got %q", loc)
	}
	assertOnlyFlash(t, rec, flashKey, wantFlash)
}

// assertOnlyFlash checks that the next page shows wantFlash and no other message.
func assertOnlyFlash(t *testing.T, rec *httptest.ResponseRecorder, flashKey, wantFlash string) {
	t.Helper()

	session, err := web.NewCookieStore([]byte("test-key")).Get(followUpRequest(http.MethodGet, "/login", rec), sessionCookieName)
	testhelpers.Ok(t, err, "failed to read session")

	for _, key := range []string{web.FlashErrorKey, web.FlashWarningKey, web.FlashInfoKey} {
		flashes := session.Flashes(key)
		if key != flashKey {
			if len(flashes) != 0 {
				t.Errorf("expected no %q flash messages, got %v", key, flashes)
			}
			continue
		}
		if len(flashes) != 1 || flashes[0] != wantFlash {
			t.Errorf("expected flash message %q, got %v", wantFlash, flashes)
		}
	}
}

// fakeRevoker counts its calls and remembers when each revocation expires, or fails with err.
type fakeRevoker struct {
	mu       sync.Mutex
	calls    int
	expiries map[string]time.Time
	err      error
}

func (f *fakeRevoker) RevokeSession(_ context.Context, _ *slog.Logger, sessionID string, expiresAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls++
	if f.err != nil {
		return f.err
	}
	if f.expiries == nil {
		f.expiries = map[string]time.Time{}
	}
	f.expiries[sessionID] = expiresAt
	return nil
}

type revoker interface {
	RevokeSession(ctx context.Context, logger *slog.Logger, sessionID string, expiresAt time.Time) error
}

func newTestSessionStore(accessor *web.SessionAccessor, revoker revoker) *identityaccesshttp.SessionStore {
	return identityaccesshttp.NewSessionStore(accessor, revoker, slog.New(slog.DiscardHandler))
}

// newSessionHandlers returns handlers without any database backed service.
func newSessionHandlers(revoker revoker) (*identityaccesshttp.Handlers, *web.SessionAccessor) {
	logger := slog.New(slog.DiscardHandler)
	cookieStore := web.NewCookieStore([]byte("test-key"))
	accessor := web.NewSessionAccessor(cookieStore, logger)

	return identityaccesshttp.NewHandlers(
		nil, web.NewFlashMessager(logger, cookieStore), newTestSessionStore(accessor, revoker), nil, nil, nil, nil, nil, logger,
	), accessor
}

func TestLoginHandler_LogsFailuresOnce(t *testing.T) {
	t.Parallel()

	env := newProfileEditEnv(t, "identityaccess_http_login_logs_schema")
	profile := env.createProfile(t, "known@example.com")
	brokenEnv := *env
	brokenEnv.connPool = newClosedPool(t)

	for name, tc := range map[string]struct {
		env       *profileEditEnv
		email     string
		wantCode  int
		wantLevel string
		wantLog   string
		// password defaults to a wrong one.
		password string
		// unsavable makes saving the session fail.
		unsavable bool
	}{
		"unknown email": {
			env: env, email: "unknown@example.com", wantCode: http.StatusSeeOther,
			wantLevel: "INFO", wantLog: `"msg":"login rejected: account not found","handler":"LoginHandler"}`,
		},
		"wrong password": {
			env: env, email: profile.Account.Email, wantCode: http.StatusSeeOther,
			wantLevel: "INFO", wantLog: fmt.Sprintf(`"msg":"login rejected: incorrect password","handler":"LoginHandler","profileID":%d}`, profile.ID),
		},
		"database failure": {
			env: &brokenEnv, email: profile.Account.Email, wantCode: http.StatusInternalServerError,
			wantLevel: "ERROR", wantLog: `"msg":"failed to authenticate: failed to find profile by email: `,
		},
		"session failure": {
			env: env, email: profile.Account.Email, wantCode: http.StatusInternalServerError, password: profileEditPassword, unsavable: true,
			wantLevel: "ERROR", wantLog: `"msg":"failed to save session: `,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			password := cmp.Or(tc.password, "1WrongPassword")
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			env := *tc.env
			if tc.unsavable {
				// Sessions cannot be signed without a key.
				env.sessionStore = newTestSessionStore(web.NewSessionAccessor(web.NewCookieStore(nil), logger), &fakeRevoker{})
			}
			handlers := env.newHandlers(t, logger)
			form := url.Values{"email": {tc.email}, "password": {password}}
			req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec := httptest.NewRecorder()
			handlers.LoginHandler(rec, req)

			testhelpers.Equals(t, tc.wantCode, rec.Code)
			logs := buf.String()
			records := recordsAboveDebug(logs)
			testhelpers.Assert(t, len(records) == 1, "expected one record above debug level, got %s", logs)
			testhelpers.Assert(t, strings.Contains(records[0], fmt.Sprintf(`"level":%q`, tc.wantLevel)), "expected level %s, got %s", tc.wantLevel, records[0])
			testhelpers.Assert(t, strings.Contains(records[0], tc.wantLog), "expected a record with %s, got %s", tc.wantLog, records[0])
			for _, secret := range []string{tc.email, password} {
				testhelpers.Assert(t, !strings.Contains(logs, secret), "expected %q not to be logged, got %s", secret, logs)
			}
		})
	}
}

// recordsAboveDebug returns the JSON log records with a level above debug.
func recordsAboveDebug(logs string) []string {
	var records []string
	for line := range strings.Lines(logs) {
		if !strings.Contains(line, `"level":"DEBUG"`) {
			records = append(records, line)
		}
	}
	return records
}

func TestLogoutHandler(t *testing.T) {
	t.Parallel()

	tests := map[string]func(t *testing.T, accessor *web.SessionAccessor) *http.Request{
		"logged in": func(t *testing.T, accessor *web.SessionAccessor) *http.Request {
			return newLoggedInRequest(t, accessor, http.MethodPost, "/logout", 1)
		},
		"no session": func(*testing.T, *web.SessionAccessor) *http.Request {
			return httptest.NewRequest(http.MethodPost, "/logout", nil)
		},
		"undecodable session cookie": func(*testing.T, *web.SessionAccessor) *http.Request {
			req := httptest.NewRequest(http.MethodPost, "/logout", nil)
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "stale"})
			return req
		},
	}

	for name, newRequest := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			handlers, accessor := newSessionHandlers(&fakeRevoker{})
			rec := httptest.NewRecorder()
			handlers.LogoutHandler(rec, newRequest(t, accessor))

			assertLoginRedirect(t, rec, web.FlashInfoKey, "Successfully logged out.")
			assertLoggedOut(t, accessor, rec)
		})
	}
}

func TestLogoutHandler_RevocationFails(t *testing.T) {
	t.Parallel()

	// A database that is down fails the whole request if the route needs authentication, and the cookie would stay.
	env := newSessionVersionEnv(newClosedPool(t))
	handler := web.Routes(slog.New(slog.DiscardHandler), fstest.MapFS{}, env.middleware, env.handlers)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, newLoggedInRequest(t, env.accessor, http.MethodPost, "/logout", 1))

	assertLoginRedirect(t, rec, web.FlashErrorKey, "You are logged out in this browser, but we could not fully end your session. If someone else may have had access to it, please change your password.")
	assertLoggedOut(t, env.accessor, rec)
}

func TestProfileHandlers_SessionWithoutProfile(t *testing.T) {
	t.Parallel()

	tests := map[string]func(*identityaccesshttp.Handlers) http.HandlerFunc{
		"show":      func(h *identityaccesshttp.Handlers) http.HandlerFunc { return h.ProfileShowHandler },
		"edit page": func(h *identityaccesshttp.Handlers) http.HandlerFunc { return h.ProfileEditPageHandler },
		"edit":      func(h *identityaccesshttp.Handlers) http.HandlerFunc { return h.ProfileEditHandler },
	}

	for name, handler := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "/profile", nil)
			session, err := web.NewCookieStore([]byte("test-key")).Get(req, sessionCookieName)
			testhelpers.Ok(t, err, "failed to create session")
			session.Values["accountID"] = 1
			session.Values["sessionID"] = "without-profile"

			// The user must be able to log in again even if the session cannot be revoked.
			revoker := &fakeRevoker{err: errors.New("database unavailable")}
			handlers, accessor := newSessionHandlers(revoker)
			rec := httptest.NewRecorder()
			handler(handlers)(rec, req)

			testhelpers.Equals(t, 1, revoker.calls)

			assertLoginRedirect(t, rec, web.FlashErrorKey, loadProfileErrMsg)
			assertLoggedOut(t, accessor, rec)
		})
	}
}

// serverErrorRenderer only supports server errors.
type serverErrorRenderer struct {
	*web.Renderer
}

func (serverErrorRenderer) ServerError(w http.ResponseWriter, _ *http.Request, _ error) {
	w.WriteHeader(http.StatusInternalServerError)
}

// newProfileHandlers returns the handlers that load the profile, keyed by name.
func newProfileHandlers(connPool *pgxpool.Pool) (map[string]http.HandlerFunc, *web.SessionAccessor) {
	logger := slog.New(slog.DiscardHandler)
	cookieStore := web.NewCookieStore([]byte("test-key"))
	accessor := web.NewSessionAccessor(cookieStore, logger)
	profileRepo := store.NewProfileRepository(connPool)
	watcherRepo := partymgmtstore.NewWatcherRepository(connPool)

	handlers := identityaccesshttp.NewHandlers(
		serverErrorRenderer{},
		web.NewFlashMessager(logger, cookieStore),
		newTestSessionStore(accessor, &fakeRevoker{}),
		nil,
		identityaccess.NewProfileService(profileRepo, partymgmtstore.NewInvitationsRepository(connPool)),
		services.NewProfileAggregatorService(
			profileRepo,
			watcherRepo,
			partymgmt.NewPartyService(logger, partymgmtstore.NewPartyRepository(connPool)),
			partymgmt.NewWatcherService(watcherRepo),
		),
		nil,
		nil,
		logger,
	)

	return map[string]http.HandlerFunc{
		"show":      handlers.ProfileShowHandler,
		"edit page": handlers.ProfileEditPageHandler,
		"edit":      handlers.ProfileEditHandler,
	}, accessor
}

func TestProfileHandlers_ProfileNotInDatabase(t *testing.T) {
	t.Parallel()

	connPool := testhelpers.SetupConnPool(context.Background(), t, "identityaccess_http_missing_profile_schema")
	t.Cleanup(connPool.Close)

	handlers, accessor := newProfileHandlers(connPool)
	for name, handler := range handlers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			handler(rec, newLoggedInRequest(t, accessor, http.MethodGet, "/profile", 999999))

			assertLoginRedirect(t, rec, web.FlashErrorKey, loadProfileErrMsg)
			assertLoggedOut(t, accessor, rec)

			// htmx is told to open the login page instead.
			req := newLoggedInRequest(t, accessor, http.MethodGet, "/profile", 999999)
			req.Header.Set("HX-Request", "true")
			rec = httptest.NewRecorder()
			handler(rec, req)

			testhelpers.Equals(t, http.StatusOK, rec.Code)
			testhelpers.Equals(t, "/login", rec.Header().Get("HX-Redirect"))
		})
	}
}

func TestProfileHandlers_DatabaseFailureKeepsUserLoggedIn(t *testing.T) {
	t.Parallel()

	// Every query on a closed pool fails.
	connPool, err := pgxpool.New(context.Background(), "postgres://localhost/unused")
	testhelpers.Ok(t, err, "failed to create pool")
	connPool.Close()

	handlers, accessor := newProfileHandlers(connPool)
	for name, handler := range handlers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			handler(rec, newLoggedInRequest(t, accessor, http.MethodGet, "/profile", 1))

			if rec.Code != http.StatusInternalServerError {
				t.Errorf("expected status %d, got %d", http.StatusInternalServerError, rec.Code)
			}
			if cookies := rec.Result().Cookies(); len(cookies) != 0 {
				t.Errorf("expected the session to be left alone, got cookies %v", cookies)
			}
		})
	}
}
