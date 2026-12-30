package http_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/identityaccess"
	identityaccesshttp "github.com/jm96441n/movieswithfriends/identityaccess/http"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	partymgmtstore "github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

// sessionVersionEnv serves requests through the auth middlewares and handlers as web.Routes does.
type sessionVersionEnv struct {
	connPool   *pgxpool.Pool
	profileSvc *identityaccess.ProfileService
	accessor   *web.SessionAccessor
	handlers   *identityaccesshttp.Handlers
	middleware *identityaccesshttp.AuthMiddlewares
}

func newSessionVersionEnv(connPool *pgxpool.Pool) *sessionVersionEnv {
	return newLoggingSessionVersionEnv(connPool, slog.New(slog.DiscardHandler), nil)
}

// newLoggingSessionVersionEnv uses the given logger everywhere. Sessions are revoked in the database if revoker is nil.
func newLoggingSessionVersionEnv(connPool *pgxpool.Pool, logger *slog.Logger, revoker revoker) *sessionVersionEnv {
	cookieStore := web.NewCookieStore([]byte("test-key"))
	accessor := web.NewSessionAccessor(cookieStore, logger)
	flashMessager := web.NewFlashMessager(logger, cookieStore)
	profileRepo := store.NewProfileRepository(connPool)
	auth := &identityaccess.Authenticator{ProfileRepository: profileRepo}
	profileSvc := identityaccess.NewProfileService(profileRepo, partymgmtstore.NewInvitationsRepository(connPool), auth)
	if revoker == nil {
		revoker = auth
	}
	sessionStore := identityaccesshttp.NewSessionStore(accessor, revoker, logger)

	return &sessionVersionEnv{
		connPool:   connPool,
		profileSvc: profileSvc,
		accessor:   accessor,
		handlers: identityaccesshttp.NewHandlers(
			serverErrorRenderer{}, flashMessager, sessionStore, nil, profileSvc, nil, auth, nil, logger,
		),
		middleware: identityaccesshttp.NewAuthMiddlewares(logger, sessionStore, auth, serverErrorRenderer{}, profileSvc, flashMessager),
	}
}

func (e *sessionVersionEnv) createProfile(t *testing.T, email string) identityaccess.Profile {
	t.Helper()

	created, err := e.profileSvc.CreateProfile(context.Background(), slog.New(slog.DiscardHandler), identityaccess.SignupReq{
		Email: email, Password: profileEditPassword, FirstName: "Jane", LastName: "Doe",
	}, netip.Prefix{})
	testhelpers.Ok(t, err, "failed to create profile")
	return created
}

// submitLogin submits the login form with the cookies of the given request.
func (e *sessionVersionEnv) submitLogin(req *http.Request, email, password string) *httptest.ResponseRecorder {
	req.PostForm = url.Values{"email": {email}, "password": {password}}
	req.Form = req.PostForm

	rec := httptest.NewRecorder()
	e.middleware.AuthenticateMiddleware()(e.handlers.LoginHandler)(rec, req)
	return rec
}

// login returns the response of a successful login, which carries the session cookie.
func (e *sessionVersionEnv) login(t *testing.T, email string) *httptest.ResponseRecorder {
	t.Helper()

	return e.loginWith(t, httptest.NewRequest(http.MethodPost, "/login", nil), email)
}

// loginWith is like login, but sends the cookies of the given request.
func (e *sessionVersionEnv) loginWith(t *testing.T, req *http.Request, email string) *httptest.ResponseRecorder {
	t.Helper()

	rec := e.submitLogin(req, email, profileEditPassword)
	if loc := rec.Header().Get("Location"); loc != "/profile" {
		t.Fatalf("expected the login to succeed, got status %d and location %q", rec.Code, loc)
	}
	return rec
}

// editProfile submits the profile form with the session cookie from the previous response.
func (e *sessionVersionEnv) editProfile(t *testing.T, prev *httptest.ResponseRecorder, form url.Values) *httptest.ResponseRecorder {
	t.Helper()

	req := followUpRequest(http.MethodPost, "/profile", prev)
	req.PostForm = form
	req.Form = form

	rec := httptest.NewRecorder()
	e.middleware.AuthenticateMiddleware()(e.middleware.AuthenticatedMiddleware()(e.handlers.ProfileEditHandler))(rec, req)
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || loc != "/profile" {
		t.Fatalf("expected the edit to succeed, got status %d and location %q", rec.Code, loc)
	}
	return rec
}

