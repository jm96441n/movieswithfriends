package http_test

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gorilla/sessions"
	"github.com/jackc/pgx/v5"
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

var (
	inputTagRegex = regexp.MustCompile(`<input\s[^>]*>`)
	attrRegex     = regexp.MustCompile(`([\w-]+)="([^"]*)"`)
	// profileIDRegex matches the profile ID in a JSON log record.
	profileIDRegex = regexp.MustCompile(`"profileID":\d+`)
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

const profileEditPassword = "0ldPassword"

// profileEditEnv submits profile edits to handlers backed by a real database.
type profileEditEnv struct {
	connPool     *pgxpool.Pool
	profileSvc   *identityaccess.ProfileService
	cookieStore  *sessions.CookieStore
	sessionStore *identityaccesshttp.SessionStore
	loader       *web.Loader
}

func newProfileEditEnv(t *testing.T, schemaName string) *profileEditEnv {
	t.Helper()

	connPool := testhelpers.SetupConnPool(context.Background(), t, schemaName)
	t.Cleanup(connPool.Close)

	cookieStore := web.NewCookieStore([]byte("test-key"))
	loader, err := web.NewLoader(fstest.MapFS{"manifest.json": {Data: []byte("{}")}}, "manifest.json")
	testhelpers.Ok(t, err, "failed to create asset loader")

	return &profileEditEnv{
		connPool:     connPool,
		profileSvc:   identityaccess.NewProfileService(store.NewProfileRepository(connPool), partymgmtstore.NewInvitationsRepository(connPool), &identityaccess.Authenticator{}),
		cookieStore:  cookieStore,
		sessionStore: newTestSessionStore(web.NewSessionAccessor(cookieStore, slog.New(slog.DiscardHandler)), &fakeRevoker{}),
		loader:       loader,
	}
}

func (e *profileEditEnv) createProfile(t *testing.T, email string) identityaccess.Profile {
	t.Helper()

	created, err := e.profileSvc.CreateProfile(context.Background(), slog.New(slog.DiscardHandler), identityaccess.SignupReq{
		Email: email, Password: profileEditPassword, FirstName: "Jane", LastName: "Doe",
	}, netip.Prefix{})
	testhelpers.Ok(t, err, "failed to create profile")
	return created
}

// newHandlers returns handlers that log everything, including rendering, to logger.
func (e *profileEditEnv) newHandlers(t *testing.T, logger *slog.Logger) *identityaccesshttp.Handlers {
	t.Helper()

	renderer, err := web.NewRenderer(logger, e.sessionStore.SessionAccessor, e.loader)
	testhelpers.Ok(t, err, "failed to create renderer")

	profileRepo := store.NewProfileRepository(e.connPool)
	watcherRepo := partymgmtstore.NewWatcherRepository(e.connPool)
	aggregator := services.NewProfileAggregatorService(
		profileRepo,
		watcherRepo,
		partymgmt.NewPartyService(partymgmtstore.NewPartyRepository(e.connPool)),
		partymgmt.NewWatcherService(watcherRepo),
	)

	handlers := identityaccesshttp.NewHandlers(
		renderer,
		web.NewFlashMessager(logger, e.cookieStore),
		e.sessionStore,
		web.NewBaseTemplateDataFactory(e.sessionStore.SessionAccessor),
		e.profileSvc,
		aggregator,
		&identityaccess.Authenticator{ProfileRepository: profileRepo},
		signupTelemetry{},
		logger,
	)
	handlers.SignUpTimeout = signUpTestTimeout
	return handlers
}

// submit posts the form as the given profile, with everything that handles the request logging to logger.
func (e *profileEditEnv) submit(t *testing.T, logger *slog.Logger, profileID int, form url.Values) *httptest.ResponseRecorder {
	t.Helper()

	handlers := e.newHandlers(t, logger)

	loginRec := httptest.NewRecorder()
	loginReq := httptest.NewRequest(http.MethodGet, "/login", nil)
	err := e.sessionStore.SetProfileSessionValues(context.Background(), loginRec, loginReq, 0, 0, profileID, "", "")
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

func TestProfileEditHandler_ValidationErrors(t *testing.T) {
	t.Parallel()

	const editErrMsg = "There was an error editing your profile, please try again"

	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	env := newProfileEditEnv(t, "identityaccess_http_profile_edit_schema")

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

			profileID := env.createProfile(t, "jane@example.com").ID
			form := url.Values{
				"firstName":       {"Janet"},
				"lastName":        {"O'Doe"},
				"email":           {"janet@example.com"},
				"currentPassword": {"wrong-secret"},
				"newPassword":     {"new-secret"},
				"confirmPassword": {"confirm-secret"},
			}

			rec := env.submit(t, logger, profileID, form)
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
			retry.Set("currentPassword", profileEditPassword)

			rec = env.submit(t, logger, profileID, retry)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("expected status %d, got %d", http.StatusSeeOther, rec.Code)
			}

			got, err := env.profileSvc.GetProfileByID(ctx, profileID)
			testhelpers.Ok(t, err, "failed to get profile")
			testhelpers.Equals(t, "janet@example.com", got.Account.Email)
			testhelpers.Equals(t, "Janet", got.FirstName)
			testhelpers.Equals(t, "O'Doe", got.LastName)
		},
		"cleared required fields stay empty and are marked invalid": func(t *testing.T) {
			t.Parallel()

			profileID := env.createProfile(t, "john@example.com").ID

			rec := env.submit(t, logger, profileID, url.Values{
				"firstName":       {""},
				"lastName":        {"Smith"},
				"email":           {""},
				"currentPassword": {profileEditPassword},
			})
			assertFormRejected(t, rec)

			inputs := parseInputs(rec.Body.String())
			assertInput(t, inputs, "firstName", "", true)
			assertInput(t, inputs, "lastName", "Smith", false)
			assertInput(t, inputs, "email", "", true)
			assertInput(t, inputs, "newPassword", "", false)
		},
		"weak new password keeps the edits and explains the rules": func(t *testing.T) {
			t.Parallel()

			profileID := env.createProfile(t, "jill@example.com").ID

			rec := env.submit(t, logger, profileID, url.Values{
				"firstName":       {"Jillian"},
				"lastName":        {"Smith"},
				"email":           {"jillian@example.com"},
				"currentPassword": {profileEditPassword},
				"newPassword":     {"weak-secret"},
				"confirmPassword": {"weak-secret"},
			})
			assertFormRejected(t, rec)

			body := rec.Body.String()
			inputs := parseInputs(body)
			assertInput(t, inputs, "firstName", "Jillian", false)
			assertInput(t, inputs, "lastName", "Smith", false)
			assertInput(t, inputs, "email", "jillian@example.com", false)
			assertInput(t, inputs, "newPassword", "", true)
			assertInput(t, inputs, "confirmPassword", "", false)
			assertInput(t, inputs, "currentPassword", "", false)
			if strings.Contains(body, "weak-secret") {
				t.Error("expected the submitted new password not to be echoed")
			}

			got, err := env.profileSvc.GetProfileByID(ctx, profileID)
			testhelpers.Ok(t, err, "failed to get profile")
			testhelpers.Equals(t, "Jane", got.FirstName)
			testhelpers.Equals(t, "jill@example.com", got.Account.Email)
		},
	}

	for name, test := range tests {
		t.Run(name, test)
	}
}

