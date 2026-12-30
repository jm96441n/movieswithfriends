package identityaccess_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	partymgmtstore "github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"golang.org/x/crypto/bcrypt"
)

func TestSignupReq_Validate(t *testing.T) {
	testCases := map[string]struct {
		req  *identityaccess.SignupReq
		want error
	}{
		"validRequest": {
			req: &identityaccess.SignupReq{
				Email:     "email@email.com",
				Password:  "1Password",
				FirstName: "FirstName",
				LastName:  "Lastname",
			},
			want: nil,
		},
		"missingEmail": {
			req: &identityaccess.SignupReq{
				Email:     "",
				Password:  "1Password",
				FirstName: "FirstName",
				LastName:  "Lastname",
			},
			want: &identityaccess.SignupValidationError{EmailError: identityaccess.ErrEmptyEmail},
		},
		"missingPassword": {
			req: &identityaccess.SignupReq{
				Email:     "email@email.com",
				Password:  "",
				FirstName: "FirstName",
				LastName:  "Lastname",
			},
			want: &identityaccess.SignupValidationError{PasswordError: identityaccess.ErrPasswordTooShort},
		},
		"passwordTooShortAccented": {
			req: &identityaccess.SignupReq{
				Email:     "email@email.com",
				Password:  "1Passwé",
				FirstName: "FirstName",
				LastName:  "Lastname",
			},
			want: &identityaccess.SignupValidationError{PasswordError: identityaccess.ErrPasswordTooShort},
		},
		"passwordShortestAccented": {
			req: &identityaccess.SignupReq{
				Email:     "email@email.com",
				Password:  "1Passwéé",
				FirstName: "FirstName",
				LastName:  "Lastname",
			},
			want: nil,
		},
		"passwordTooShortEmoji": {
			req: &identityaccess.SignupReq{
				Email:     "email@email.com",
				Password:  "1Pa🎬🎬🎬🎬",
				FirstName: "FirstName",
				LastName:  "Lastname",
			},
			want: &identityaccess.SignupValidationError{PasswordError: identityaccess.ErrPasswordTooShort},
		},
		"passwordShortestEmoji": {
			req: &identityaccess.SignupReq{
				Email:     "email@email.com",
				Password:  "1Pa🎬🎬🎬🎬🎬",
				FirstName: "FirstName",
				LastName:  "Lastname",
			},
			want: nil,
		},
		// NUL and invalid UTF-8 are allowed, and each invalid byte counts as one character.
		"passwordTooShortInvalidUTF8": {
			req: &identityaccess.SignupReq{
				Email:     "email@email.com",
				Password:  "1Pa\x00\xff\xff\xff",
				FirstName: "FirstName",
				LastName:  "Lastname",
			},
			want: &identityaccess.SignupValidationError{PasswordError: identityaccess.ErrPasswordTooShort},
		},
		"passwordShortestInvalidUTF8": {
			req: &identityaccess.SignupReq{
				Email:     "email@email.com",
				Password:  "1Pa\x00\xff\xff\xff\xff",
				FirstName: "FirstName",
				LastName:  "Lastname",
			},
			want: nil,
		},
		"passwordMissingNumber": {
			req: &identityaccess.SignupReq{
				Email:     "email@email.com",
				Password:  "Password",
				FirstName: "FirstName",
				LastName:  "Lastname",
			},
			want: &identityaccess.SignupValidationError{PasswordError: identityaccess.ErrPasswordMissingNumber},
		},
		"passwordMissingUppercase": {
			req: &identityaccess.SignupReq{
				Email:     "email@email.com",
				Password:  "1password",
				FirstName: "FirstName",
				LastName:  "Lastname",
			},
			want: &identityaccess.SignupValidationError{PasswordError: identityaccess.ErrPasswordMissingUppercaseChar},
		},
		"missingFirstName": {
			req: &identityaccess.SignupReq{
				Email:     "email@email.com",
				Password:  "1Password",
				FirstName: "",
				LastName:  "Lastname",
			},
			want: &identityaccess.SignupValidationError{FirstNameError: identityaccess.ErrMissingFirstName},
		},
		"missingLastName": {
			req: &identityaccess.SignupReq{
				Email:     "email@email.com",
				Password:  "1Password",
				FirstName: "FirstName",
				LastName:  "",
			},
			want: &identityaccess.SignupValidationError{LastNameError: identityaccess.ErrMissingLastName},
		},
		"longestValues": {
			req: &identityaccess.SignupReq{
				Email:     strings.Repeat("a", 88) + "@example.com",
				Password:  "1Password",
				FirstName: strings.Repeat("a", 100),
				LastName:  strings.Repeat("é", 100),
			},
			want: nil,
		},
		"tooLongValues": {
			req: &identityaccess.SignupReq{
				Email:     strings.Repeat("a", 89) + "@example.com",
				Password:  "1Password",
				FirstName: strings.Repeat("a", 101),
				LastName:  strings.Repeat("é", 101),
			},
			want: &identityaccess.SignupValidationError{
				EmailError:     identityaccess.ErrEmailTooLong,
				FirstNameError: identityaccess.ErrFirstNameTooLong,
				LastNameError:  identityaccess.ErrLastNameTooLong,
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(tt *testing.T) {
			tt.Parallel()
			err := tc.req.Validate(context.Background())

			testhelpers.Assert(t, errors.Is(err, tc.want), "expected %v, got %v", tc.want, err)

			if err != nil {
				got := &identityaccess.SignupValidationError{}
				want := &identityaccess.SignupValidationError{}
				testhelpers.Assert(t, errors.As(err, &got), "expected %v, got %v", tc.want, got)
				testhelpers.Assert(t, errors.As(tc.want, &want), "expected %v, got %v", tc.want, want)

				testhelpers.Assert(t, errors.Is(got.EmailError, want.EmailError), "expected %v, got %v", want.EmailError, got.EmailError)
				testhelpers.Assert(t, errors.Is(got.PasswordError, want.PasswordError), "expected %v, got %v", want.PasswordError, got.PasswordError)
				testhelpers.Assert(t, errors.Is(got.FirstNameError, want.FirstNameError), "expected %v, got %v", want.FirstNameError, got.FirstNameError)
				testhelpers.Assert(t, errors.Is(got.LastNameError, want.LastNameError), "expected %v, got %v", want.LastNameError, got.LastNameError)
			}
		})
	}
}

func TestAuthenticator_Authenticate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	schemaName := "identityaccess_authenticator_authenticate_schema"
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)

	t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })
	existingUserEmail := "email@email.com"
	existingUserPassword := "1Password"
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(existingUserPassword), bcrypt.DefaultCost)

	testhelpers.Ok(t, err, "failed to generate password hash")

	seedProfile(ctx, t, connPool, existingUserEmail, hashedPassword)
	seedProfile(ctx, t, connPool, identityaccess.NormalizeEmail("JOSÉ@example.com"), hashedPassword)

	// Passwords like this one were accepted when their length was counted in bytes.
	shortPassword := "1Passwé"
	hashedShortPassword, err := bcrypt.GenerateFromPassword([]byte(shortPassword), bcrypt.DefaultCost)
	testhelpers.Ok(t, err, "failed to generate password hash")
	seedProfile(ctx, t, connPool, "short@example.com", hashedShortPassword)

	authenticator := &identityaccess.Authenticator{
		ProfileRepository: store.NewProfileRepository(connPool),
	}

	testCases := map[string]struct {
		expectedErr error
		email       string
		password    string
	}{
		"accountIsAuthenticated": {
			expectedErr: nil,
			email:       existingUserEmail,
			password:    existingUserPassword,
		},
		"existingPasswordIsShorterThanTheMinimum": {
			email:    "short@example.com",
			password: shortPassword,
		},
		"emailInOtherCaseWithSpaces": {
			email:    " EMAIL@Email.com\t",
			password: existingUserPassword,
		},
		"nonASCIIEmail": {
			email:    "JOSÉ@Example.com",
			password: existingUserPassword,
		},
		"nonASCIIEmailInOtherCase": {
			expectedErr: identityaccess.ErrInvalidCredentials,
			email:       "josé@example.com",
			password:    existingUserPassword,
		},
		"emailDoesNotExist": {
			expectedErr: identityaccess.ErrInvalidCredentials,
			email:       "none@email.com",
			password:    existingUserPassword,
		},
		"passwordIsIncorrect": {
			expectedErr: identityaccess.ErrInvalidCredentials,
			email:       existingUserEmail,
			password:    "wrongPassword",
		},
	}

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	for name, tc := range testCases {
		t.Run(name, func(tt *testing.T) {
			_, err := authenticator.Authenticate(ctx, logger, tc.email, tc.password, netip.Prefix{})
			testhelpers.Assert(t, errors.Is(err, tc.expectedErr), "expected %v, got %v", tc.expectedErr, err)
		})
	}
}