// visit serves the request on a public or an authenticated route and reports whether the route's handler ran, and whether
// it saw a logged in user.
func (e *sessionVersionEnv) visit(req *http.Request, authenticatedRoute bool) (rec *httptest.ResponseRecorder, called, authenticated bool) {
	handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		called = true
		authenticated = web.IsAuthenticated(r.Context())
	})
	if authenticatedRoute {
		handler = e.middleware.AuthenticatedMiddleware()(handler)
	}

	rec = httptest.NewRecorder()
	e.middleware.AuthenticateMiddleware()(handler)(rec, req)
	return rec, called, authenticated
}

func (e *sessionVersionEnv) assertLoggedIn(t *testing.T, prev *httptest.ResponseRecorder) {
	t.Helper()

	rec, _, authenticated := e.visit(followUpRequest(http.MethodGet, "/profile", prev), true)
	if !authenticated {
		t.Errorf("expected the session to be logged in, got status %d", rec.Code)
	}
}

// assertRejected checks that the session is sent to the login page by authenticated routes, and that public routes such as
// the login page itself are served without redirecting.
func (e *sessionVersionEnv) assertRejected(t *testing.T, newRequest func(target string) *http.Request) {
	t.Helper()

	rec, called, _ := e.visit(newRequest("/profile"), true)
	if called {
		t.Error("expected the protected handler not to be called")
	}
	assertLoginRedirect(t, rec, web.FlashErrorKey, "Please log in first.")
	assertLoggedOut(t, e.accessor, rec)

	rec, called, authenticated := e.visit(newRequest("/login"), false)
	if !called {
		t.Error("expected the login page to be served")
	}
	if authenticated {
		t.Error("expected the login page request not to be authenticated")
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Errorf("expected no redirect from the login page, got %q", loc)
	}
	assertLoggedOut(t, e.accessor, rec)
}