// fieldLengthTests submit names and emails around the longest length the database can store.
var fieldLengthTests = map[string]struct {
	field, value string
	// wantMessage is empty when the value is accepted.
	wantMessage string
}{
	"longest first name":            {field: "firstName", value: strings.Repeat("a", 100)},
	"longest multi-byte first name": {field: "firstName", value: strings.Repeat("é", 100)},
	"longest last name":             {field: "lastName", value: strings.Repeat("a", 100)},
	"longest multi-byte last name":  {field: "lastName", value: strings.Repeat("🎬", 100)},
	"longest email":                 {field: "email", value: strings.Repeat("a", 88) + "@example.com"},
	"longest multi-byte email":      {field: "email", value: strings.Repeat("é", 88) + "@example.com"},

	"too long first name":            {field: "firstName", value: strings.Repeat("a", 101), wantMessage: "First Name must be 100 characters or fewer"},
	"too long multi-byte first name": {field: "firstName", value: strings.Repeat("é", 101), wantMessage: "First Name must be 100 characters or fewer"},
	"too long last name":             {field: "lastName", value: strings.Repeat("a", 101), wantMessage: "Last Name must be 100 characters or fewer"},
	"too long multi-byte last name":  {field: "lastName", value: strings.Repeat("🎬", 101), wantMessage: "Last Name must be 100 characters or fewer"},
	"too long email":                 {field: "email", value: strings.Repeat("a", 89) + "@example.com", wantMessage: "Email must be 100 characters or fewer"},
	"too long multi-byte email":      {field: "email", value: strings.Repeat("é", 89) + "@example.com", wantMessage: "Email must be 100 characters or fewer"},
}

// assertTooLong checks that the page marks only the given field as invalid, and says that it is too long.
func assertTooLong(t *testing.T, rec *httptest.ResponseRecorder, field, wantMessage string) {
	t.Helper()

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, wantMessage) {
		t.Errorf("expected the message %q in the page", wantMessage)
	}
	if got := strings.Count(body, "characters or fewer"); got != 1 {
		t.Errorf("expected one length message, got %d", got)
	}

	inputs := parseInputs(body)
	for _, name := range []string{"firstName", "lastName", "email"} {
		if got, want := slices.Contains(strings.Fields(inputs[name]["class"]), "is-invalid"), name == field; got != want {
			t.Errorf("expected %s invalid marker to be %t, got %t", name, want, got)
		}
	}

	// Browsers silently cut off pasted text at maxlength, which would turn a long email into a wrong one.
	testhelpers.Equals(t, "100", inputs["firstName"]["maxlength"])
	testhelpers.Equals(t, "100", inputs["lastName"]["maxlength"])
	testhelpers.Equals(t, "", inputs["email"]["maxlength"])
}

func TestProfileEditHandler_FieldLengths(t *testing.T) {
	t.Parallel()

	env := newProfileEditEnv(t, "identityaccess_http_profile_edit_lengths_schema")

	for name, tc := range fieldLengthTests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			email := strings.ReplaceAll(name, " ", "-") + "@example.com"
			profile := env.createProfile(t, email)
			form := url.Values{
				"firstName":       {"Janet"},
				"lastName":        {"Smith"},
				"email":           {email},
				"currentPassword": {profileEditPassword},
			}
			form.Set(tc.field, tc.value)

			rec := env.submit(t, slog.New(slog.DiscardHandler), profile.ID, form)

			want := map[string]string{"firstName": "Jane", "lastName": "Doe", "email": email}
			if tc.wantMessage == "" {
				testhelpers.Equals(t, http.StatusSeeOther, rec.Code)
				for field := range want {
					want[field] = form.Get(field)
				}
			} else {
				assertTooLong(t, rec, tc.field, tc.wantMessage)
				inputs := parseInputs(rec.Body.String())
				for field := range want {
					testhelpers.Equals(t, form.Get(field), inputs[field]["value"])
				}
			}

			got, err := env.profileSvc.GetProfileByID(context.Background(), profile.ID)
			testhelpers.Ok(t, err, "failed to get profile")
			testhelpers.Equals(t, want, map[string]string{"firstName": got.FirstName, "lastName": got.LastName, "email": got.Account.Email})
		})
	}
}

func TestProfileEditHandler_FieldErrors(t *testing.T) {
	t.Parallel()

	env := newProfileEditEnv(t, "identityaccess_http_profile_edit_field_errors_schema")
	env.createProfile(t, "taken@example.com")

	const (
		required     = "Current password is required"
		incorrect    = "Current password is incorrect"
		mismatch     = "Passwords do not match"
		weak         = "Password does not meet the requirements below"
		inUse        = "This email address is already in use"
		malformed    = "Enter a valid email address, like name@example.com"
		newPassword  = "1NewPassword"
		weakPassword = "weak-secret"
	)
	help := map[string]string{"newPassword": "passwordRules", "currentPassword": "currentPasswordHelp"}

	tests := map[string]struct {
		form url.Values
		// want has the message of every field that is marked invalid.
		want map[string]string
		// wantCleared is whether the page says that the new password has to be entered again.
		wantCleared bool
	}{
		"email change without current password": {
			form: url.Values{"email": {"other@example.com"}},
			want: map[string]string{"currentPassword": required},
		},
		"password change without current password": {
			form: url.Values{"newPassword": {newPassword}, "confirmPassword": {newPassword}},
			want: map[string]string{"currentPassword": required}, wantCleared: true,
		},
		"wrong current password": {
			form: url.Values{"email": {"other@example.com"}, "currentPassword": {"wrong-secret"}},
			want: map[string]string{"currentPassword": incorrect},
		},
		"wrong current password with a new password": {
			form: url.Values{"newPassword": {newPassword}, "confirmPassword": {newPassword}, "currentPassword": {"wrong-secret"}},
			want: map[string]string{"currentPassword": incorrect}, wantCleared: true,
		},
		"mismatched confirmation": {
			form: url.Values{"newPassword": {newPassword}, "confirmPassword": {"other"}, "currentPassword": {profileEditPassword}},
			want: map[string]string{"confirmPassword": mismatch}, wantCleared: true,
		},
		"confirmation without a new password": {
			form: url.Values{"confirmPassword": {newPassword}, "currentPassword": {profileEditPassword}},
			want: map[string]string{"confirmPassword": mismatch},
		},
		"weak new password": {
			form: url.Values{"newPassword": {weakPassword}, "confirmPassword": {weakPassword}, "currentPassword": {profileEditPassword}},
			want: map[string]string{"newPassword": weak},
		},
		"email of another account": {
			form: url.Values{"email": {"taken@example.com"}, "currentPassword": {profileEditPassword}},
			want: map[string]string{"email": inUse},
		},
		"malformed email": {
			form: url.Values{"email": {"foo"}, "currentPassword": {profileEditPassword}},
			want: map[string]string{"email": malformed},
		},
		"missing email": {
			form: url.Values{"email": {""}, "currentPassword": {profileEditPassword}},
			want: map[string]string{"email": "Email is required"},
		},
		"email of another account with a new password": {
			form: url.Values{
				"email": {"taken@example.com"}, "newPassword": {newPassword}, "confirmPassword": {newPassword}, "currentPassword": {profileEditPassword},
			},
			want: map[string]string{"email": inUse}, wantCleared: true,
		},
		"every password error at once": {
			form: url.Values{"newPassword": {weakPassword}, "confirmPassword": {"other"}},
			want: map[string]string{"newPassword": weak, "confirmPassword": mismatch, "currentPassword": required},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			email := strings.ReplaceAll(name, " ", "-") + "@example.com"
			profile := env.createProfile(t, email)
			form := url.Values{"firstName": {"Janet"}, "lastName": {"Smith"}, "email": {email}}
			maps.Copy(form, tc.form)

			rec := env.submit(t, slog.New(slog.DiscardHandler), profile.ID, form)
			testhelpers.Equals(t, http.StatusBadRequest, rec.Code)

			body := rec.Body.String()
			inputs := parseInputs(body)
			for _, field := range []string{"firstName", "lastName", "email", "newPassword", "confirmPassword", "currentPassword"} {
				wantMessage, invalid := tc.want[field]
				input := inputs[field]
				classes := strings.Fields(input["class"])

				if got := slices.Contains(classes, "is-invalid"); got != invalid {
					t.Errorf("expected %s invalid marker to be %t, got %t", field, invalid, got)
				}
				if input["type"] == "password" && slices.Contains(classes, "is-valid") {
					t.Errorf("expected the cleared %s not to be marked valid", field)
				}
				if got := input["aria-invalid"] == "true"; got != invalid {
					t.Errorf("expected %s aria-invalid to be %t, got %t", field, invalid, got)
				}

				wantDescribedBy := help[field]
				if field == "newPassword" && tc.wantCleared {
					wantDescribedBy = "newPasswordCleared " + wantDescribedBy
				}
				if invalid {
					wantDescribedBy = strings.TrimSpace(field + "Feedback " + help[field])
					if got := elementText(t, body, field+"Feedback"); got != wantMessage {
						t.Errorf("expected %s to have message %q, got %q", field, wantMessage, got)
					}
				}
				testhelpers.Equals(t, wantDescribedBy, input["aria-describedby"])
			}
			for _, field := range []string{"firstName", "lastName", "email"} {
				testhelpers.Equals(t, form.Get(field), inputs[field]["value"])
			}
			assertNewPasswordCleared(t, body, tc.wantCleared)
			for _, field := range []string{"newPassword", "confirmPassword", "currentPassword"} {
				testhelpers.Equals(t, "", inputs[field]["value"])
			}

			got, err := env.profileSvc.GetProfileByID(context.Background(), profile.ID)
			testhelpers.Ok(t, err, "failed to get profile")
			testhelpers.Equals(t, []string{"Jane", "Doe", email}, []string{got.FirstName, got.LastName, got.Account.Email})
		})
	}
}