// An unknown email must cost as much time as an incorrect password, or the response time reveals which emails have an account.
func TestAuthenticator_Authenticate_ComparesPasswordForUnknownEmail(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "identityaccess_authenticator_unknown_email_schema")
	repo := store.NewProfileRepository(connPool)
	logger := slog.New(slog.DiscardHandler)

	svc := identityaccess.NewProfileService(repo, partymgmtstore.NewInvitationsRepository(connPool), &identityaccess.Authenticator{})
	_, err := svc.CreateProfile(ctx, logger, identityaccess.SignupReq{
		Email: "known@example.com", Password: "1Password", FirstName: "Jane", LastName: "Doe",
	}, netip.Prefix{})
	testhelpers.Ok(t, err, "failed to sign up")
	known, err := repo.GetProfileByEmail(ctx, "known@example.com")
	testhelpers.Ok(t, err, "failed to get the new profile")

	t.Run("dummy hash costs as much as a real one", func(t *testing.T) {
		want, err := bcrypt.Cost(known.AccountPassword)
		testhelpers.Ok(t, err, "failed to read the cost of the stored hash")
		got, err := bcrypt.Cost([]byte(identityaccess.DummyPasswordHash))
		testhelpers.Ok(t, err, "failed to read the cost of the dummy hash")
		testhelpers.Equals(t, want, got)
	})

	type comparison struct{ hash, password string }

	for name, password := range map[string]string{
		"incorrect password": "wrongPassword1",
		"empty password":     "",
		"too long password":  strings.Repeat("a", identityaccess.MaxPasswordBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			for email, hash := range map[string]string{
				"known@example.com":   string(known.AccountPassword),
				"unknown@example.com": identityaccess.DummyPasswordHash,
			} {
				var got []comparison
				authenticator := identityaccess.NewAuthenticatorWithCompare(repo, func(hash []byte, password string) error {
					got = append(got, comparison{string(hash), password})
					return bcrypt.ErrMismatchedHashAndPassword
				})

				_, err := authenticator.Authenticate(ctx, logger, email, password, netip.Prefix{})
				testhelpers.Assert(t, errors.Is(err, identityaccess.ErrInvalidCredentials), "expected invalid credentials for %s, got %v", email, err)
				testhelpers.Equals(t, []comparison{{hash, password}}, got)
			}
		})
	}

	t.Run("password that matches the dummy hash is rejected", func(t *testing.T) {
		authenticator := identityaccess.NewAuthenticatorWithCompare(repo, func([]byte, string) error { return nil })

		profile, err := authenticator.Authenticate(ctx, logger, "unknown@example.com", "1Password", netip.Prefix{})
		testhelpers.Assert(t, err == identityaccess.ErrInvalidCredentials, "expected plain invalid credentials, got %v", err)
		testhelpers.Assert(t, profile == nil, "expected no profile, got %v", profile)
	})
}

