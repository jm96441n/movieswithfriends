package http_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/identityaccess"
	identityaccesshttp "github.com/jm96441n/movieswithfriends/identityaccess/http"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	partymgmtstore "github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

// signupTelemetry only supports counting signups.
type signupTelemetry struct{ metrics.TelemetryProvider }

func (signupTelemetry) IncreaseUserRegisteredCounter(context.Context, *slog.Logger) {}

type failingLinker struct{}

func (failingLinker) LinkInvitations(context.Context, pgx.Tx, int, string) error {
	return errors.New("linking failed")
}

func TestSignUpHandler_PendingInvitations(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "identityaccess_http_signup_invitations_schema")
	t.Cleanup(connPool.Close)

	logger := slog.New(slog.DiscardHandler)
	partyRepo := partymgmtstore.NewPartyRepository(connPool)
	partySvc := partymgmt.NewPartyService(logger, partyRepo)
	watcherSvc := partymgmt.NewWatcherService(partymgmtstore.NewWatcherRepository(connPool))
	invitationsRepo := partymgmtstore.NewInvitationsRepository(connPool)
	invitationsSvc := partymgmt.NewInvitationsService(invitationsRepo)

	var idOwner int
	err := connPool.QueryRow(ctx, "insert into profiles (first_name, last_name) values ('Olive', 'Test') returning id_profile").Scan(&idOwner)
	testhelpers.Ok(t, err, "failed to insert owner")
	for shortID, emails := range map[string][]string{
		"party1": {"ingrid@example.com", "Ingrid@Example.com"},
		"party2": {" INGRID@example.com "},
		"party3": {"sam@example.com"},
	} {
		idParty, err := partyRepo.CreateParty(ctx, idOwner, shortID, shortID)
		testhelpers.Ok(t, err, "failed to create party")
		for _, email := range emails {
			testhelpers.Ok(t, invitationsSvc.CreateInvite(ctx, watcherSvc, idParty, email), "failed to invite")
		}
	}

	signUp := func(linker identityaccess.InvitationLinker) *httptest.ResponseRecorder {
		cookieStore := web.NewCookieStore([]byte("test-key"))
		handlers := identityaccesshttp.NewHandlers(
			serverErrorRenderer{}, web.NewFlashMessager(logger, cookieStore), newTestSessionStore(web.NewSessionAccessor(cookieStore, logger), &fakeRevoker{}), nil,
			identityaccess.NewProfileService(store.NewProfileRepository(connPool), linker), nil, nil, signupTelemetry{}, logger,
		)
		form := url.Values{"email": {"ingrid@example.com"}, "password": {"1Password"}, "firstName": {"Ingrid"}, "lastName": {"Test"}}
		req := httptest.NewRequest(http.MethodPost, "/signup", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		handlers.SignUpHandler(rec, req)
		return rec
	}

	// A failure leaves no account behind, so that signing up again works.
	testhelpers.Equals(t, http.StatusInternalServerError, signUp(failingLinker{}).Code)
	testhelpers.Equals(t, 0, countAll(ctx, t, connPool, "accounts"))
	testhelpers.Equals(t, 1, countAll(ctx, t, connPool, "profiles"))

	rec := signUp(invitationsRepo)
	testhelpers.Equals(t, http.StatusSeeOther, rec.Code)
	testhelpers.Equals(t, "/login", rec.Header().Get("Location"))

	profile, err := store.NewProfileRepository(connPool).GetProfileByEmail(ctx, "ingrid@example.com")
	testhelpers.Ok(t, err, "failed to get the new profile")
	watcher, err := watcherSvc.NewWatcher(ctx, profile.ID)
	testhelpers.Ok(t, err, "failed to get watcher")
	parties, invited, err := watcher.GetPartiesAndInvitedParties(ctx, partySvc)
	testhelpers.Ok(t, err, "failed to get parties")
	testhelpers.Equals(t, 0, len(parties))

	// The party that sent two invitations is listed once, and accepting uses up both.
	names := map[string]partymgmt.Party{}
	for _, party := range invited {
		names[party.Name] = party
	}
	testhelpers.Equals(t, 2, len(invited))
	party, ok := names["party1"]
	testhelpers.Assert(t, ok, "expected an invitation to party1, got %v", names)
	_, ok = names["party2"]
	testhelpers.Assert(t, ok, "expected an invitation to party2, got %v", names)

	joined, err := party.AcceptInvite(ctx, logger, profile.ID)
	testhelpers.Ok(t, err, "failed to accept")
	testhelpers.Assert(t, joined, "expected to join the party")
	testhelpers.Equals(t, 2, countAll(ctx, t, connPool, "invitations"))
}