func TestProfileEditHandler_LimitsPasswordGuesses(t *testing.T) {
	t.Parallel()

	env := newProfileEditEnv(t, "identityaccess_http_profile_edit_limit_schema")
	const email = "guessed@example.com"
	profile := env.createProfile(t, email)

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	submit := func(changes url.Values) *httptest.ResponseRecorder {
		form := url.Values{"firstName": {"Janet"}, "lastName": {"Doe"}, "email": {email}}
		maps.Copy(form, changes)
		return env.submit(t, logger, profile.ID, form)
	}
	assertMessage := func(rec *httptest.ResponseRecorder, want string) {
		t.Helper()
		testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
		body := rec.Body.String()
		testhelpers.Equals(t, want, elementText(t, body, "currentPasswordFeedback"))
		testhelpers.Equals(t, "true", parseInputs(body)["currentPassword"]["aria-invalid"])
		testhelpers.Equals(t, "", parseInputs(body)["currentPassword"]["value"])
	}

	const guess = "1WrongPassword"
	for range identityaccess.MaxFailedLogins {
		assertMessage(submit(url.Values{"email": {"new@example.com"}, "currentPassword": {guess}}), "Current password is incorrect")
	}

	for _, password := range []string{profileEditPassword, guess} {
		buf.Reset()
		rec := submit(url.Values{"email": {"new@example.com"}, "currentPassword": {password}})
		assertMessage(rec, "Too many failed attempts. Try again in 15 minutes.")

		logs := buf.String()
		testhelpers.Assert(t, strings.Contains(logs, `"level":"WARN","msg":"profile update refused: too many incorrect current passwords"`), "expected a warning, got %s", logs)
		testhelpers.Assert(t, !strings.Contains(logs, password), "expected the password not to be logged, got %s", logs)
	}

	testhelpers.Equals(t, http.StatusSeeOther, submit(nil).Code)
}

func TestProfileEditHandler_PendingInvitations(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	env := newProfileEditEnv(t, "identityaccess_http_profile_edit_invitations_schema")
	partyRepo := partymgmtstore.NewPartyRepository(env.connPool)
	partySvc := partymgmt.NewPartyService(partyRepo)
	watcherSvc := partymgmt.NewWatcherService(partymgmtstore.NewWatcherRepository(env.connPool))
	invitationsSvc := partymgmt.NewInvitationsService(partymgmtstore.NewInvitationsRepository(env.connPool))

	idOwner := env.createProfile(t, "olive@example.com").ID
	idProfile := env.createProfile(t, "jane@example.com").ID
	idParty, err := partyRepo.CreateParty(ctx, idOwner, "invited", "party1")
	testhelpers.Ok(t, err, "failed to create party")
	idJoined, err := partyRepo.CreateParty(ctx, idOwner, "joined", "party2")
	testhelpers.Ok(t, err, "failed to create party")
	testhelpers.Ok(t, partyRepo.CreatePartyMember(ctx, idProfile, idJoined), "failed to join party")
	for _, id := range []int{idParty, idJoined} {
		_, err := invitationsSvc.CreateInvite(ctx, id, "Janet@Example.com")
		testhelpers.Ok(t, err, "failed to invite")
	}
	testhelpers.InsertInvitation(ctx, t, env.connPool, idParty, nil, "janet@example.com")

	getInvited := func() []partymgmt.Party {
		watcher, err := watcherSvc.NewWatcher(ctx, idProfile)
		testhelpers.Ok(t, err, "failed to get watcher")
		_, invited, err := watcher.GetPartiesAndInvitedParties(ctx, partySvc)
		testhelpers.Ok(t, err, "failed to get parties")
		return invited
	}
	form := url.Values{"firstName": {"Janet"}, "lastName": {"Doe"}, "email": {"janet@example.com"}, "currentPassword": {profileEditPassword}}

	// If linking fails nothing is saved, so that submitting the form again works.
	linkingSvc := env.profileSvc
	env.profileSvc = identityaccess.NewProfileService(store.NewProfileRepository(env.connPool), failingLinker{}, &identityaccess.Authenticator{})
	testhelpers.Equals(t, http.StatusInternalServerError, env.submit(t, logger, idProfile, form).Code)
	env.profileSvc = linkingSvc
	got, err := env.profileSvc.GetProfileByID(ctx, idProfile)
	testhelpers.Ok(t, err, "failed to get profile")
	testhelpers.Equals(t, []string{"Jane", "jane@example.com"}, []string{got.FirstName, got.Account.Email})
	testhelpers.Equals(t, 0, len(getInvited()))

	testhelpers.Equals(t, http.StatusSeeOther, env.submit(t, logger, idProfile, form).Code)

	// The party with two invitations, which older versions created, is listed once, the joined one isn't, and accepting uses up both.
	invited := getInvited()
	testhelpers.Equals(t, 1, len(invited))
	testhelpers.Equals(t, "invited", invited[0].Name)
	joined, err := invited[0].AcceptInvite(ctx, logger, idProfile)
	testhelpers.Ok(t, err, "failed to accept")
	testhelpers.Assert(t, joined, "expected to join the party")
	testhelpers.Equals(t, 1, countAll(ctx, t, env.connPool, "invitations"))
}

