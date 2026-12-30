package http_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/exaring/otelpgx"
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
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// signUpTestTimeout replaces the time limit of signups, because hashing with the race detector on a busy machine can take
// longer than the real one.
const signUpTestTimeout = time.Minute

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

	logger := slog.New(slog.NewTextHandler(t.Output(), nil))
	partyRepo := partymgmtstore.NewPartyRepository(connPool)
	partySvc := partymgmt.NewPartyService(partyRepo)
	watcherSvc := partymgmt.NewWatcherService(partymgmtstore.NewWatcherRepository(connPool))
	invitationsRepo := partymgmtstore.NewInvitationsRepository(connPool)
	invitationsSvc := partymgmt.NewInvitationsService(invitationsRepo)

	var idOwner int
	err := connPool.QueryRow(ctx, "insert into profiles (first_name, last_name) values ('Olive', 'Test') returning id_profile").Scan(&idOwner)
	testhelpers.Ok(t, err, "failed to insert owner")
	for shortID, emails := range map[string][]string{
		"party1": {"Ingrid@Example.com"},
		"party2": {" INGRID@example.com "},
		"party3": {"sam@example.com"},
	} {
		idParty, err := partyRepo.CreateParty(ctx, idOwner, shortID, shortID)
		testhelpers.Ok(t, err, "failed to create party")
		for _, email := range emails {
			_, err := invitationsSvc.CreateInvite(ctx, idParty, email)
			testhelpers.Ok(t, err, "failed to invite")
		}
		if shortID == "party1" {
			testhelpers.InsertInvitation(ctx, t, connPool, idParty, nil, "ingrid@example.com")
		}
	}

	signUp := func(linker identityaccess.InvitationLinker) *httptest.ResponseRecorder {
		cookieStore := web.NewCookieStore([]byte("test-key"))
		handlers := identityaccesshttp.NewHandlers(
			serverErrorRenderer{logger: logger}, web.NewFlashMessager(logger, cookieStore), newTestSessionStore(web.NewSessionAccessor(cookieStore, logger), &fakeRevoker{}), nil,
			identityaccess.NewProfileService(store.NewProfileRepository(connPool), linker, &identityaccess.Authenticator{}), nil, nil, signupTelemetry{}, logger,
		)
		handlers.SignUpTimeout = signUpTestTimeout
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

	// The party with two invitations, which older versions created, is listed once, and accepting uses up both.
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

func TestSignUpHandler_LogsProfileIDInsteadOfNameAndEmail(t *testing.T) {
	t.Parallel()

	env := newProfileEditEnv(t, "identityaccess_http_signup_logs_schema")
	var buf bytes.Buffer
	handlers := env.newHandlers(t, slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))

	form := url.Values{"firstName": {"Ingrid"}, "lastName": {"Bergman"}, "email": {"new@example.com"}, "password": {"1Password"}}
	req := httptest.NewRequest(http.MethodPost, "/signup", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handlers.SignUpHandler(rec, req)

	testhelpers.Assert(t, rec.Code == http.StatusSeeOther, "expected status %d, got %d and log %s", http.StatusSeeOther, rec.Code, buf.String())
	profile, err := store.NewProfileRepository(env.connPool).GetProfileByEmail(context.Background(), "new@example.com")
	testhelpers.Ok(t, err, "failed to get the new profile")

	want := fmt.Sprintf(`"msg":"successfully signed up user","handler":"SignUpHandler","profileID":%d}`, profile.ID)
	testhelpers.Assert(t, strings.Contains(buf.String(), want), "expected a record with %s, got %s", want, buf.String())
	for field := range form {
		testhelpers.Assert(t, !strings.Contains(buf.String(), form.Get(field)), "expected the %s not to be logged, got %s", field, buf.String())
	}
}

func TestSignUpHandler_LogsFailuresOnce(t *testing.T) {
	t.Parallel()

	env := newProfileEditEnv(t, "identityaccess_http_signup_failure_logs_schema")
	env.createProfile(t, "taken@example.com")
	withService := func(connPool *pgxpool.Pool, linker identityaccess.InvitationLinker) *profileEditEnv {
		broken := *env
		broken.profileSvc = identityaccess.NewProfileService(store.NewProfileRepository(connPool), linker, &identityaccess.Authenticator{})
		return &broken
	}
	form := func(email string) url.Values {
		return url.Values{"firstName": {"Ingrid"}, "lastName": {"Bergman"}, "email": {email}, "password": {"1Password"}}
	}

	for name, tc := range map[string]struct {
		env      *profileEditEnv
		body     string
		wantCode int
		// wantRejected is the debug record of a user error, and wantError the start of the only record of an unexpected one.
		wantRejected, wantError string
	}{
		"email in use": {
			env: env, body: form("taken@example.com").Encode(), wantCode: http.StatusBadRequest,
			wantRejected: "signup rejected: email exists for account",
		},
		"malformed email": {
			env: env, body: form("malformed.example.com").Encode(), wantCode: http.StatusBadRequest,
			wantRejected: "signup rejected: invalid request",
		},
		"database failure": {
			env: withService(newClosedPool(t), nil), body: form("ingrid@example.com").Encode(), wantCode: http.StatusInternalServerError,
			wantError: "failed to sign up: failed to create account: ",
		},
		"linking failure": {
			env: withService(env.connPool, failingLinker{}), body: form("ingrid@example.com").Encode(), wantCode: http.StatusInternalServerError,
			wantError: "failed to sign up: failed to create account: failed to link invitations: ",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			handlers := tc.env.newHandlers(t, slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
			req := httptest.NewRequest(http.MethodPost, "/signup", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec := httptest.NewRecorder()
			handlers.SignUpHandler(rec, req)

			logs := buf.String()
			testhelpers.Assert(t, rec.Code == tc.wantCode, "expected status %d, got %d and log %s", tc.wantCode, rec.Code, logs)
			for _, secret := range []string{"example.com", "Ingrid", "Bergman", "1Password"} {
				testhelpers.Assert(t, !strings.Contains(logs, secret), "expected %q not to be logged, got %s", secret, logs)
			}
			records := recordsAboveDebug(logs)
			if tc.wantRejected != "" {
				testhelpers.Assert(t, len(records) == 0, "expected no records above debug level, got %s", logs)
				testhelpers.Equals(t, 1, strings.Count(logs, "signup rejected: "))
				testhelpers.Equals(t, 1, strings.Count(logs, `"level":"DEBUG","msg":"`+tc.wantRejected+`"`))
				return
			}
			testhelpers.Assert(t, len(records) == 1, "expected one record above debug level, got %s", logs)
			testhelpers.Assert(t, strings.Contains(records[0], `"level":"ERROR","msg":"`+tc.wantError), "expected an error record with %q, got %s", tc.wantError, records[0])
		})
	}
}

// TestLoginAndSignUp_SpansOmitEmailAndName traces queries like the app does. Postgres puts the email in the detail of a
// unique violation, which must not reach the span either.
func TestLoginAndSignUp_SpansOmitEmailAndName(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := newProfileEditEnv(t, "identityaccess_http_spans_schema")
	env.createProfile(t, "taken@example.com")

	exporter := tracetest.NewInMemoryExporter()
	provider := trace.NewTracerProvider(trace.WithSyncer(exporter))
	cfg := env.connPool.Config()
	cfg.ConnConfig.Tracer = otelpgx.NewTracer(otelpgx.WithTracerProvider(provider))
	tracedPool, err := pgxpool.NewWithConfig(ctx, cfg)
	testhelpers.Ok(t, err, "failed to create traced pool")
	t.Cleanup(tracedPool.Close)
	env.connPool = tracedPool
	env.profileSvc = identityaccess.NewProfileService(store.NewProfileRepository(tracedPool), partymgmtstore.NewInvitationsRepository(tracedPool), &identityaccess.Authenticator{})
	handlers := env.newHandlers(t, slog.New(slog.NewTextHandler(t.Output(), nil)))

	for _, tc := range []struct {
		handler         http.HandlerFunc
		email, password string
		wantCode        int
	}{
		{handlers.SignUpHandler, "taken@example.com", "1Password", http.StatusBadRequest},
		{handlers.SignUpHandler, "new@example.com", "1Password", http.StatusSeeOther},
		{handlers.LoginHandler, "unknown@example.com", "1Password", http.StatusSeeOther},
		{handlers.LoginHandler, "new@example.com", "1WrongPassword", http.StatusSeeOther},
		{handlers.LoginHandler, "new@example.com", "1Password", http.StatusSeeOther},
	} {
		form := url.Values{"firstName": {"Ingrid"}, "lastName": {"Bergman"}, "email": {tc.email}, "password": {tc.password}}
		spanCtx, span := provider.Tracer("test").Start(ctx, "request")
		req := httptest.NewRequestWithContext(spanCtx, http.MethodPost, "/", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		tc.handler(rec, req)
		span.End()
		testhelpers.Equals(t, tc.wantCode, rec.Code)
	}

	// The handlers only cause a unique violation when an email is taken at the same time, so this causes one directly.
	spanCtx, span := provider.Tracer("test").Start(ctx, "violation")
	_, err = tracedPool.Exec(spanCtx, "insert into accounts (email, password) values ($1, 'password')", "taken@example.com")
	span.End()
	testhelpers.Assert(t, err != nil, "expected a unique violation")

	var spans strings.Builder
	for _, span := range exporter.GetSpans() {
		fmt.Fprintf(&spans, "%s %v %v", span.Name, span.Attributes, span.Status)
		for _, event := range span.Events {
			fmt.Fprintf(&spans, " %s %v", event.Name, event.Attributes)
		}
		spans.WriteString("\n")
	}
	testhelpers.Assert(t, strings.Contains(spans.String(), "unique_email_addresses"), "expected the unique violation to be recorded, got %s", spans.String())
	for _, secret := range []string{"example.com", "Ingrid", "Bergman", "1Password", "1WrongPassword"} {
		testhelpers.Assert(t, !strings.Contains(spans.String(), secret), "expected no span to contain %q, got %s", secret, spans.String())
	}
}

func TestSignUpHandler_FieldLengths(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	env := newProfileEditEnv(t, "identityaccess_http_signup_lengths_schema")
	handlers := env.newHandlers(t, slog.New(slog.NewTextHandler(t.Output(), nil)))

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
		accountExists = "An account exists with this email. Try logging in."
		inUse         = "This email address is already in use"
		malformed     = "Enter a valid email address, like name@example.com"
	)

	env := newProfileEditEnv(t, "identityaccess_http_signup_values_schema")
	handlers := env.newHandlers(t, slog.New(slog.NewTextHandler(t.Output(), nil)))
	env.createProfile(t, "taken@example.com")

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
	handlers := env.newHandlers(t, slog.New(slog.NewTextHandler(t.Output(), nil)))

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
	handlers := env.newHandlers(t, slog.New(slog.NewTextHandler(t.Output(), nil)))

	post := func(handler http.HandlerFunc, form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec
	}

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

func TestSignUpHandler_ShowsMessageOnceWithUndecodableCookie(t *testing.T) {
	t.Parallel()

	const message = "An account exists with this email. Try logging in."

	env := newProfileEditEnv(t, "identityaccess_http_signup_undecodable_schema")
	env.createProfile(t, "taken@example.com")
	logger := slog.New(slog.NewTextHandler(t.Output(), nil))
	handlers := env.newHandlers(t, logger)
	authenticate := identityaccesshttp.NewAuthMiddlewares(
		logger, env.sessionStore, nil, nil, nil, web.NewFlashMessager(logger, env.cookieStore),
	).AuthenticateMiddleware()

	form := url.Values{"firstName": {"Ingrid"}, "lastName": {"Bergman"}, "email": {"taken@example.com"}, "password": {"1Password"}}
	req := httptest.NewRequest(http.MethodPost, "/signup", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "stale*cookie"})
	rec := httptest.NewRecorder()
	authenticate(handlers.SignUpHandler)(rec, req)

	testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
	if got := strings.Count(rec.Body.String(), message); got != 1 {
		t.Errorf("expected the message once in the response to the signup, got it %d times", got)
	}

	// Browsers keep the last cookie of a response.
	cookies := rec.Result().Cookies()
	testhelpers.Assert(t, len(cookies) > 0, "expected the undecodable cookie to be replaced")
	next := httptest.NewRequest(http.MethodGet, "/login", nil)
	next.AddCookie(cookies[len(cookies)-1])
	nextRec := httptest.NewRecorder()
	authenticate(handlers.LoginShowHandler)(nextRec, next)

	testhelpers.Equals(t, http.StatusOK, nextRec.Code)
	if strings.Contains(nextRec.Body.String(), message) {
		t.Error("expected the message not to be shown again on the login page")
	}
	if len(cookies) != 1 {
		t.Errorf("expected one session cookie in the response to the signup, got %d", len(cookies))
	}
}

func TestSignUpHandler_LimitsSignupsPerClient(t *testing.T) {
	t.Parallel()

	const client = "203.0.113.7"

	env := newProfileEditEnv(t, "identityaccess_http_signup_client_limit_schema")
	env.createProfile(t, "taken@example.com")
	var buf bytes.Buffer
	handlers := env.newHandlers(t, slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	handlers.ClientIPHeader = clientIPHeader

	form := url.Values{"firstName": {"Ingrid"}, "lastName": {"Bergman"}, "email": {"taken@example.com"}, "password": {"1Password"}}
	signUp := func(clientIPs ...string) *httptest.ResponseRecorder {
		buf.Reset()
		req := httptest.NewRequest(http.MethodPost, "/signup", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, ip := range clientIPs {
			req.Header.Add(clientIPHeader, ip)
		}
		rec := httptest.NewRecorder()
		handlers.SignUpHandler(rec, req)
		return rec
	}
	assertNotLogged := func(secrets ...string) {
		t.Helper()
		for _, secret := range append(secrets, "example.com", "Ingrid", "Bergman", "1Password") {
			testhelpers.Assert(t, !strings.Contains(buf.String(), secret), "expected %q not to be logged, got %s", secret, buf.String())
		}
	}

	for range identityaccess.MaxSignupsPerClient {
		rec := signUp(client)
		testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
		testhelpers.Equals(t, "true", parseInputs(rec.Body.String())["email"]["aria-invalid"])
	}

	form.Set("email", "ingrid@example.com")
	rec := signUp(client)
	body := rec.Body.String()
	testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
	testhelpers.Equals(t, 1, strings.Count(body, "Too many signups from your network. Try again in 15 minutes."))
	// The message gets the focus instead of a field, because none is wrong.
	testhelpers.Equals(t, 1, strings.Count(body, "data-focus-on-load"))
	inputs := parseInputs(body)
	for _, field := range []string{"firstName", "lastName", "email", "password"} {
		want := form.Get(field)
		if field == "password" {
			want = ""
		}
		testhelpers.Equals(t, want, inputs[field]["value"])
		testhelpers.Equals(t, "form-control", strings.TrimSpace(inputs[field]["class"]))
	}
	records := recordsAboveDebug(buf.String())
	testhelpers.Assert(t, len(records) == 1, "expected one record above debug level, got %s", buf.String())
	testhelpers.Assert(t, strings.Contains(records[0], `"level":"WARN","msg":"signup refused: too many signups from the client network"`), "expected a warning, got %s", records[0])
	assertNotLogged(client)

	// Neither another client nor an unknown one is refused.
	testhelpers.Equals(t, http.StatusSeeOther, signUp("203.0.113.8").Code)
	form.Set("email", "greta@example.com")
	testhelpers.Equals(t, http.StatusSeeOther, signUp("secret-value").Code)
	records = recordsAboveDebug(buf.String())
	testhelpers.Assert(t, len(records) == 1 && strings.Contains(records[0], "the header is not an IP address"), "expected a warning about the header, got %s", buf.String())
	assertNotLogged("secret-value")
}
