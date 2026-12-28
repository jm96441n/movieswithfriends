package http_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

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
	logger := slog.New(slog.DiscardHandler)
	cookieStore := web.NewCookieStore([]byte("test-key"))
	accessor := web.NewSessionAccessor(cookieStore, logger)
	flashMessager := web.NewFlashMessager(logger, cookieStore)
	profileRepo := store.NewProfileRepository(connPool)
	profileSvc := identityaccess.NewProfileService(profileRepo, partymgmtstore.NewInvitationsRepository(connPool))
	auth := &identityaccess.Authenticator{ProfileRepository: profileRepo}
	sessionStore := newTestSessionStore(accessor, auth)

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
	})
	testhelpers.Ok(t, err, "failed to create profile")
	return created
}

// login returns the response of a successful login, which carries the session cookie.
func (e *sessionVersionEnv) login(t *testing.T, email string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.PostForm = url.Values{"email": {email}, "password": {profileEditPassword}}
	req.Form = req.PostForm

	rec := httptest.NewRecorder()
	e.middleware.AuthenticateMiddleware()(e.handlers.LoginHandler)(rec, req)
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
			req.PostForm = url.Values{"email": {"rotated@example.com"}, "password": {profileEditPassword}}
			req.Form = req.PostForm

			rec := httptest.NewRecorder()
			env.middleware.AuthenticateMiddleware()(env.handlers.LoginHandler)(rec, req)

			testhelpers.Equals(t, "/profile", rec.Header().Get("Location"))
			env.assertLoggedIn(t, rec)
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

func TestSessionVersion_DatabaseFailure(t *testing.T) {
	t.Parallel()

	env := newSessionVersionEnv(newClosedPool(t))

	rec, called, _ := env.visit(newLoggedInRequest(t, env.accessor, http.MethodGet, "/", 1), false)
	assertServerError(t, rec, called)
}