// assertNewPasswordCleared checks whether the page says that the new password has to be entered again.
func assertNewPasswordCleared(t *testing.T, body string, want bool) {
	t.Helper()

	if !want {
		testhelpers.Assert(t, !strings.Contains(body, "newPasswordCleared"), "expected no hint to enter the new password again")
		return
	}
	testhelpers.Equals(t, "Your password was not changed. To change it, enter the new password again.", elementText(t, body, "newPasswordCleared"))
}

// elementText returns the text of the div with the given ID, which must not contain other elements.
func elementText(t *testing.T, body, id string) string {
	t.Helper()

	m := regexp.MustCompile(`<div\s+id="` + id + `"[^>]*>([^<]*)</div>`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("expected a div with ID %q", id)
	}
	return strings.TrimSpace(html.UnescapeString(m[1]))
}

func TestPasswordRulesAreShownBeforeSubmitting(t *testing.T) {
	t.Parallel()

	env := newProfileEditEnv(t, "identityaccess_http_password_rules_schema")
	handlers := env.newHandlers(t, slog.New(slog.DiscardHandler))
	profile := env.createProfile(t, "jane@example.com")

	loginRec := httptest.NewRecorder()
	err := env.sessionStore.SetProfileSessionValues(context.Background(), loginRec, httptest.NewRequest(http.MethodGet, "/login", nil), 0, 0, profile.ID, "", "")
	testhelpers.Ok(t, err, "failed to create session")
	// Read once here, because Result is not safe for concurrent use.
	cookies := loginRec.Result().Cookies()

	tests := map[string]struct {
		handler http.HandlerFunc
		field   string
	}{
		"profile edit": {handler: handlers.ProfileEditPageHandler, field: "newPassword"},
		"signup":       {handler: handlers.SignUpShowHandler, field: "password"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "/", nil)
			for _, c := range cookies {
				req.AddCookie(c)
			}
			rec := httptest.NewRecorder()
			tc.handler(rec, req)
			testhelpers.Equals(t, http.StatusOK, rec.Code)

			body := rec.Body.String()
			testhelpers.Equals(t, 1, strings.Count(body, `<div id="passwordRules" class="form-text">`))
			testhelpers.Equals(t, 1, strings.Count(body, "At least 8 characters"))
			testhelpers.Equals(t, 1, strings.Count(body, "At most 72 characters"))
			assertNewPasswordCleared(t, body, false)
			for field, input := range parseInputs(body) {
				testhelpers.Equals(t, "", input["aria-invalid"])
				if field == tc.field {
					testhelpers.Equals(t, "passwordRules", input["aria-describedby"])
				}
			}
		})
	}
}

func TestProfileEditHandler_UpdateErrorStatus(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := newProfileEditEnv(t, "identityaccess_http_profile_edit_status_schema")
	env.createProfile(t, "taken@example.com")

	_, err := env.connPool.Exec(ctx, `alter table profiles add constraint reject_name check (first_name <> 'Rejected')`)
	testhelpers.Ok(t, err, "failed to add the failing constraint")

	tooLong := strings.Repeat("aB3", 24) + "a"
	tooLongMultiByte := "aB345" + strings.Repeat("é", 34)

	tests := map[string]struct {
		storedPassword string
		form           url.Values
		wantStatus     int
		wantErrorLogs  int
		wantDebugLog   string
		// wantInvalid is the only password field that is marked invalid.
		wantInvalid string
		// wantCleared is whether the page says that the new password has to be entered again.
		wantCleared bool
	}{
		"malformed stored password": {
			storedPassword: "not-a-bcrypt-hash",
			wantStatus:     http.StatusInternalServerError,
			wantErrorLogs:  1,
		},
		"database failure": {
			form:          url.Values{"firstName": {"Rejected"}},
			wantStatus:    http.StatusInternalServerError,
			wantErrorLogs: 1,
		},
		"database failure with a new password": {
			form:          url.Values{"firstName": {"Rejected"}, "newPassword": {"1NewPassword"}, "confirmPassword": {"1NewPassword"}},
			wantStatus:    http.StatusInternalServerError,
			wantErrorLogs: 1,
			wantCleared:   true,
		},
		"wrong current password": {
			form:        url.Values{"currentPassword": {"wrong-secret"}},
			wantStatus:  http.StatusBadRequest,
			wantInvalid: "currentPassword",
		},
		"current password too long for bcrypt": {
			form:        url.Values{"currentPassword": {tooLong}},
			wantStatus:  http.StatusBadRequest,
			wantInvalid: "currentPassword",
		},
		"email of another account": {
			form:         url.Values{"email": {"taken@example.com"}},
			wantStatus:   http.StatusBadRequest,
			wantDebugLog: "email exists for another account",
		},
		"new password too long for bcrypt": {
			form:        url.Values{"newPassword": {tooLong}, "confirmPassword": {tooLong}},
			wantStatus:  http.StatusBadRequest,
			wantInvalid: "newPassword",
		},
		"new multi-byte password too long for bcrypt": {
			form:        url.Values{"newPassword": {tooLongMultiByte}, "confirmPassword": {tooLongMultiByte}},
			wantStatus:  http.StatusBadRequest,
			wantInvalid: "newPassword",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			email := strings.ReplaceAll(name, " ", "-") + "@example.com"
			profile := env.createProfile(t, email)
			if tc.storedPassword != "" {
				_, err := env.connPool.Exec(ctx, `update accounts set password = $1 where id_account = $2`, tc.storedPassword, profile.Account.ID)
				testhelpers.Ok(t, err, "failed to corrupt the stored password")
			}

			// Every value differs from the stored one, so a form rendered from the database is caught.
			form := url.Values{
				"firstName":       {"Janet"},
				"lastName":        {"Smith"},
				"email":           {"new-" + email},
				"currentPassword": {profileEditPassword},
			}
			maps.Copy(form, tc.form)

			var buf bytes.Buffer
			rec := env.submit(t, slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})), profile.ID, form)

			if rec.Code != tc.wantStatus {
				t.Errorf("expected status %d, got %d", tc.wantStatus, rec.Code)
			}

			body := rec.Body.String()
			inputs := parseInputs(body)
			if _, ok := inputs["currentPassword"]; !ok {
				t.Error("expected the edit form to be rendered")
			}
			for _, field := range []string{"firstName", "lastName", "email"} {
				if got, want := inputs[field]["value"], form.Get(field); got != want {
					t.Errorf("expected %s to keep the submitted value %q, got %q", field, want, got)
				}
			}
			for _, field := range []string{"currentPassword", "newPassword", "confirmPassword"} {
				if value := form.Get(field); value != "" && strings.Contains(body, value) {
					t.Errorf("expected the submitted %s not to be echoed", field)
				}
				if got, want := slices.Contains(strings.Fields(inputs[field]["class"]), "is-invalid"), field == tc.wantInvalid; got != want {
					t.Errorf("expected %s invalid marker to be %t, got %t", field, want, got)
				}
			}

			assertNewPasswordCleared(t, body, tc.wantCleared)

			errorLogs := 0
			for line := range strings.Lines(buf.String()) {
				if !strings.Contains(line, `"level":"ERROR"`) {
					continue
				}
				errorLogs++
				testhelpers.Equals(t, []string{fmt.Sprintf(`"profileID":%d`, profile.ID)}, profileIDRegex.FindAllString(line, -1))
			}
			if errorLogs != tc.wantErrorLogs {
				t.Errorf("expected %d error records, got %d: %s", tc.wantErrorLogs, errorLogs, buf.String())
			}
			if tc.wantDebugLog != "" {
				want := fmt.Sprintf(`"level":"DEBUG","msg":%q,"handler":"ProfileEditHandler","profileID":%d}`, tc.wantDebugLog, profile.ID)
				testhelpers.Assert(t, strings.Contains(buf.String(), want), "expected a record with %s, got %s", want, buf.String())
			}
			for _, field := range []string{"email", "currentPassword", "newPassword"} {
				if value := form.Get(field); value != "" && strings.Contains(buf.String(), value) {
					t.Errorf("expected the submitted %s not to be logged, got %s", field, buf.String())
				}
			}
		})
	}
}