func TestAuthenticator_Authenticate_MalformedStoredPassword(t *testing.T) {
	t.Parallel()

	const password = "1Password"

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "identityaccess_authenticator_malformed_password_schema")
	t.Cleanup(connPool.Close)
	authenticator := &identityaccess.Authenticator{ProfileRepository: store.NewProfileRepository(connPool)}

	for name, tc := range malformedStoredPasswords {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			email := strings.ReplaceAll(name, " ", "-") + "@example.com"
			seedProfile(ctx, t, connPool, email, []byte(tc.stored))

			var buf bytes.Buffer
			_, err := authenticator.Authenticate(ctx, slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})), email, password, netip.Prefix{})
			if err == nil {
				t.Fatal("expected an error")
			}
			if errors.Is(err, identityaccess.ErrInvalidCredentials) {
				t.Errorf("expected an unexpected error, got invalid credentials: %v", err)
			}
			testhelpers.Equals(t, "", buf.String())

			// Callers log the returned error, so it must be safe to log.
			for _, secret := range []string{password, tc.stored, tc.leak} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("returned error contains %q: %v", secret, err)
				}
			}
		})
	}
}

func TestIsSessionCurrent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	schemaName := "identityaccess_authenticator_is_session_current_schema"
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)

	t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })
	existingUserEmail := "email@email.com"
	existingUserPassword := "1Password"
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(existingUserPassword), bcrypt.DefaultCost)

	testhelpers.Ok(t, err, "failed to generate password hash")

	existingAccountID := seedProfile(ctx, t, connPool, existingUserEmail, hashedPassword)

	authenticator := &identityaccess.Authenticator{
		ProfileRepository: store.NewProfileRepository(connPool),
	}

	testCases := map[string]struct {
		want           bool
		accountID      int
		sessionVersion int
		sessionID      string
	}{
		"currentVersion": {
			want:           true,
			accountID:      existingAccountID,
			sessionVersion: 1,
		},
		"revokedSession": {
			want:           false,
			accountID:      existingAccountID,
			sessionVersion: 1,
			sessionID:      "revoked",
		},
		"otherVersion": {
			want:           false,
			accountID:      existingAccountID,
			sessionVersion: 2,
		},
		"accountDoesNotExist": {
			want:           false,
			accountID:      0,
			sessionVersion: 1,
		},
	}

	err = authenticator.RevokeSession(ctx, slog.New(slog.DiscardHandler), "revoked", time.Now().Add(time.Hour))
	testhelpers.Ok(t, err, "failed to revoke session")

	for name, tc := range testCases {
		t.Run(name, func(tt *testing.T) {
			got, err := authenticator.IsSessionCurrent(ctx, tc.accountID, tc.sessionVersion, tc.sessionID)
			testhelpers.Ok(t, err, "expected not error, got %v", err)
			testhelpers.Assert(t, got == tc.want, "expected %v, got %v", tc.want, got)
		})
	}
}

