package identityaccess_test

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestLoginAttempts(t *testing.T) {
	t.Parallel()

	const (
		email  = "jane@example.com"
		window = identityaccess.FailedLoginWindow
	)

	type fixture struct {
		*identityaccess.LoginAttempts
		now time.Time
	}
	// fail counts n attempts, which must be allowed.
	fail := func(t *testing.T, f *fixture, email string, n int) {
		t.Helper()
		for i := range n {
			_, retryAfter := f.Start(email)
			testhelpers.Assert(t, retryAfter == 0, "expected attempt %d to be allowed, got a wait of %s", i+1, retryAfter)
		}
	}
	assertRefused := func(t *testing.T, f *fixture, email string, want time.Duration) {
		t.Helper()
		_, retryAfter := f.Start(email)
		testhelpers.Equals(t, want, retryAfter)
	}

	tests := map[string]func(t *testing.T, f *fixture){
		"refuses an email with too many failures only": func(t *testing.T, f *fixture) {
			fail(t, f, email, identityaccess.MaxFailedLogins)
			assertRefused(t, f, email, window)
			fail(t, f, "john@example.com", identityaccess.MaxFailedLogins)
		},
		"the window slides, and refusals do not extend the wait": func(t *testing.T, f *fixture) {
			fail(t, f, email, 1)
			f.now = f.now.Add(5 * time.Minute)
			fail(t, f, email, identityaccess.MaxFailedLogins-1)
			for range 20 {
				assertRefused(t, f, email, window-5*time.Minute)
			}
			f.now = f.now.Add(window - 5*time.Minute - 1)
			assertRefused(t, f, email, 1)

			// Only the first failure has expired.
			f.now = f.now.Add(1)
			fail(t, f, email, 1)
			assertRefused(t, f, email, 5*time.Minute)
			f.now = f.now.Add(5 * time.Minute)
			fail(t, f, email, identityaccess.MaxFailedLogins-1)
			assertRefused(t, f, email, window-5*time.Minute)
		},
		"clearing resets the count": func(t *testing.T, f *fixture) {
			f.Clear(email)
			fail(t, f, email, identityaccess.MaxFailedLogins)
			f.Clear(email)
			testhelpers.Equals(t, 0, f.Tracked())
			fail(t, f, email, identityaccess.MaxFailedLogins)
			assertRefused(t, f, email, window)
		},
		"an attempt that is taken back does not count": func(t *testing.T, f *fixture) {
			fail(t, f, email, identityaccess.MaxFailedLogins-1)
			for range 20 {
				takeBack, retryAfter := f.Start(email)
				testhelpers.Equals(t, time.Duration(0), retryAfter)
				takeBack()
			}
			fail(t, f, email, 1)
			assertRefused(t, f, email, window)

			takeBack, _ := f.Start("john@example.com")
			takeBack()
			testhelpers.Equals(t, 1, f.Tracked())
		},
		"taking back an attempt that no longer counts does nothing": func(t *testing.T, f *fixture) {
			takeBackCleared, _ := f.Start(email)
			f.Clear(email)
			takeBackCleared()
			// The new attempts have the same time as the cleared one.
			fail(t, f, email, identityaccess.MaxFailedLogins)
			takeBackCleared()
			assertRefused(t, f, email, window)

			takeBackExpired, _ := f.Start("john@example.com")
			f.now = f.now.Add(window)
			fail(t, f, "john@example.com", identityaccess.MaxFailedLogins)
			takeBackExpired()
			assertRefused(t, f, "john@example.com", window)

			// Only this attempt has expired, so its email is still tracked.
			takeBackExpired, _ = f.Start("joan@example.com")
			f.now = f.now.Add(5 * time.Minute)
			fail(t, f, "joan@example.com", 1)
			f.now = f.now.Add(window - 5*time.Minute)
			fail(t, f, "joan@example.com", identityaccess.MaxFailedLogins-1)
			takeBackExpired()
			assertRefused(t, f, "joan@example.com", 5*time.Minute)
		},
		"expired emails are removed": func(t *testing.T, f *fixture) {
			for i := range 100 {
				fail(t, f, strconv.Itoa(i), 1)
			}
			f.now = f.now.Add(window / 2)
			fail(t, f, "0", 1)
			f.now = f.now.Add(window / 2)
			fail(t, f, email, 1)
			testhelpers.Equals(t, 2, f.Tracked())
		},
		"a full table replaces the email with the oldest last attempt": func(t *testing.T, f *fixture) {
			fail(t, f, email, identityaccess.MaxFailedLogins)
			f.now = f.now.Add(time.Second)
			for i := range identityaccess.MaxTrackedKeys - 1 {
				fail(t, f, strconv.Itoa(i), 1)
			}
			testhelpers.Equals(t, identityaccess.MaxTrackedKeys, f.Tracked())
			// The refusal does not protect the email from being replaced.
			assertRefused(t, f, email, window-time.Second)

			fail(t, f, "john@example.com", identityaccess.MaxFailedLogins)
			testhelpers.Equals(t, identityaccess.MaxTrackedKeys, f.Tracked())
			fail(t, f, email, 1)
			testhelpers.Equals(t, identityaccess.MaxTrackedKeys, f.Tracked())
			assertRefused(t, f, "john@example.com", window)
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := &fixture{now: time.Now()}
			f.LoginAttempts = identityaccess.NewLoginAttempts(identityaccess.MaxFailedLogins, func() time.Time { return f.now })
			test(t, f)
		})
	}
}