func TestLoginHandler_MalformedStoredPassword(t *testing.T) {
	t.Parallel()

	env := newProfileEditEnv(t, "identityaccess_http_login_malformed_password_schema")
	profile := env.createProfile(t, "malformed@example.com")

	// bcrypt's own error for this value is `strconv.Atoi: parsing "Zq": invalid syntax`.
	stored := "$2a$Zq$" + strings.Repeat("Zq", 27)
	_, err := env.connPool.Exec(context.Background(), `update accounts set password = $1 where id_account = $2`, stored, profile.Account.ID)
	testhelpers.Ok(t, err, "failed to corrupt the stored password")

	var buf bytes.Buffer
	form := url.Values{"email": {profile.Account.Email}, "password": {profileEditPassword}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	env.newHandlers(t, slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))).LoginHandler(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected status %d, got %d", http.StatusInternalServerError, rec.Code)
	}
	testhelpers.Equals(t, 1, strings.Count(buf.String(), "\n"))
	testhelpers.Equals(t, 1, strings.Count(buf.String(), `"level":"ERROR"`))
	want := fmt.Sprintf("failed to authenticate: failed to compare password of profile %d", profile.ID)
	testhelpers.Assert(t, strings.Contains(buf.String(), want), "expected a record with %q, got %s", want, buf.String())
	for _, secret := range []string{"Zq", profileEditPassword, profile.Account.Email} {
		if strings.Contains(buf.String(), secret) {
			t.Errorf("log output contains %q: %s", secret, buf.String())
		}
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("response contains %q: %s", secret, rec.Body.String())
		}
	}
}

var watchedMovieRegex = regexp.MustCompile(`(?s)<tr class="recently-watched-movie">.*?</td>`)

// addWatchedMovies adds a watched movie for each runtime to the party. They are named "Movie 0" and up, newest first.
func (e *profileEditEnv) addWatchedMovies(t *testing.T, idParty, idMember int, runtimes ...*int) {
	t.Helper()

	for i, runtime := range runtimes {
		_, err := e.connPool.Exec(context.Background(), `with movie as (
				insert into movies (title, poster_url, tmdb_id, overview, tagline, runtime) values ($1, '', $5 + 1, '', '', $2) returning id_movie
			)
			insert into party_movies (id_party, id_movie, id_added_by, watch_status, watch_date)
			select $3, id_movie, $4, 'watched', now() - $5 * interval '1 day' from movie`,
			fmt.Sprintf("Movie %d", i), runtime, idParty, idMember, i)
		testhelpers.Ok(t, err, "failed to add watched movie")
	}
}

// sessionCookies returns the cookies of a new session of the profile. Unlike a recorded response, they are safe for
// concurrent use.
func (e *profileEditEnv) sessionCookies(t *testing.T, profileID int) []*http.Cookie {
	t.Helper()

	rec := httptest.NewRecorder()
	err := e.sessionStore.SetProfileSessionValues(context.Background(), rec, httptest.NewRequest(http.MethodGet, "/login", nil), 0, 0, profileID, "", "")
	testhelpers.Ok(t, err, "failed to create session")
	return rec.Result().Cookies()
}

func TestWatchHistory_ShowsRuntimeOfEachMovie(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := newProfileEditEnv(t, "identityaccess_http_watch_history_schema")
	handlers := env.newHandlers(t, slog.New(slog.DiscardHandler))
	profile := env.createProfile(t, "jane@example.com")

	idParty, err := partymgmtstore.NewPartyRepository(env.connPool).CreateParty(ctx, profile.ID, "Movie Club", "abcdef")
	testhelpers.Ok(t, err, "failed to create party")

	// The newest is listed first, so the last movie is on the second page.
	unknown, zero, short, hour, long, other := (*int)(nil), new(0), new(45), new(60), new(170), new(96)
	env.addWatchedMovies(t, idParty, profile.ID, unknown, zero, short, hour, long, other)
	cookies := env.sessionCookies(t, profile.ID)

	firstPage := []string{"Movie 0", "Movie 1", "Movie 2 0h 45m", "Movie 3 1h 0m", "Movie 4 2h 50m"}
	tests := map[string]struct {
		handler http.HandlerFunc
		target  string
		want    []string
	}{
		"profile page":          {handler: handlers.ProfileShowHandler, target: "/profile", want: firstPage},
		"first page over htmx":  {handler: handlers.GetPaginatedWatchHistoryHandler, target: "/profile/watched?page=1", want: firstPage},
		"second page over htmx": {handler: handlers.GetPaginatedWatchHistoryHandler, target: "/profile/watched?page=2", want: []string{"Movie 5 1h 36m"}},
	}

	tagRegex := regexp.MustCompile(`(?s)<!--.*?-->|<[^>]*>`)
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			if strings.Contains(tc.target, "watched") {
				req.Header.Set("HX-Request", "true")
			}
			for _, c := range cookies {
				req.AddCookie(c)
			}
			rec := httptest.NewRecorder()
			tc.handler(rec, req)
			testhelpers.Equals(t, http.StatusOK, rec.Code)

			var got []string
			for _, cell := range watchedMovieRegex.FindAllString(rec.Body.String(), -1) {
				got = append(got, strings.Join(strings.Fields(tagRegex.ReplaceAllString(cell, " ")), " "))
			}
			testhelpers.Equals(t, tc.want, got)
		})
	}
}