func TestSignUpHandler_FieldLengths(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := newProfileEditEnv(t, "identityaccess_http_signup_lengths_schema")
	handlers := env.newHandlers(t, slog.New(slog.DiscardHandler))

	// Signups have a time limit and hashing is slow, so they run one at a time to not slow each other down.
	for name, tc := range fieldLengthTests {
		t.Run(name, func(t *testing.T) {
			form := url.Values{
				"firstName": {"Jane"},
				"lastName":  {"Doe"},
				"email":     {strings.ReplaceAll(name, " ", "-") + "@example.com"},
				"password":  {"1Password"},
			}
			form.Set(tc.field, tc.value)

			req := httptest.NewRequest(http.MethodPost, "/signup", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec := httptest.NewRecorder()
			handlers.SignUpHandler(rec, req)

			got, err := store.NewProfileRepository(env.connPool).GetProfileByEmail(ctx, form.Get("email"))
			if tc.wantMessage != "" {
				assertTooLong(t, rec, tc.field, tc.wantMessage)
				testhelpers.Assert(t, errors.Is(err, store.ErrNoRecord), "expected no account, got error %v", err)
				return
			}

			testhelpers.Equals(t, http.StatusSeeOther, rec.Code)
			testhelpers.Ok(t, err, "failed to get the new profile")
			testhelpers.Equals(t, form.Get("firstName"), got.FirstName)
			testhelpers.Equals(t, form.Get("lastName"), got.LastName)
		})
	}
}

func TestSignUpHandler_RejectedFormKeepsValues(t *testing.T) {
	t.Parallel()

	const (
		accountExists = "An account exists with this email. Try logging in or resetting your password."
		inUse         = "This email address is already in use"
		malformed     = "Enter a valid email address, like name@example.com"
	)

	env := newProfileEditEnv(t, "identityaccess_http_signup_values_schema")
	handlers := env.newHandlers(t, slog.New(slog.DiscardHandler))
	env.createProfile(t, "taken@example.com")

	// Signups have a time limit and hashing is slow, so they run one at a time to not slow each other down.
	for name, tc := range map[string]struct {
		firstName, lastName, email, password string
		wantInvalid                          []string
		wantInUse                            bool
	}{
		"weak password": {
			firstName: "Jane", lastName: `O'Doe "JD" <b>`, email: "jane@example.com", password: "weak-secret",
			wantInvalid: []string{"password"},
		},
		"missing first name": {
			lastName: "Doe", email: "jane@example.com", password: "1Password",
			wantInvalid: []string{"firstName"},
		},
		"too long last name": {
			firstName: "Jane", lastName: strings.Repeat("a", 101), email: "jane@example.com", password: "1Password",
			wantInvalid: []string{"lastName"},
		},
		"email in use": {
			firstName: "Jane", lastName: "Doe", email: "Taken@example.com", password: "1Password",
			wantInvalid: []string{"email"}, wantInUse: true,
		},
		"malformed email": {
			firstName: "Jane", lastName: "Doe", email: "foo", password: "1Password",
			wantInvalid: []string{"email"},
		},
		"missing email": {
			firstName: "Jane", lastName: "Doe", password: "1Password",
			wantInvalid: []string{"email"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			form := url.Values{"firstName": {tc.firstName}, "lastName": {tc.lastName}, "email": {tc.email}, "password": {tc.password}}
			req := httptest.NewRequest(http.MethodPost, "/signup", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec := httptest.NewRecorder()
			handlers.SignUpHandler(rec, req)

			testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
			body := rec.Body.String()
			testhelpers.Equals(t, tc.wantInUse, strings.Contains(body, accountExists))
			testhelpers.Equals(t, tc.wantInUse, strings.Contains(body, inUse))
			if !tc.wantInUse {
				// The browser shows this message too, so it is there whether or not the email was the problem.
				testhelpers.Equals(t, malformed, elementText(t, body, "emailFeedback"))
			}
			testhelpers.Assert(t, !strings.Contains(body, tc.password), "expected the password not to be echoed")

			inputs := parseInputs(body)
			for _, field := range []string{"firstName", "lastName", "email", "password"} {
				want := form.Get(field)
				if field == "password" {
					want = ""
				}
				testhelpers.Equals(t, want, inputs[field]["value"])
				invalid := slices.Contains(strings.Fields(inputs[field]["class"]), "is-invalid")
				testhelpers.Equals(t, slices.Contains(tc.wantInvalid, field), invalid)
			}
		})
	}
}

func TestSignUpHandler_ClearedPasswordIsNotMarkedValid(t *testing.T) {
	t.Parallel()

	env := newProfileEditEnv(t, "identityaccess_http_signup_password_schema")
	handlers := env.newHandlers(t, slog.New(slog.DiscardHandler))

	for password, want := range map[string]struct{ class, describedBy string }{
		"1Password": {class: "form-control", describedBy: "passwordRules"},
		"weak":      {class: "form-control is-invalid", describedBy: "passwordFeedback passwordRules"},
	} {
		t.Run(password, func(t *testing.T) {
			form := url.Values{"firstName": {""}, "lastName": {"Doe"}, "email": {"jane@example.com"}, "password": {password}}
			req := httptest.NewRequest(http.MethodPost, "/signup", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec := httptest.NewRecorder()
			handlers.SignUpHandler(rec, req)

			testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
			inputs := parseInputs(rec.Body.String())
			testhelpers.Equals(t, want.class, strings.TrimSpace(inputs["password"]["class"]))
			testhelpers.Equals(t, want.describedBy, inputs["password"]["aria-describedby"])
			testhelpers.Equals(t, "firstNameFeedback", inputs["firstName"]["aria-describedby"])
		})
	}
}

func TestSignUpHandler_PasswordLength(t *testing.T) {
	t.Parallel()

	env := newProfileEditEnv(t, "identityaccess_http_signup_password_length_schema")
	handlers := env.newHandlers(t, slog.New(slog.DiscardHandler))

	post := func(handler http.HandlerFunc, form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec
	}

	// Signups have a time limit and hashing is slow, so they run one at a time to not slow each other down.
	for name, tc := range map[string]struct {
		password string
		bytes    int
	}{
		"longest":             {password: strings.Repeat("aB3", 24), bytes: 72},
		"longest multi-byte":  {password: "aB34" + strings.Repeat("é", 34), bytes: 72},
		"too long":            {password: strings.Repeat("aB3", 24) + "a", bytes: 73},
		"too long multi-byte": {password: "aB345" + strings.Repeat("é", 34), bytes: 73},
	} {
		t.Run(name, func(t *testing.T) {
			testhelpers.Equals(t, tc.bytes, len(tc.password))

			email := strings.ReplaceAll(name, " ", "-") + "@example.com"
			rec := post(handlers.SignUpHandler, url.Values{
				"firstName": {"Jane"}, "lastName": {"Doe"}, "email": {email}, "password": {tc.password},
			})

			if tc.bytes > 72 {
				testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
				body := rec.Body.String()
				testhelpers.Equals(t, "form-control is-invalid", parseInputs(body)["password"]["class"])
				testhelpers.Assert(t, !strings.Contains(body, tc.password), "expected the password not to be echoed")
				return
			}
			testhelpers.Equals(t, http.StatusSeeOther, rec.Code)

			login := func(password string) *httptest.ResponseRecorder {
				return post(handlers.LoginHandler, url.Values{"email": {email}, "password": {password}})
			}
			right, wrong, longer := login(tc.password), login("1WrongPassword"), login(tc.password+"a")
			testhelpers.Equals(t, "/profile", right.Header().Get("Location"))
			testhelpers.Assert(t, wrong.Header().Get("Location") != "/profile", "expected a wrong password to be rejected")
			testhelpers.Equals(t, wrong.Code, longer.Code)
			testhelpers.Equals(t, wrong.Header().Get("Location"), longer.Header().Get("Location"))
		})
	}
}

func countAll(ctx context.Context, t *testing.T, conn *pgxpool.Pool, table string) int {
	t.Helper()

	var count int
	testhelpers.Ok(t, conn.QueryRow(ctx, "select count(*) from "+table).Scan(&count), "failed to count %s", table)
	return count
}