func TestRevokeSession(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	schemaName := "identityaccess_revoke_session_schema"
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	t.Cleanup(connPool.Close)

	authenticator := &identityaccess.Authenticator{ProfileRepository: store.NewProfileRepository(connPool)}
	logger := slog.New(slog.DiscardHandler)
	now := time.Now().Truncate(time.Second)

	revoke := func(sessionID string, expiresAt time.Time) {
		t.Helper()
		testhelpers.Ok(t, authenticator.RevokeSession(ctx, logger, sessionID, expiresAt), "failed to revoke session")
	}
	stored := func() map[string]time.Time {
		t.Helper()
		rows, err := connPool.Query(ctx, "SELECT session_id_hash, expires_at FROM revoked_sessions")
		testhelpers.Ok(t, err, "failed to query revoked sessions")
		got := map[string]time.Time{}
		var hash []byte
		var expiresAt time.Time
		_, err = pgx.ForEachRow(rows, []any{&hash, &expiresAt}, func() error {
			got[string(hash)] = expiresAt.UTC()
			return nil
		})
		testhelpers.Ok(t, err, "failed to read revoked sessions")
		return got
	}
	hash := func(sessionID string) string {
		sum := sha256.Sum256([]byte(sessionID))
		return string(sum[:])
	}

	_, err := connPool.Exec(ctx, "INSERT INTO revoked_sessions (session_id_hash, expires_at) VALUES ($1, $2)", []byte(hash("expired")), now.Add(-time.Minute))
	testhelpers.Ok(t, err, "failed to insert expired revocation")

	revoke("first", now.Add(time.Hour))
	revoke("second", now.Add(2*time.Hour))
	testhelpers.Equals(t, map[string]time.Time{
		hash("first"):  now.Add(time.Hour).UTC(),
		hash("second"): now.Add(2 * time.Hour).UTC(),
	}, stored())

	// Revoking again extends the revocation, but never shortens it.
	revoke("first", now.Add(3*time.Hour))
	revoke("second", now.Add(time.Hour))
	testhelpers.Equals(t, map[string]time.Time{
		hash("first"):  now.Add(3 * time.Hour).UTC(),
		hash("second"): now.Add(2 * time.Hour).UTC(),
	}, stored())
}

func seedProfile(ctx context.Context, t *testing.T, connPool *pgxpool.Pool, email string, hashedPassword []byte) int {
	t.Helper()

	var accountID int
	err := connPool.QueryRow(ctx, "INSERT INTO accounts (email, password) VALUES ($1, $2) RETURNING id_account", email, hashedPassword).Scan(&accountID)
	testhelpers.Ok(t, err, "failed to insert account")

	_, err = connPool.Exec(ctx, "INSERT INTO profiles (first_name, last_name, id_account) VALUES ($1, $2, $3)", "name", "name", accountID)
	testhelpers.Ok(t, err, "failed to insert account")

	return accountID
}