func TestWatchHistory_LeavesOutMissingWatchDate(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := newProfileEditEnv(t, "identityaccess_http_watch_history_no_date_schema")
	profile := env.createProfile(t, "jane@example.com")
	idParty, err := partymgmtstore.NewPartyRepository(env.connPool).CreateParty(ctx, profile.ID, "Movie Club", "abcdef")
	testhelpers.Ok(t, err, "failed to create party")
	env.addWatchedMovies(t, idParty, profile.ID, nil, nil)
	_, err = env.connPool.Exec(ctx, `update party_movies set watch_date = case when title = 'Movie 0' then timestamptz '2024-03-15 12:00:00+00' end
		from movies where movies.id_movie = party_movies.id_movie`)
	testhelpers.Ok(t, err, "failed to set watch dates")

	req := httptest.NewRequest(http.MethodGet, "/profile", nil)
	for _, c := range env.sessionCookies(t, profile.ID) {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	env.newHandlers(t, slog.New(slog.DiscardHandler)).ProfileShowHandler(rec, req)
	testhelpers.Equals(t, http.StatusOK, rec.Code)

	var got []string
	rowRegex := regexp.MustCompile(`(?s)<h6[^>]*>\s*(Movie \d)\s*</h6>.*?</td>\s*<td>(.*?)</td>`)
	for _, match := range rowRegex.FindAllStringSubmatch(rec.Body.String(), -1) {
		got = append(got, match[1]+": "+strings.TrimSpace(match[2]))
	}
	testhelpers.Equals(t, []string{"Movie 0: Mar 15, 2024", "Movie 1: "}, got)
}

func TestGetPaginatedWatchHistoryHandler_Page(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := newProfileEditEnv(t, "identityaccess_http_watch_history_page_schema")
	handlers := env.newHandlers(t, slog.New(slog.DiscardHandler))

	watcher := env.createProfile(t, "jane@example.com")
	idParty, err := partymgmtstore.NewPartyRepository(env.connPool).CreateParty(ctx, watcher.ID, "Movie Club", "abcdef")
	testhelpers.Ok(t, err, "failed to create party")
	env.addWatchedMovies(t, idParty, watcher.ID, make([]*int, 11)...) // 3 pages
	watcherCookies := env.sessionCookies(t, watcher.ID)
	newcomerCookies := env.sessionCookies(t, env.createProfile(t, "new@example.com").ID)

	const (
		maxInt64     = "9223372036854775807"
		emptyMessage = "Nothing watched yet"
	)
	tests := map[string]struct {
		query    string
		newcomer bool
		// notHTMX is set for a request that a browser makes when the user opens the URL.
		notHTMX        bool
		historyRestore bool

		wantStatus   int
		wantLocation string
		wantPage     string
		wantMovies   int
	}{
		"no page":                     {query: "", wantStatus: http.StatusOK, wantPage: "1", wantMovies: 5},
		"empty page":                  {query: "?page=", wantStatus: http.StatusOK, wantPage: "1", wantMovies: 5},
		"last page":                   {query: "?page=3", wantStatus: http.StatusOK, wantPage: "3", wantMovies: 1},
		"just past the last page":     {query: "?page=4", wantStatus: http.StatusOK, wantPage: "3", wantMovies: 1},
		"offset overflows":            {query: "?page=" + maxInt64, wantStatus: http.StatusOK, wantPage: "3", wantMovies: 1},
		"offset overflows below 0":    {query: "?page=2305843009213693953", wantStatus: http.StatusOK, wantPage: "3", wantMovies: 1},
		"offset overflows to 0":       {query: "?page=4611686018427387905", wantStatus: http.StatusOK, wantPage: "3", wantMovies: 1},
		"page overflows":              {query: "?page=9223372036854775808", wantStatus: http.StatusBadRequest},
		"page 0":                      {query: "?page=0", wantStatus: http.StatusBadRequest},
		"negative page":               {query: "?page=-1", wantStatus: http.StatusBadRequest},
		"not a number":                {query: "?page=abc", wantStatus: http.StatusBadRequest},
		"nothing watched":             {query: "?page=1", newcomer: true, wantStatus: http.StatusOK},
		"nothing watched, large page": {query: "?page=" + maxInt64, newcomer: true, wantStatus: http.StatusOK},
		"opened directly":             {query: "?page=2", notHTMX: true, wantStatus: http.StatusSeeOther, wantLocation: "/profile"},
		"opened directly, page 0":     {query: "?page=0", notHTMX: true, wantStatus: http.StatusBadRequest},
		"restored from history":       {query: "?page=2", historyRestore: true, wantStatus: http.StatusSeeOther, wantLocation: "/profile"},
	}

	activePageRegex := regexp.MustCompile(`(?s)class="page-item active"\s*>\s*<a\s+hx-get="/profile/watched\?page=(\d+)"`)
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "/profile/watched"+tc.query, nil)
			if !tc.notHTMX {
				req.Header.Set("HX-Request", "true")
			}
			if tc.historyRestore {
				req.Header.Set("HX-History-Restore-Request", "true")
			}
			cookies := watcherCookies
			if tc.newcomer {
				cookies = newcomerCookies
			}
			for _, c := range cookies {
				req.AddCookie(c)
			}
			rec := httptest.NewRecorder()
			handlers.GetPaginatedWatchHistoryHandler(rec, req)

			testhelpers.Equals(t, tc.wantStatus, rec.Code)
			testhelpers.Equals(t, tc.wantLocation, rec.Header().Get("Location"))
			if tc.wantStatus != http.StatusOK {
				return
			}

			body := rec.Body.String()
			testhelpers.Equals(t, tc.newcomer, strings.Contains(body, emptyMessage))
			testhelpers.Equals(t, tc.wantMovies, len(watchedMovieRegex.FindAllString(body, -1)))
			var activePage string
			if match := activePageRegex.FindStringSubmatch(body); match != nil {
				activePage = match[1]
			}
			testhelpers.Equals(t, tc.wantPage, activePage)
			if strings.Contains(body, "page=4") {
				t.Errorf("expected no link past the last page, got %s", body)
			}
		})
	}
}

func TestProfileFragments_KeepFlashMessagesForNextPage(t *testing.T) {
	t.Parallel()

	const message = "a pending message"
	env := newProfileEditEnv(t, "identityaccess_http_profile_flash_schema")
	logger := slog.New(slog.DiscardHandler)
	handlers := env.newHandlers(t, logger)
	sessionCookies := env.sessionCookies(t, env.createProfile(t, "jane@example.com").ID)

	tests := map[string]struct {
		handler http.HandlerFunc
		target  string
	}{
		"watch history": {handler: handlers.GetPaginatedWatchHistoryHandler, target: "/profile/watched"},
		// The profile page requests itself after an accepted invitation, and only takes the stats and the history from it.
		"reloaded parts of the profile": {handler: handlers.ProfileShowHandler, target: "/profile"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			setReq := httptest.NewRequest(http.MethodGet, "/", nil)
			for _, c := range sessionCookies {
				setReq.AddCookie(c)
			}
			rec := httptest.NewRecorder()
			web.NewFlashMessager(logger, env.cookieStore).SetInfoFlashMessage(rec, setReq, message)
			cookies := rec.Result().Cookies()

			// send makes the request like a browser, which keeps its cookies unless the response replaces them.
			send := func(handler http.HandlerFunc, target string, htmx bool) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodGet, target, nil)
				if htmx {
					req.Header.Set("HX-Request", "true")
				}
				for _, c := range cookies {
					req.AddCookie(c)
				}
				rec := httptest.NewRecorder()
				handler(rec, req)
				testhelpers.Equals(t, http.StatusOK, rec.Code)
				if replaced := rec.Result().Cookies(); len(replaced) > 0 {
					cookies = replaced
				}
				return rec
			}

			if got := len(send(tc.handler, tc.target, true).Result().Cookies()); got != 0 {
				t.Errorf("expected the htmx response not to set cookies, got %d", got)
			}
			for i, want := range []int{1, 0} {
				if got := strings.Count(send(handlers.ProfileShowHandler, "/profile", false).Body.String(), message); got != want {
					t.Errorf("expected the message %d times on page %d after the htmx request, got %d", want, i+1, got)
				}
			}
		})
	}
}

