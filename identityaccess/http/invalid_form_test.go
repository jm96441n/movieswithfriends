package http_test

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

type passthroughMiddlewares struct{}

func (passthroughMiddlewares) AuthenticateMiddleware() func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc { return next }
}

func (passthroughMiddlewares) AuthenticatedMiddleware() func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc { return next }
}

// TestRoutes_InvalidText sends text that Postgres cannot store through the routes, as the app serves them.
func TestRoutes_InvalidText(t *testing.T) {
	t.Parallel()

	env := newProfileEditEnv(t, "identityaccess_http_invalid_text_schema")
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(io.MultiWriter(&buf, t.Output()), nil))
	routes := web.Routes(logger, fstest.MapFS{}, passthroughMiddlewares{}, env.newHandlers(t, logger))
	profile := env.createProfile(t, "invalid-text@example.com")

	// The tests share the log and the profile, so they do not run in parallel.
	send := func(t *testing.T, path string, form url.Values, htmx bool) *httptest.ResponseRecorder {
		t.Helper()
		session := httptest.NewRecorder()
		err := env.sessionStore.SetProfileSessionValues(t.Context(), session, httptest.NewRequest(http.MethodGet, "/login", nil), 0, 0, profile.ID, "", "")
		testhelpers.Ok(t, err, "failed to create session")

		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if htmx {
			req.Header.Set("HX-Request", "true")
		}
		for _, c := range session.Result().Cookies() {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, req)
		return rec
	}

	signup := url.Values{"email": {"new@example.com"}, "password": {profileEditPassword}, "firstName": {"Jane"}, "lastName": {"Doe"}}
	edit := url.Values{"email": {profile.Account.Email}, "firstName": {"Jane"}, "lastName": {"Doe"}, "currentPassword": {profileEditPassword}}
	login := url.Values{"email": {profile.Account.Email}, "password": {profileEditPassword}}

	for _, tc := range []struct {
		path, field string
		form        url.Values
	}{
		{"/signup", "firstName", signup},
		{"/signup", "lastName", signup},
		{"/signup", "email", signup},
		{"/login", "email", login},
		{"/profile", "firstName", edit},
		{"/profile", "lastName", edit},
		{"/profile", "email", edit},
	} {
		for kind, text := range map[string]string{"NUL": "\x00", "invalid UTF-8": "\xff"} {
			for _, htmx := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s in %s of %s, htmx %t", kind, tc.field, tc.path, htmx), func(t *testing.T) {
					buf.Reset()
					form := maps.Clone(tc.form)
					form.Set(tc.field, "Submitted"+text+tc.form.Get(tc.field))

					rec := send(t, tc.path, form, htmx)
					testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
					testhelpers.Equals(t, "Bad Request\n", rec.Body.String())
					testhelpers.Assert(t, !strings.Contains(buf.String(), `"level":"ERROR"`), "expected no error to be logged, got %s", buf.String())
					for _, secret := range []string{"Submitted", profileEditPassword} {
						testhelpers.Assert(t, !strings.Contains(buf.String(), secret), "expected %q not to be logged, got %s", secret, buf.String())
					}
				})
			}
		}
	}

	t.Run("valid Unicode is saved", func(t *testing.T) {
		for i, name := range []string{"José", "Jose\u0301", "🎬👩‍👩‍👧", "שלום \u202bمرحبا\u202c", "\uFFFD"} {
			email := fmt.Sprintf("%s%d@example.com", strings.ReplaceAll(name, " ", ""), i)

			form := maps.Clone(signup)
			form.Set("firstName", name)
			form.Set("lastName", name)
			form.Set("email", email)
			rec := send(t, "/signup", form, false)
			testhelpers.Equals(t, http.StatusSeeOther, rec.Code)

			rec = send(t, "/login", url.Values{"email": {email}, "password": {profileEditPassword}}, false)
			testhelpers.Equals(t, "/profile", rec.Header().Get("Location"))

			form = maps.Clone(edit)
			form.Set("firstName", name)
			form.Set("lastName", name)
			rec = send(t, "/profile", form, false)
			testhelpers.Equals(t, http.StatusSeeOther, rec.Code)

			var count int
			err := env.connPool.QueryRow(t.Context(), "select count(*) from profiles where first_name = $1 and last_name = $1", name).Scan(&count)
			testhelpers.Ok(t, err, "failed to count profiles")
			testhelpers.Equals(t, 2, count)
		}
	})

	// Passwords are hashed, so any bytes work in them.
	for i, password := range []string{"1Pass\x00word", "1Pass\xffword"} {
		t.Run(fmt.Sprintf("password %q keeps working", password), func(t *testing.T) {
			email := fmt.Sprintf("password%d@example.com", i)
			form := maps.Clone(signup)
			form.Set("email", email)
			form.Set("password", password)
			testhelpers.Equals(t, http.StatusSeeOther, send(t, "/signup", form, false).Code)

			rec := send(t, "/login", url.Values{"email": {email}, "password": {password}}, false)
			testhelpers.Equals(t, "/profile", rec.Header().Get("Location"))
			rec = send(t, "/login", url.Values{"email": {email}, "password": {password + "x"}}, false)
			testhelpers.Equals(t, "/login", rec.Header().Get("Location"))

			// Change to the password and back, so that it is sent in every password field.
			for _, change := range [][2]string{{profileEditPassword, password}, {password, profileEditPassword}} {
				form = maps.Clone(edit)
				form.Set("currentPassword", change[0])
				form.Set("newPassword", change[1])
				form.Set("confirmPassword", change[1])
				testhelpers.Equals(t, http.StatusSeeOther, send(t, "/profile", form, false).Code)
			}
		})
	}
}