func TestAuthenticator_Authenticate_LimitsFailures(t *testing.T) {
	t.Parallel()

	const (
		email    = "limited@example.com"
		password = "1Password"
	)

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "identityaccess_authenticator_limit_schema")
	repo := store.NewProfileRepository(connPool)
	seedProfile(ctx, t, connPool, email, []byte(password))
	seedProfile(ctx, t, connPool, "malformed@example.com", []byte("malformed"))
	logger := slog.New(slog.DiscardHandler)

	closedPool, err := pgxpool.New(ctx, "postgres://localhost/unused")
	testhelpers.Ok(t, err, "failed to create pool")
	closedPool.Close()
	brokenRepo := store.NewProfileRepository(closedPool)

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
	fail := func(t *testing.T, auth *identityaccess.Authenticator, email string, n int) {
		t.Helper()
		for i := range n {
			_, err := auth.Authenticate(ctx, logger, email, "wrong", netip.Prefix{})
			testhelpers.Assert(t, errors.Is(err, identityaccess.ErrInvalidCredentials), "expected invalid credentials for attempt %d, got %v", i+1, err)
		}
	}
	assertRefused := func(t *testing.T, auth *identityaccess.Authenticator, email string) {
		t.Helper()
		_, err := auth.Authenticate(ctx, logger, email, password, netip.Prefix{})
		var tooMany *identityaccess.TooManyFailedLoginsError
		testhelpers.Assert(t, errors.As(err, &tooMany), "expected too many failures, got %v", err)
		testhelpers.Assert(t, tooMany.RetryAfter > 0 && tooMany.RetryAfter <= identityaccess.FailedLoginWindow, "unexpected wait %s", tooMany.RetryAfter)
	}

	tests := map[string]func(t *testing.T){
		"refuses every form of the email before using the database": func(t *testing.T) {
			for _, email := range []string{email, "unknown@example.com"} {
				auth := identityaccess.NewAuthenticatorWithCompare(repo, comparePlain)
				fail(t, auth, email, identityaccess.MaxFailedLogins-1)
				fail(t, auth, " "+email+"\t", 1)

				auth.ProfileRepository = brokenRepo
				assertRefused(t, auth, email)
				assertRefused(t, auth, "\n"+email)
			}
		},
		"a login clears the count": func(t *testing.T) {
			auth := identityaccess.NewAuthenticatorWithCompare(repo, comparePlain)
			fail(t, auth, email, identityaccess.MaxFailedLogins-1)
			_, err := auth.Authenticate(ctx, logger, email, password, netip.Prefix{})
			testhelpers.Ok(t, err, "expected the login to succeed")
			fail(t, auth, email, identityaccess.MaxFailedLogins)
			assertRefused(t, auth, email)
		},
		"server errors do not count": func(t *testing.T) {
			auth := identityaccess.NewAuthenticatorWithCompare(brokenRepo, comparePlain)
			for _, tc := range []struct {
				repo  *store.ProfileRepository
				email string
			}{{brokenRepo, email}, {repo, "malformed@example.com"}} {
				auth.ProfileRepository = tc.repo
				for range identityaccess.MaxFailedLogins + 1 {
					_, err := auth.Authenticate(ctx, logger, tc.email, password, netip.Prefix{})
					var tooMany *identityaccess.TooManyFailedLoginsError
					testhelpers.Assert(t, err != nil && !errors.As(err, &tooMany) && !errors.Is(err, identityaccess.ErrInvalidCredentials), "expected a server error, got %v", err)
				}
			}
			fail(t, auth, email, identityaccess.MaxFailedLogins)
		},
		"parallel attempts do not exceed the limit": func(t *testing.T) {
			const refusals = 40

			// The password checks only end once all other attempts were refused.
			allRefused := make(chan struct{})
			auth := identityaccess.NewAuthenticatorWithCompare(repo, func([]byte, string) error {
				select {
				case <-allRefused:
				case <-time.After(30 * time.Second):
				}
				return bcrypt.ErrMismatchedHashAndPassword
			})

			errs := make(chan error)
			var wg sync.WaitGroup
			for range identityaccess.MaxFailedLogins + refusals {
				wg.Go(func() {
					_, err := auth.Authenticate(ctx, logger, email, "wrong", netip.Prefix{})
					errs <- err
				})
			}
			go func() {
				wg.Wait()
				close(errs)
			}()

			var unexpected []error
			refused, rejected := 0, 0
			for err := range errs {
				var tooMany *identityaccess.TooManyFailedLoginsError
				switch {
				case errors.As(err, &tooMany):
					refused++
					if refused == refusals {
						close(allRefused)
					}
				case errors.Is(err, identityaccess.ErrInvalidCredentials):
					rejected++
				default:
					unexpected = append(unexpected, err)
				}
			}
			testhelpers.Assert(t, len(unexpected) == 0, "unexpected errors %v", unexpected)
			testhelpers.Equals(t, refusals, refused)
			testhelpers.Equals(t, identityaccess.MaxFailedLogins, rejected)
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t)
		})
	}
}