func TestProfileShowHandler_Parties(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := newProfileEditEnv(t, "identityaccess_http_profile_parties_schema")
	handlers := env.newHandlers(t, slog.New(slog.DiscardHandler))
	partyRepo := partymgmtstore.NewPartyRepository(env.connPool)
	host := env.createProfile(t, "host@example.com")

	const (
		emptyMessage = "You're not in any parties yet"
		createCard   = "Start a new movie watching party with friends"
	)
	tests := map[string]struct {
		owns, invited bool
		want, wantNot []string
	}{
		"neither":          {want: []string{emptyMessage}, wantNot: []string{createCard, "Invitation Pending", "View Party"}},
		"only parties":     {owns: true, want: []string{"Own Party", `aria-label="Menu for Own Party"`, "Invite Members", createCard}, wantNot: []string{emptyMessage, "Invitation Pending"}},
		"only invitations": {invited: true, want: []string{"Host Party", "Invitation Pending", "Accept", "Decline", createCard}, wantNot: []string{emptyMessage, "View Party"}},
		"both":             {owns: true, invited: true, want: []string{"Own Party", "Host Party", "Invitation Pending"}, wantNot: []string{emptyMessage}},
	}

	i := 0
	for name, tc := range tests {
		i++
		email := fmt.Sprintf("guest%d@example.com", i)
		profile := env.createProfile(t, email)
		if tc.owns {
			_, err := partyRepo.CreateParty(ctx, profile.ID, "Own Party", fmt.Sprintf("own%d", i))
			testhelpers.Ok(t, err, "failed to create party")
		}
		if tc.invited {
			idParty, err := partyRepo.CreateParty(ctx, host.ID, "Host Party", fmt.Sprintf("host%d", i))
			testhelpers.Ok(t, err, "failed to create party")
			testhelpers.InsertInvitation(ctx, t, env.connPool, idParty, &profile.ID, email)
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			loginRec := httptest.NewRecorder()
			err := env.sessionStore.SetProfileSessionValues(ctx, loginRec, httptest.NewRequest(http.MethodGet, "/login", nil), 0, 0, profile.ID, "", "")
			testhelpers.Ok(t, err, "failed to create session")
			req := httptest.NewRequest(http.MethodGet, "/profile", nil)
			for _, c := range loginRec.Result().Cookies() {
				req.AddCookie(c)
			}
			rec := httptest.NewRecorder()
			handlers.ProfileShowHandler(rec, req)

			testhelpers.Equals(t, http.StatusOK, rec.Code)
			body := rec.Body.String()
			testhelpers.Equals(t, 1, strings.Count(body, `id="party-list"`))
			for _, text := range tc.want {
				testhelpers.Assert(t, strings.Contains(body, text), "expected %q on the page", text)
			}
			for _, text := range tc.wantNot {
				testhelpers.Assert(t, !strings.Contains(body, text), "did not expect %q on the page", text)
			}
		})
	}
}

// cancelQueries makes the queries that contain a text fail.
type cancelQueries struct{ containing string }

func (c cancelQueries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if !strings.Contains(data.SQL, c.containing) {
		return ctx
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	return ctx
}

func (cancelQueries) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// unsavableCodec reads session cookies, but fails to write them.
type unsavableCodec struct {
	codec interface {
		Decode(name, value string, dst any) error
	}
}

func (c unsavableCodec) Decode(name, value string, dst any) error {
	return c.codec.Decode(name, value, dst)
}

func (unsavableCodec) Encode(string, any) (string, error) {
	return "", errors.New("cannot encode session")
}

func TestProfileHandlers_LogFailuresOnce(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := newProfileEditEnv(t, "identityaccess_http_profile_failure_logs_schema")
	const missingID = 999999

	withPool := func(connPool *pgxpool.Pool) *profileEditEnv {
		broken := *env
		broken.connPool = connPool
		broken.profileSvc = identityaccess.NewProfileService(store.NewProfileRepository(connPool), partymgmtstore.NewInvitationsRepository(connPool), &identityaccess.Authenticator{})
		return &broken
	}
	databaseDown := withPool(newClosedPool(t))

	failingQuery := func(containing string) *profileEditEnv {
		config := env.connPool.Config()
		config.ConnConfig.Tracer = cancelQueries{containing: containing}
		connPool, err := pgxpool.NewWithConfig(ctx, config)
		testhelpers.Ok(t, err, "failed to create pool")
		t.Cleanup(connPool.Close)
		return withPool(connPool)
	}
	watchCountFails := failingQuery("count(party_movies.*)")

	// Sessions cannot be read without a key.
	unreadable := web.NewCookieStore(nil)
	unsavable := web.NewCookieStore([]byte("test-key"))
	unsavable.Codecs[0] = unsavableCodec{unsavable.Codecs[0]}

	type testCase struct {
		handler func(*identityaccesshttp.Handlers) http.HandlerFunc
		env     *profileEditEnv
		// cookieStore defaults to a working one.
		cookieStore *sessions.CookieStore
		// profileID defaults to the ID of a profile that exists.
		profileID int
		// garbage replaces the cookie with one that cannot be decoded, which is not an error.
		garbage   bool
		wantCode  int
		wantLevel string
		// wantMsg is the start of the message, and wantAttr is another part of the record. %d is the profile ID.
		wantMsg, wantAttr string
	}
	tests := map[string]testCase{
		"show, watch count fails": {
			handler: func(h *identityaccesshttp.Handlers) http.HandlerFunc { return h.ProfileShowHandler },
			env:     watchCountFails, wantCode: http.StatusInternalServerError,
			wantLevel: "ERROR", wantMsg: "failed to load profile %d: ", wantAttr: `"path":"/profile/path"`,
		},
		"show, number of parties fails": {
			handler: func(h *identityaccesshttp.Handlers) http.HandlerFunc { return h.ProfileShowHandler },
			env:     failingQuery("select count(*) from party_members"), wantCode: http.StatusInternalServerError,
			wantLevel: "ERROR", wantMsg: "failed to load profile %d: failed to get num parties for profile: ", wantAttr: `"path":"/profile/path"`,
		},
		"show, watch time fails": {
			handler: func(h *identityaccesshttp.Handlers) http.HandlerFunc { return h.ProfileShowHandler },
			env:     failingQuery("sum(movies.runtime)"), wantCode: http.StatusInternalServerError,
			wantLevel: "ERROR", wantMsg: "failed to load profile %d: failed to get total watch time: ", wantAttr: `"path":"/profile/path"`,
		},
		"watch history, watch count fails": {
			handler: func(h *identityaccesshttp.Handlers) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					r.Header.Set("HX-Request", "true")
					h.GetPaginatedWatchHistoryHandler(w, r)
				}
			},
			env: watchCountFails, wantCode: http.StatusInternalServerError,
			wantLevel: "ERROR", wantMsg: "failed to load watch history of profile %d: ", wantAttr: `"path":"/profile/path"`,
		},
		"edit, session renewal fails": {
			handler: func(h *identityaccesshttp.Handlers) http.HandlerFunc { return h.ProfileEditHandler },
			env:     env, cookieStore: unsavable, wantCode: http.StatusInternalServerError,
			wantLevel: "ERROR", wantMsg: "failed to renew session of profile %d: failed to save session: ", wantAttr: `"path":"/profile/path"`,
		},
	}
	for name, handler := range map[string]func(*identityaccesshttp.Handlers) http.HandlerFunc{
		"show":      func(h *identityaccesshttp.Handlers) http.HandlerFunc { return h.ProfileShowHandler },
		"edit page": func(h *identityaccesshttp.Handlers) http.HandlerFunc { return h.ProfileEditPageHandler },
		"edit":      func(h *identityaccesshttp.Handlers) http.HandlerFunc { return h.ProfileEditHandler },
	} {
		tests[name+", database failure"] = testCase{
			handler: handler, env: databaseDown, wantCode: http.StatusInternalServerError,
			wantLevel: "ERROR", wantMsg: "failed to load profile %d: ", wantAttr: `"path":"/profile/path"`,
		}
		tests[name+", unreadable session"] = testCase{
			handler: handler, env: env, cookieStore: unreadable, wantCode: http.StatusInternalServerError,
			wantLevel: "ERROR", wantMsg: "failed to read session: ", wantAttr: `"path":"/profile/path"`,
		}
		tests[name+", missing profile"] = testCase{
			handler: handler, env: env, profileID: missingID, wantCode: http.StatusSeeOther,
			wantLevel: "ERROR", wantMsg: "session has no usable profile, logging user out", wantAttr: `"error":"failed to load profile %d: `,
		}
		tests[name+", undecodable cookie"] = testCase{
			handler: handler, env: env, garbage: true, wantCode: http.StatusSeeOther,
		}
	}

	i := 0
	for name, tc := range tests {
		i++
		email := fmt.Sprintf("ingrid%d@example.com", i)
		profile := env.createProfile(t, email)

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			profileID := cmp.Or(tc.profileID, profile.ID)
			form := url.Values{
				"firstName": {"Ingrid"}, "lastName": {"Bergman"}, "email": {email},
				"currentPassword": {profileEditPassword}, "newPassword": {"1NewPassword"}, "confirmPassword": {"1NewPassword"},
			}
			login := httptest.NewRecorder()
			err := env.sessionStore.SetProfileSessionValues(ctx, login, httptest.NewRequest(http.MethodPost, "/login", nil), profile.Account.ID, 1, profileID, "Ingrid Bergman", email)
			testhelpers.Ok(t, err, "failed to create session")
			cookie := login.Result().Cookies()[0]
			if tc.garbage {
				cookie.Value = "stale*cookie"
			}
			req := httptest.NewRequest(http.MethodPost, "/profile/path", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(cookie)

			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			env := *tc.env
			env.sessionStore = newTestSessionStore(web.NewSessionAccessor(cmp.Or(tc.cookieStore, env.cookieStore), logger), &fakeRevoker{})
			rec := httptest.NewRecorder()
			tc.handler(env.newHandlers(t, logger))(rec, req)

			testhelpers.Equals(t, tc.wantCode, rec.Code)
			logs := buf.String()
			for _, secret := range []string{"example.com", "Ingrid", "Bergman", profileEditPassword, "1NewPassword", cookie.Value} {
				testhelpers.Assert(t, !strings.Contains(logs, secret), "expected %q not to be logged, got %s", secret, logs)
			}
			if tc.garbage {
				testhelpers.Assert(t, !strings.Contains(logs, `"level":"ERROR"`), "expected no error records, got %s", logs)
				testhelpers.Assert(t, strings.Contains(logs, `"level":"INFO","msg":"could not decode existing session cookie`), "expected the reason to be logged, got %s", logs)
				return
			}

			var records []string
			for _, record := range recordsAboveDebug(logs) {
				// A successful password change is logged before the session is renewed.
				if !strings.Contains(record, `"msg":"req to update profile"`) && !strings.Contains(record, `"msg":"updated profile"`) {
					records = append(records, record)
				}
			}
			testhelpers.Assert(t, len(records) == 1, "expected one record of the failure, got %s", logs)
			for _, want := range []string{fmt.Sprintf(`"level":%q,"msg":"%s`, tc.wantLevel, tc.wantMsg), tc.wantAttr} {
				want = strings.ReplaceAll(want, "%d", strconv.Itoa(profileID))
				testhelpers.Assert(t, strings.Contains(records[0], want), "expected a record with %s, got %s", want, records[0])
			}
		})
	}
}