func TestSessionVersion(t *testing.T) {
	t.Parallel()

	connPool := testhelpers.SetupConnPool(context.Background(), t, "identityaccess_http_session_version_schema")
	t.Cleanup(connPool.Close)
	env := newSessionVersionEnv(connPool)

	tests := map[string]func(t *testing.T){
		"password change ends the other sessions only": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "jane@example.com")
			env.createProfile(t, "bystander@example.com")
			changing := env.login(t, "jane@example.com")
			other := env.login(t, "jane@example.com")
			bystander := env.login(t, "bystander@example.com")
			env.assertLoggedIn(t, other)

			edited := env.editProfile(t, changing, url.Values{
				"firstName":       {"Jane"},
				"lastName":        {"Doe"},
				"email":           {"jane@example.com"},
				"currentPassword": {profileEditPassword},
				"newPassword":     {"1NewPassword"},
				"confirmPassword": {"1NewPassword"},
			})

			env.assertLoggedIn(t, edited)
			env.assertLoggedIn(t, bystander)
			for _, old := range []*httptest.ResponseRecorder{other, changing} {
				env.assertRejected(t, func(target string) *http.Request {
					return followUpRequest(http.MethodGet, target, old)
				})
			}
		},
		"edits without a new password keep every session": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "john@example.com")
			editing := env.login(t, "john@example.com")
			other := env.login(t, "john@example.com")

			env.editProfile(t, editing, url.Values{
				"firstName":       {"Johnny"},
				"lastName":        {"Doe"},
				"email":           {"johnny@example.com"},
				"currentPassword": {profileEditPassword},
			})

			env.assertLoggedIn(t, editing)
			env.assertLoggedIn(t, other)
		},
		"logging in replaces an undecodable cookie": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "rotated@example.com")
			req := httptest.NewRequest(http.MethodPost, "/login", nil)
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "stale"})
			env.assertLoggedIn(t, env.loginWith(t, req, "rotated@example.com"))
		},
		"session without a version is rejected": func(t *testing.T) {
			t.Parallel()

			profile := env.createProfile(t, "legacy@example.com")

			env.assertRejected(t, func(target string) *http.Request {
				rec := httptest.NewRecorder()
				loginReq := httptest.NewRequest(http.MethodPost, "/login", nil)
				session, err := web.NewCookieStore([]byte("test-key")).Get(loginReq, sessionCookieName)
				testhelpers.Ok(t, err, "failed to create session")
				session.Values["accountID"] = profile.Account.ID
				session.Values["profileID"] = profile.ID
				testhelpers.Ok(t, session.Save(loginReq, rec), "failed to save session")
				return followUpRequest(http.MethodGet, target, rec)
			})
		},
		"session without an ID is rejected": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "noid@example.com")
			login := env.login(t, "noid@example.com")

			env.assertRejected(t, func(target string) *http.Request {
				rec := httptest.NewRecorder()
				req := followUpRequest(http.MethodGet, "/", login)
				session, err := web.NewCookieStore([]byte("test-key")).Get(req, sessionCookieName)
				testhelpers.Ok(t, err, "failed to read session")
				delete(session.Values, "sessionID")
				testhelpers.Ok(t, session.Save(req, rec), "failed to save session")
				return followUpRequest(http.MethodGet, target, rec)
			})
		},
		"logging out ends copies of the session only": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "logout@example.com")
			session := env.login(t, "logout@example.com")
			otherDevice := env.login(t, "logout@example.com")
			env.assertLoggedIn(t, session)

			// The second time stands for a copy of the cookie.
			for range 2 {
				rec := httptest.NewRecorder()
				env.handlers.LogoutHandler(rec, followUpRequest(http.MethodPost, "/logout", session))
				assertLoginRedirect(t, rec, web.FlashInfoKey, "Successfully logged out.")
				assertLoggedOut(t, env.accessor, rec)
			}

			env.assertRejected(t, func(target string) *http.Request {
				return followUpRequest(http.MethodGet, target, session)
			})
			env.assertLoggedIn(t, otherDevice)
			env.assertLoggedIn(t, env.login(t, "logout@example.com"))
		},
		"session that lost its profile is revoked": func(t *testing.T) {
			t.Parallel()

			profile := env.createProfile(t, "revoked@example.com")
			session := env.login(t, "revoked@example.com")
			_, err := connPool.Exec(context.Background(), "update profiles set id_account = null where id_profile = $1", profile.ID)
			testhelpers.Ok(t, err, "failed to detach profile")

			env.visit(followUpRequest(http.MethodGet, "/", session), false)

			_, err = connPool.Exec(context.Background(), "update profiles set id_account = $1 where id_profile = $2", profile.Account.ID, profile.ID)
			testhelpers.Ok(t, err, "failed to attach profile")
			env.assertRejected(t, func(target string) *http.Request {
				return followUpRequest(http.MethodGet, target, session)
			})
		},
		"session of a missing account is rejected": func(t *testing.T) {
			t.Parallel()

			env.assertRejected(t, func(target string) *http.Request {
				rec := httptest.NewRecorder()
				loginReq := httptest.NewRequest(http.MethodPost, "/login", nil)
				err := env.accessor.SetProfileSessionValues(context.Background(), rec, loginReq, 999999, 1, 999999, "", "")
				testhelpers.Ok(t, err, "failed to create session")
				return followUpRequest(http.MethodGet, target, rec)
			})
		},
		"session of a missing profile is rejected": func(t *testing.T) {
			t.Parallel()

			profile := env.createProfile(t, "noprofile@example.com")
			session := env.login(t, "noprofile@example.com")
			env.assertLoggedIn(t, session)

			_, err := connPool.Exec(context.Background(), "delete from profiles where id_profile = $1", profile.ID)
			testhelpers.Ok(t, err, "failed to delete profile")

			env.assertRejected(t, func(target string) *http.Request {
				return followUpRequest(http.MethodGet, target, session)
			})

			rec := httptest.NewRecorder()
			env.handlers.LogoutHandler(rec, followUpRequest(http.MethodPost, "/logout", session))
			assertLoginRedirect(t, rec, web.FlashInfoKey, "Successfully logged out.")
			assertLoggedOut(t, env.accessor, rec)
		},
		"session without a profile ID is rejected": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "noprofileid@example.com")
			login := env.login(t, "noprofileid@example.com")

			env.assertRejected(t, func(target string) *http.Request {
				rec := httptest.NewRecorder()
				req := followUpRequest(http.MethodGet, "/", login)
				session, err := web.NewCookieStore([]byte("test-key")).Get(req, sessionCookieName)
				testhelpers.Ok(t, err, "failed to read session")
				delete(session.Values, "profileID")
				testhelpers.Ok(t, session.Save(req, rec), "failed to save session")
				return followUpRequest(http.MethodGet, target, rec)
			})
		},
		"session without a profile ID is cleared when revoking it fails": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "revokefailure@example.com")
			login := env.login(t, "revokefailure@example.com")
			req := followUpRequest(http.MethodGet, "/login", login)
			session, err := web.NewCookieStore([]byte("test-key")).Get(req, sessionCookieName)
			testhelpers.Ok(t, err, "failed to read session")
			delete(session.Values, "profileID")

			revoker := &fakeRevoker{err: errors.New("database unavailable")}
			failing := &sessionVersionEnv{middleware: identityaccesshttp.NewAuthMiddlewares(
				slog.New(slog.DiscardHandler),
				newTestSessionStore(env.accessor, revoker),
				&identityaccess.Authenticator{ProfileRepository: store.NewProfileRepository(connPool)},
				serverErrorRenderer{},
				env.profileSvc,
				nil,
			)}

			rec, called, authenticated := failing.visit(req, false)
			testhelpers.Equals(t, 1, revoker.calls)
			if !called || authenticated {
				t.Errorf("expected the page to be served logged out, got called %v and authenticated %v", called, authenticated)
			}
			testhelpers.Equals(t, http.StatusOK, rec.Code)
			assertLoggedOut(t, env.accessor, rec)
		},
		"failure to load the profile is a server error": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "dbfailure@example.com")
			session := env.login(t, "dbfailure@example.com")

			// The session version check succeeds, but the query for the profile fails.
			failing := &sessionVersionEnv{middleware: identityaccesshttp.NewAuthMiddlewares(
				slog.New(slog.DiscardHandler),
				newTestSessionStore(env.accessor, &fakeRevoker{}),
				&identityaccess.Authenticator{ProfileRepository: store.NewProfileRepository(connPool)},
				serverErrorRenderer{},
				newSessionVersionEnv(newClosedPool(t)).profileSvc,
				nil,
			)}

			rec, called, _ := failing.visit(followUpRequest(http.MethodGet, "/", session), false)
			assertServerError(t, rec, called)
		},
	}

	for name, test := range tests {
		t.Run(name, test)
	}
}

