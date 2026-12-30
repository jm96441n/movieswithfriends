package identityaccess_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	partymgmtstore "github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"golang.org/x/crypto/bcrypt"
)

func TestProfileUpdate_LimitsIncorrectPasswords(t *testing.T) {
	t.Parallel()

	const (
		schemaName = "identityaccess_current_password_limit_schema"
		email      = "guessed@example.com"
		password   = "1Password"
		limit      = identityaccess.MaxFailedLogins
		window     = identityaccess.FailedLoginWindow
	)

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	repo := store.NewProfileRepository(connPool)
	logger := slog.New(slog.DiscardHandler)

	// The stored passwords are not hashed, so that the test is fast.
	comparePlain := func(hash []byte, password string) error {
		switch string(hash) {
		case password:
			return nil
		case "malformed":
			return errors.New("malformed")
		}
		return bcrypt.ErrMismatchedHashAndPassword
	}

	type fixture struct {
		auth *identityaccess.Authenticator
		now  time.Time
		// checks counts the password checks.
		checks int
	}
	// update loads the profile again, as every request does.
	update := func(ctx context.Context, t *testing.T, f *fixture, email string, req identityaccess.ProfileUpdateReq) error {
		t.Helper()
		found, err := repo.GetProfileByEmail(context.Background(), email)
		testhelpers.Ok(t, err, "failed to find the profile")
		svc := identityaccess.NewProfileService(repo, partymgmtstore.NewInvitationsRepository(connPool), f.auth)
		profile, err := svc.GetProfileByID(context.Background(), found.ID)
		testhelpers.Ok(t, err, "failed to get the profile")
		return profile.Update(ctx, logger, req)
	}
	changeEmail := func(current string) identityaccess.ProfileUpdateReq {
		return identityaccess.ProfileUpdateReq{FirstName: "Jane", LastName: "Doe", Email: "new@example.com", CurrentPassword: current}
	}
	passwordError := func(t *testing.T, err error) error {
		t.Helper()
		var editErr *identityaccess.ProfileEditValidationError
		testhelpers.Assert(t, errors.As(err, &editErr), "expected a validation error, got %v", err)
		return editErr.PasswordError
	}
	fail := func(t *testing.T, f *fixture, n int) {
		t.Helper()
		for i := range n {
			err := passwordError(t, update(ctx, t, f, email, changeEmail("wrong")))
			testhelpers.Assert(t, errors.Is(err, identityaccess.ErrCurrentPasswordIncorrect), "expected an incorrect password for attempt %d, got %v", i+1, err)
		}
	}
	assertRefused := func(t *testing.T, f *fixture, retryAfter time.Duration) {
		t.Helper()
		checks := f.checks
		for _, current := range []string{password, "wrong"} {
			var tooMany *identityaccess.TooManyIncorrectPasswordsError
			err := passwordError(t, update(ctx, t, f, email, changeEmail(current)))
			testhelpers.Assert(t, errors.As(err, &tooMany), "expected too many failures, got %v", err)
			testhelpers.Equals(t, retryAfter, tooMany.RetryAfter)
		}
		testhelpers.Equals(t, checks, f.checks)
	}

	tests := map[string]func(t *testing.T, f *fixture){
		"refuses only the account, until the oldest failure expires": func(t *testing.T, f *fixture) {
			fail(t, f, 1)
			f.now = f.now.Add(time.Minute)
			fail(t, f, limit-1)
			assertRefused(t, f, window-time.Minute)

			testhelpers.Ok(t, update(ctx, t, f, "other@example.com", changeEmail(password)), "expected another account not to be limited")

			f.now = f.now.Add(window - time.Minute)
			fail(t, f, 1)
			assertRefused(t, f, time.Minute)
		},
		"names can be saved without a password while refused": func(t *testing.T, f *fixture) {
			fail(t, f, limit)
			req := identityaccess.ProfileUpdateReq{FirstName: "Janet", LastName: "Doe", Email: email}
			testhelpers.Ok(t, update(ctx, t, f, email, req), "failed to save the name")
			assertRefused(t, f, window)
		},
		"the correct password clears the count": func(t *testing.T, f *fixture) {
			fail(t, f, limit-1)
			testhelpers.Ok(t, update(ctx, t, f, email, changeEmail(password)), "failed to change the email")

			back := changeEmail(password)
			back.Email = email
			testhelpers.Ok(t, update(ctx, t, f, "new@example.com", back), "failed to change the email back")
			fail(t, f, limit)
			assertRefused(t, f, window)
		},
		"counts passwords sent with other invalid fields": func(t *testing.T, f *fixture) {
			invalid := func(current string) error {
				req := changeEmail(current)
				req.FirstName, req.NewPassword = "", "weak"
				return passwordError(t, update(ctx, t, f, email, req))
			}
			fail(t, f, limit-1)
			testhelpers.Ok(t, invalid(password), "expected the password to be correct")
			for range limit {
				err := invalid("wrong")
				testhelpers.Assert(t, errors.Is(err, identityaccess.ErrCurrentPasswordIncorrect), "expected an incorrect password, got %v", err)
			}
			assertRefused(t, f, window)
		},
		"a missing password does not count": func(t *testing.T, f *fixture) {
			for range limit + 1 {
				err := passwordError(t, update(ctx, t, f, email, changeEmail("")))
				testhelpers.Assert(t, errors.Is(err, identityaccess.ErrCurrentPasswordIsRequired), "expected a missing password, got %v", err)
			}
			fail(t, f, limit)
		},
		"server errors do not count": func(t *testing.T, f *fixture) {
			for range limit + 1 {
				err := update(ctx, t, f, "malformed@example.com", changeEmail(password))
				var editErr *identityaccess.ProfileEditValidationError
				testhelpers.Assert(t, err != nil && !errors.As(err, &editErr), "expected a server error, got %v", err)
			}
		},
		"logins are counted separately": func(t *testing.T, f *fixture) {
			fail(t, f, limit)
			_, err := f.auth.Authenticate(ctx, logger, email, password, netip.Prefix{})
			testhelpers.Ok(t, err, "expected the login to succeed")
			assertRefused(t, f, window)

			f.now = f.now.Add(window)
			for range limit + 1 {
				_, err = f.auth.Authenticate(ctx, logger, email, "wrong", netip.Prefix{})
			}
			var tooMany *identityaccess.TooManyFailedLoginsError
			testhelpers.Assert(t, errors.As(err, &tooMany), "expected too many failed logins, got %v", err)
			testhelpers.Ok(t, update(ctx, t, f, email, changeEmail(password)), "expected failed logins not to limit the form")
		},
	}

	// Subtests share the tables, so they run sequentially.
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })
			for email, stored := range map[string]string{email: password, "other@example.com": password, "malformed@example.com": "malformed"} {
				seedProfile(ctx, t, connPool, email, []byte(stored))
			}

			f := &fixture{now: time.Now()}
			f.auth = identityaccess.NewAuthenticatorWithCompare(repo, func(hash []byte, password string) error {
				f.checks++
				return comparePlain(hash, password)
			})
			f.auth.SetClock(func() time.Time { return f.now })
			test(t, f)
		})
	}

	t.Run("parallel requests share the limit, and the password checks with the logins", func(t *testing.T) {
		seedProfile(ctx, t, connPool, email, []byte(password))

		const refusals = 20
		slots := runtime.GOMAXPROCS(0)
		started := make(chan struct{}, slots)
		release, releaseGuesses := make(chan struct{}), make(chan struct{})
		f := &fixture{auth: identityaccess.NewAuthenticatorWithCompare(repo, func(hash []byte, _ string) error {
			if string(hash) == password {
				<-releaseGuesses
				return bcrypt.ErrMismatchedHashAndPassword
			}
			// The logins have no account, so they compare another hash.
			started <- struct{}{}
			<-release
			return bcrypt.ErrMismatchedHashAndPassword
		})}
		releaseAllGuesses := sync.OnceFunc(func() { close(releaseGuesses) })
		defer releaseAllGuesses()

		var logins sync.WaitGroup
		defer logins.Wait()
		releaseAll := sync.OnceFunc(func() { close(release) })
		defer releaseAll()
		for i := range slots {
			logins.Go(func() {
				_, _ = f.auth.Authenticate(ctx, logger, fmt.Sprintf("running%d@example.com", i), "wrong", netip.Prefix{})
			})
		}
		for range slots {
			select {
			case <-started:
			case <-time.After(30 * time.Second):
				t.Fatal("the logins did not check their passwords")
			}
		}

		// Giving up while waiting for the logins does not count.
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		for range limit + 1 {
			err := update(canceled, t, f, email, changeEmail("wrong"))
			testhelpers.Assert(t, errors.Is(err, context.Canceled), "expected to give up, got %v", err)
		}

		releaseAll()
		errs := make(chan error, limit+refusals)
		for range limit + refusals {
			go func() {
				// Sent even if update ends the goroutine by failing the test.
				var err error
				defer func() { errs <- err }()
				err = update(ctx, t, f, email, changeEmail("wrong"))
			}()
		}
		// The others are refused before any of the counted guesses has been checked.
		for range refusals {
			select {
			case err := <-errs:
				var tooMany *identityaccess.TooManyIncorrectPasswordsError
				testhelpers.Assert(t, errors.As(passwordError(t, err), &tooMany), "expected too many failures, got %v", err)
			case <-time.After(30 * time.Second):
				t.Fatal("too many guesses are being checked")
			}
		}
		releaseAllGuesses()
		for range limit {
			err := passwordError(t, <-errs)
			testhelpers.Assert(t, errors.Is(err, identityaccess.ErrCurrentPasswordIncorrect), "expected an incorrect password, got %v", err)
		}
	})
}