func TestAuthenticateMiddleware_LogsFailuresOnce(t *testing.T) {
	t.Parallel()

	env := newProfileEditEnv(t, "identityaccess_http_middleware_failure_logs_schema")
	profile := env.createProfile(t, "ingrid@example.com")
	const missingID = 999999

	unsavable := web.NewCookieStore([]byte("test-key"))
	unsavable.Codecs[0] = unsavableCodec{unsavable.Codecs[0]}

	noProfile := []string{
		`"level":"ERROR","msg":"session has no usable profile, logging user out"`,
		fmt.Sprintf(`"accountID":%d,"error":"failed to load profile %d: `, profile.Account.ID, missingID),
	}

	tests := map[string]struct {
		// sessionPool defaults to a working one.
		sessionPool *pgxpool.Pool
		profilePool *pgxpool.Pool
		cookieStore *sessions.CookieStore
		profileID   int
		// wantCalled is whether the request is still served, logged out.
		wantCalled bool
		// wantRecords has the parts of each expected record.
		wantRecords [][]string
	}{
		"session check fails": {
			sessionPool: newClosedPool(t), profilePool: env.connPool, cookieStore: env.cookieStore, profileID: profile.ID,
			wantRecords: [][]string{{fmt.Sprintf(`"level":"ERROR","msg":"failed to check whether the session of account %d is current: `, profile.Account.ID), `"path":"/some/path"`}},
		},
		// The session check succeeds, but the query for the profile fails.
		"database failure": {
			profilePool: newClosedPool(t), cookieStore: env.cookieStore, profileID: profile.ID,
			wantRecords: [][]string{{fmt.Sprintf(`"level":"ERROR","msg":"failed to load profile %d: `, profile.ID), `"path":"/some/path"`}},
		},
		"missing profile": {
			profilePool: env.connPool, cookieStore: env.cookieStore, profileID: missingID, wantCalled: true,
			wantRecords: [][]string{noProfile},
		},
		"missing profile, logout fails": {
			profilePool: env.connPool, cookieStore: unsavable, profileID: missingID, wantCalled: true,
			wantRecords: [][]string{noProfile, {`"level":"ERROR","msg":"failed to log user out"`, `failed to save session: `}},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			sessionStore := newTestSessionStore(web.NewSessionAccessor(tc.cookieStore, logger), &fakeRevoker{})
			renderer, err := web.NewRenderer(logger, sessionStore.SessionAccessor, env.loader)
			testhelpers.Ok(t, err, "failed to create renderer")

			middleware := identityaccesshttp.NewAuthMiddlewares(
				logger, sessionStore,
				&identityaccess.Authenticator{ProfileRepository: store.NewProfileRepository(cmp.Or(tc.sessionPool, env.connPool))},
				renderer,
				identityaccess.NewProfileService(store.NewProfileRepository(tc.profilePool), nil, &identityaccess.Authenticator{}),
				nil,
			)

			login := httptest.NewRecorder()
			err = env.sessionStore.SetProfileSessionValues(context.Background(), login, httptest.NewRequest(http.MethodPost, "/login", nil),
				profile.Account.ID, profile.Account.SessionVersion, tc.profileID, "Jane Doe", "ingrid@example.com")
			testhelpers.Ok(t, err, "failed to create session")

			called := false
			rec := httptest.NewRecorder()
			middleware.AuthenticateMiddleware()(func(http.ResponseWriter, *http.Request) { called = true })(rec, followUpRequest(http.MethodGet, "/some/path", login))

			testhelpers.Equals(t, tc.wantCalled, called)
			if !tc.wantCalled {
				assertServerError(t, rec, called)
			}
			logs := buf.String()
			records := recordsAboveDebug(logs)
			testhelpers.Assert(t, len(records) == len(tc.wantRecords), "expected %d records above debug level, got %s", len(tc.wantRecords), logs)
			for i, parts := range tc.wantRecords {
				for _, want := range parts {
					testhelpers.Assert(t, strings.Contains(records[i], want), "expected a record with %s, got %s", want, records[i])
				}
			}
			for _, secret := range []string{"ingrid@example.com", "Jane", "Doe"} {
				testhelpers.Assert(t, !strings.Contains(logs, secret), "expected %q not to be logged, got %s", secret, logs)
			}
		})
	}
}