// TestRoutes_MalformedForm sends forms that cannot be parsed, next to fields that would be accepted without the rest.
func TestRoutes_MalformedForm(t *testing.T) {
	t.Parallel()

	env := newProfileEditEnv(t, "identityaccess_http_malformed_form_schema")
	profile := env.createProfile(t, "malformed-form@example.com")
	session := httptest.NewRecorder()
	err := env.sessionStore.SetProfileSessionValues(t.Context(), session, httptest.NewRequest(http.MethodGet, "/login", nil), 0, 0, profile.ID, "", "")
	testhelpers.Ok(t, err, "failed to create session")
	cookies := session.Result().Cookies()

	login := url.Values{"email": {profile.Account.Email}, "password": {profileEditPassword}}.Encode()
	signup := url.Values{"email": {"new@example.com"}, "password": {profileEditPassword}, "firstName": {"Submitted"}, "lastName": {"Doe"}}.Encode()
	edit := url.Values{
		"email": {profile.Account.Email}, "firstName": {"Submitted"}, "lastName": {"Doe"}, "currentPassword": {profileEditPassword},
	}.Encode()

	for name, tc := range map[string]struct{ target, body string }{
		"login, only a malformed email":    {"/login", "email=%zz"},
		"login, body":                      {"/login", login + "&extra=100%Secret"},
		"login, query":                     {"/login?password=100%Secret", login},
		"signup, only a malformed email":   {"/signup", "email=%zz"},
		"signup, body":                     {"/signup", signup + "&extra=100%Secret"},
		"signup, query":                    {"/signup?password=100%Secret", signup},
		"profile edit, malformed password": {"/profile", edit + "&newPassword=%zz"},
		"profile edit, query":              {"/profile?newPassword=100%Secret", edit},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, nil))
			req := httptest.NewRequest(http.MethodPost, tc.target, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			for _, c := range cookies {
				req.AddCookie(c)
			}
			rec := httptest.NewRecorder()
			web.Routes(logger, fstest.MapFS{}, passthroughMiddlewares{}, env.newHandlers(t, logger)).ServeHTTP(rec, req)

			testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
			logs := buf.String()
			testhelpers.Assert(t, strings.Count(logs, "\n") == 1 && strings.Contains(logs, `"level":"WARN"`), "expected one warning, got %s", logs)
			for _, secret := range []string{"%Se", "%zz", "Submitted", profileEditPassword, "example.com"} {
				testhelpers.Assert(t, !strings.Contains(logs, secret), "expected %q not to be logged, got %s", secret, logs)
			}

			var count int
			err := env.connPool.QueryRow(t.Context(), "select count(*) from profiles where first_name = 'Submitted'").Scan(&count)
			testhelpers.Ok(t, err, "failed to count profiles")
			testhelpers.Equals(t, 0, count)
		})
	}
}