// newClosedPool returns a pool on which every query fails.
func newClosedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	connPool, err := pgxpool.New(context.Background(), "postgres://localhost/unused")
	testhelpers.Ok(t, err, "failed to create pool")
	connPool.Close()
	return connPool
}

// assertServerError checks that the request got a server error instead of reaching the handler, and that the session was
// left alone.
func assertServerError(t *testing.T, rec *httptest.ResponseRecorder, called bool) {
	t.Helper()

	if called {
		t.Error("expected the handler not to be called")
	}
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected status %d, got %d", http.StatusInternalServerError, rec.Code)
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 0 {
		t.Errorf("expected the session to be left alone, got cookies %v", cookies)
	}
}

// unsavableSessionStore can read sessions, but fails to log one in.
type unsavableSessionStore struct {
	*identityaccesshttp.SessionStore
}

func (unsavableSessionStore) SetProfileSessionValues(context.Context, http.ResponseWriter, *http.Request, int, int, int, string, string) error {
	return errors.New("failed to save session")
}

func TestLoginHandler_ReplacesSession(t *testing.T) {
	t.Parallel()

	connPool := testhelpers.SetupConnPool(context.Background(), t, "identityaccess_http_replaced_session_schema")
	env := newSessionVersionEnv(connPool)

	assertRejected := func(t *testing.T, session *httptest.ResponseRecorder) {
		t.Helper()
		env.assertRejected(t, func(target string) *http.Request {
			return followUpRequest(http.MethodGet, target, session)
		})
	}

	tests := map[string]func(t *testing.T){
		"same user": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "same@example.com")
			otherDevice := env.login(t, "same@example.com")
			replaced := env.login(t, "same@example.com")

			current := env.loginWith(t, followUpRequest(http.MethodPost, "/login", replaced), "same@example.com")
			assertRejected(t, replaced)
			env.assertLoggedIn(t, current)

			env.handlers.LogoutHandler(httptest.NewRecorder(), followUpRequest(http.MethodPost, "/logout", current))
			assertRejected(t, replaced)
			assertRejected(t, current)
			env.assertLoggedIn(t, otherDevice)
		},
		"different user": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "previous@example.com")
			env.createProfile(t, "next@example.com")
			previousOtherDevice := env.login(t, "previous@example.com")
			nextOtherDevice := env.login(t, "next@example.com")
			replaced := env.login(t, "previous@example.com")

			current := env.loginWith(t, followUpRequest(http.MethodPost, "/login", replaced), "next@example.com")

			assertRejected(t, replaced)
			env.assertLoggedIn(t, current)
			env.assertLoggedIn(t, previousOtherDevice)
			env.assertLoggedIn(t, nextOtherDevice)
		},
		"failed login keeps the session": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "failedlogin@example.com")
			session := env.login(t, "failedlogin@example.com")

			rec := env.submitLogin(followUpRequest(http.MethodPost, "/login", session), "failedlogin@example.com", "1WrongPassword")

			assertLoginRedirect(t, rec, web.FlashFocusedErrorKey, "Email/Password combination is incorrect")
			env.assertLoggedIn(t, session)
			env.assertLoggedIn(t, rec)
		},
		"unsaved login keeps the session": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "unsaved@example.com")
			req := followUpRequest(http.MethodPost, "/login", env.login(t, "unsaved@example.com"))
			req.PostForm = url.Values{"email": {"unsaved@example.com"}, "password": {profileEditPassword}}
			req.Form = req.PostForm

			revoker := &fakeRevoker{}
			handlers := identityaccesshttp.NewHandlers(
				serverErrorRenderer{}, nil, unsavableSessionStore{newTestSessionStore(env.accessor, revoker)}, nil, nil, nil,
				&identityaccess.Authenticator{ProfileRepository: store.NewProfileRepository(connPool)}, nil, slog.New(slog.DiscardHandler),
			)
			rec := httptest.NewRecorder()
			handlers.LoginHandler(rec, req)

			testhelpers.Equals(t, http.StatusInternalServerError, rec.Code)
			testhelpers.Equals(t, 0, revoker.calls)
		},
		"flash messages reach the next page": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "flash@example.com")
			withFlash := httptest.NewRecorder()
			web.NewFlashMessager(slog.New(slog.DiscardHandler), web.NewCookieStore([]byte("test-key"))).
				SetInfoFlashMessage(withFlash, followUpRequest(http.MethodGet, "/", env.login(t, "flash@example.com")), "Pending message")

			current := env.loginWith(t, followUpRequest(http.MethodPost, "/login", withFlash), "flash@example.com")

			assertRejected(t, withFlash)
			assertOnlyFlash(t, current, web.FlashInfoKey, "Pending message")
		},
		"failed revocation is logged once": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "unrevoked@example.com")
			session := env.login(t, "unrevoked@example.com")
			req := followUpRequest(http.MethodPost, "/login", session)
			sessionID, err := env.accessor.GetSessionIDFromSession(req.Context(), req)
			testhelpers.Ok(t, err, "failed to read session ID")

			var buf bytes.Buffer
			revoker := &fakeRevoker{err: errors.New("database unavailable")}
			failing := newLoggingSessionVersionEnv(connPool, slog.New(slog.NewJSONHandler(&buf, nil)), revoker)
			current := failing.loginWith(t, req, "unrevoked@example.com")

			testhelpers.Equals(t, 1, revoker.calls)
			env.assertLoggedIn(t, current)
			logs := buf.String()
			testhelpers.Equals(t, 1, strings.Count(logs, `"level":"ERROR"`))
			testhelpers.Equals(t, 1, strings.Count(logs, "database unavailable"))
			for _, secret := range []string{sessionID, req.Cookies()[0].Value} {
				testhelpers.Assert(t, !strings.Contains(logs, secret), "expected the session not to be logged, got %s", logs)
			}
		},
		"no error without a valid session": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "invalid@example.com")
			revoked := env.login(t, "invalid@example.com")
			env.handlers.LogoutHandler(httptest.NewRecorder(), followUpRequest(http.MethodPost, "/logout", revoked))
			undecodable := httptest.NewRequest(http.MethodPost, "/login", nil)
			undecodable.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "stale"})

			for name, req := range map[string]*http.Request{
				"missing":     httptest.NewRequest(http.MethodPost, "/login", nil),
				"undecodable": undecodable,
				"revoked":     followUpRequest(http.MethodPost, "/login", revoked),
			} {
				var buf bytes.Buffer
				revoker := &fakeRevoker{}
				logging := newLoggingSessionVersionEnv(connPool, slog.New(slog.NewJSONHandler(&buf, nil)), revoker)
				env.assertLoggedIn(t, logging.loginWith(t, req, "invalid@example.com"))
				testhelpers.Assert(t, revoker.calls == 0, "%s: expected no session to be revoked, got %d", name, revoker.calls)
				testhelpers.Assert(t, !strings.Contains(buf.String(), `"level":"ERROR"`), "%s: expected no error to be logged, got %s", name, buf.String())
			}
		},
		"password change does not revoke": func(t *testing.T) {
			t.Parallel()

			env.createProfile(t, "changed@example.com")
			session := env.login(t, "changed@example.com")

			revoker := &fakeRevoker{}
			counting := newLoggingSessionVersionEnv(connPool, slog.New(slog.DiscardHandler), revoker)
			edited := counting.editProfile(t, session, url.Values{
				"firstName":       {"Jane"},
				"lastName":        {"Doe"},
				"email":           {"changed@example.com"},
				"currentPassword": {profileEditPassword},
				"newPassword":     {"1NewPassword"},
				"confirmPassword": {"1NewPassword"},
			})

			testhelpers.Equals(t, 0, revoker.calls)
			assertOnlyFlash(t, edited, web.FlashInfoKey, "Edited your profile!")
			env.assertLoggedIn(t, edited)
			assertRejected(t, session)
		},
	}

	for name, test := range tests {
		t.Run(name, test)
	}
}

