package http_test

import (
	"context"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	identityaccesshttp "github.com/jm96441n/movieswithfriends/identityaccess/http"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

var (
	inputTagRegex = regexp.MustCompile(`<input\s[^>]*>`)
	attrRegex     = regexp.MustCompile(`([\w-]+)="([^"]*)"`)
)

// parseInputs returns the attributes of every named input in the page, keyed by input name.
func parseInputs(body string) map[string]map[string]string {
	inputs := map[string]map[string]string{}
	for _, tag := range inputTagRegex.FindAllString(body, -1) {
		attrs := map[string]string{}
		for _, m := range attrRegex.FindAllStringSubmatch(tag, -1) {
			attrs[m[1]] = html.UnescapeString(m[2])
		}
		if name := attrs["name"]; name != "" {
			inputs[name] = attrs
		}
	}
	return inputs
}

func TestProfileEditHandler_ValidationErrors(t *testing.T) {
	t.Parallel()

	const (
		password   = "0ldPassword"
		editErrMsg = "There was an error editing your profile, please try again"
	)

	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	schemaName := "identityaccess_http_profile_edit_schema"
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	t.Cleanup(connPool.Close)

	profileSvc := identityaccess.NewProfileService(store.NewProfileRepository(connPool))

	cookieStore := web.NewCookieStore([]byte("test-key"))
	sessionStore := web.NewSessionAccessor(cookieStore, logger)
	loader, err := web.NewLoader(fstest.MapFS{"manifest.json": {Data: []byte("{}")}}, "manifest.json")
	testhelpers.Ok(t, err, "failed to create asset loader")

	handlers := identityaccesshttp.NewHandlers(
		web.NewRenderer(logger, sessionStore, loader),
		web.NewFlashMessager(logger, cookieStore),
		sessionStore,
		web.NewBaseTemplateDataFactory(sessionStore),
		profileSvc,
		nil,
		nil,
		nil,
		logger,
	)

	createProfile := func(t *testing.T, email string) int {
		t.Helper()

		created, err := profileSvc.CreateProfile(ctx, logger, identityaccess.SignupReq{
			Email: email, Password: password, FirstName: "Jane", LastName: "Doe",
		})
		testhelpers.Ok(t, err, "failed to create profile")
		return created.ID
	}

	submit := func(t *testing.T, profileID int, form url.Values) *httptest.ResponseRecorder {
		t.Helper()

		loginRec := httptest.NewRecorder()
		loginReq := httptest.NewRequest(http.MethodGet, "/login", nil)
		err := sessionStore.SetProfileSessionValues(ctx, loginRec, loginReq, 0, profileID, "", "")
		testhelpers.Ok(t, err, "failed to create session")

		req := httptest.NewRequest(http.MethodPost, "/profile", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, c := range loginRec.Result().Cookies() {
			req.AddCookie(c)
		}

		rec := httptest.NewRecorder()
		handlers.ProfileEditHandler(rec, req)
		return rec
	}

	assertFormRejected := func(t *testing.T, rec *httptest.ResponseRecorder) {
		t.Helper()

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), editErrMsg) {
			t.Errorf("expected the error flash message %q in the page", editErrMsg)
		}
	}

	assertInput := func(t *testing.T, inputs map[string]map[string]string, name, wantValue string, wantInvalid bool) {
		t.Helper()

		input, ok := inputs[name]
		if !ok {
			t.Fatalf("expected an input named %q", name)
		}
		if got := input["value"]; got != wantValue {
			t.Errorf("expected %s to have value %q, got %q", name, wantValue, got)
		}
		if got := slices.Contains(strings.Fields(input["class"]), "is-invalid"); got != wantInvalid {
			t.Errorf("expected %s invalid marker to be %t, got %t", name, wantInvalid, got)
		}
	}

	tests := map[string]func(t *testing.T){
		"wrong current password keeps the edits and a retry saves them": func(t *testing.T) {
			t.Parallel()

			profileID := createProfile(t, "jane@example.com")
			form := url.Values{
				"firstName":       {"Janet"},
				"lastName":        {"O'Doe"},
				"email":           {"janet@example.com"},
				"currentPassword": {"wrong-secret"},
				"newPassword":     {"new-secret"},
				"confirmPassword": {"confirm-secret"},
			}

			rec := submit(t, profileID, form)
			assertFormRejected(t, rec)

			body := rec.Body.String()
			inputs := parseInputs(body)
			assertInput(t, inputs, "firstName", "Janet", false)
			assertInput(t, inputs, "lastName", "O'Doe", false)
			assertInput(t, inputs, "email", "janet@example.com", false)
			assertInput(t, inputs, "currentPassword", "", true)
			for _, field := range []string{"currentPassword", "newPassword", "confirmPassword"} {
				if strings.Contains(body, form.Get(field)) {
					t.Errorf("expected the submitted %s not to be echoed", field)
				}
			}

			// Resubmit what the browser would send from the re-rendered form, with the right password.
			retry := url.Values{}
			for _, name := range []string{"firstName", "lastName", "email", "newPassword", "confirmPassword"} {
				retry.Set(name, inputs[name]["value"])
			}
			retry.Set("currentPassword", password)

			rec = submit(t, profileID, retry)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("expected status %d, got %d", http.StatusSeeOther, rec.Code)
			}

			got, err := profileSvc.GetProfileByID(ctx, profileID)
			testhelpers.Ok(t, err, "failed to get profile")
			testhelpers.Equals(t, "janet@example.com", got.Account.Email)
			testhelpers.Equals(t, "Janet", got.FirstName)
			testhelpers.Equals(t, "O'Doe", got.LastName)
		},
		"cleared required fields stay empty and are marked invalid": func(t *testing.T) {
			t.Parallel()

			profileID := createProfile(t, "john@example.com")

			rec := submit(t, profileID, url.Values{
				"firstName":       {""},
				"lastName":        {"Smith"},
				"email":           {""},
				"currentPassword": {password},
			})
			assertFormRejected(t, rec)

			inputs := parseInputs(rec.Body.String())
			assertInput(t, inputs, "firstName", "", true)
			assertInput(t, inputs, "lastName", "Smith", false)
			assertInput(t, inputs, "email", "", true)
		},
	}

	for name, test := range tests {
		t.Run(name, test)
	}
}