func TestSessionVersion_DatabaseFailure(t *testing.T) {
	t.Parallel()

	env := newSessionVersionEnv(newClosedPool(t))

	rec, called, _ := env.visit(newLoggedInRequest(t, env.accessor, http.MethodGet, "/", 1), false)
	assertServerError(t, rec, called)
}

// The password changes after the edit has passed the session check and loaded the profile, but before it is saved.
func TestProfileEditHandler_OverlapWithPasswordChange(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	editEnv := newProfileEditEnv(t, "identityaccess_http_edit_password_overlap_schema")
	env := newSessionVersionEnv(editEnv.connPool)
	env.handlers = editEnv.newHandlers(t, slog.New(slog.DiscardHandler))

	profile := env.createProfile(t, "jane@example.com")
	login := env.login(t, "jane@example.com")

	txn, err := env.connPool.Begin(ctx)
	testhelpers.Ok(t, err, "failed to begin transaction")
	defer txn.Rollback(ctx)
	_, err = txn.Exec(ctx, "update accounts set password = 'changed', session_version = session_version + 1 where id_account = $1", profile.Account.ID)
	testhelpers.Ok(t, err, "failed to change the password")

	req := followUpRequest(http.MethodPost, "/profile", login)
	req.PostForm = url.Values{
		"firstName":       {"Janet"},
		"lastName":        {"Doe"},
		"email":           {"jane@example.com"},
		"currentPassword": {profileEditPassword},
		"newPassword":     {"1NewPassword"},
		"confirmPassword": {"1NewPassword"},
	}
	req.Form = req.PostForm
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		env.middleware.AuthenticateMiddleware()(env.middleware.AuthenticatedMiddleware()(env.handlers.ProfileEditHandler))(rec, req)
	}()
	testhelpers.WaitForBlockedBy(ctx, t, env.connPool, txn.Conn().PgConn().PID())
	testhelpers.Ok(t, txn.Commit(ctx), "failed to commit the password change")
	<-done

	testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
	body := rec.Body.String()
	inputs := parseInputs(body)
	testhelpers.Equals(t, "Janet", inputs["firstName"]["value"])
	testhelpers.Equals(t, "true", inputs["currentPassword"]["aria-invalid"])
	testhelpers.Equals(t, "Current password is incorrect", elementText(t, body, "currentPasswordFeedback"))
	assertNewPasswordCleared(t, body, true)

	// Showing the flash message saves the session, which must keep the old version.
	next := followUpRequest(http.MethodGet, "/profile", rec)
	version, err := env.accessor.GetSessionVersionFromSession(ctx, next)
	testhelpers.Ok(t, err, "failed to get session version")
	testhelpers.Equals(t, profile.Account.SessionVersion, version)
	env.assertRejected(t, func(target string) *http.Request {
		return followUpRequest(http.MethodGet, target, rec)
	})
}
