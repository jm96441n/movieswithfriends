package identityaccess_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestAuthenticator_Authenticate_LimitsFailuresPerClient(t *testing.T) {
	t.Parallel()

	const (
		email    = "client@example.com"
		password = "1Password"
		window   = identityaccess.FailedLoginWindow
		limit    = identityaccess.MaxFailedLoginsPerClient
	)
	var (
		client      = netip.MustParsePrefix("203.0.113.7/32")
		otherClient = netip.MustParsePrefix("2001:db8::/64")
	)

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "identityaccess_authenticator_client_limit_schema")
	repo := store.NewProfileRepository(connPool)
	seedProfile(ctx, t, connPool, email, []byte(password))
	logger := slog.New(slog.DiscardHandler)

	closedPool, err := pgxpool.New(ctx, "postgres://localhost/unused")
	testhelpers.Ok(t, err, "failed to create pool")
	closedPool.Close()
	brokenRepo := store.NewProfileRepository(closedPool)

	type fixture struct {
		*identityaccess.Authenticator
		now    time.Time
		emails int
	}
	// fail makes n attempts, each with a new email, which must be allowed.
	fail := func(t *testing.T, f *fixture, client netip.Prefix, n int) {
		t.Helper()
		for i := range n {
			f.emails++
			_, err := f.Authenticate(ctx, logger, fmt.Sprintf("unknown%d@example.com", f.emails), "wrong", client)
			testhelpers.Assert(t, errors.Is(err, identityaccess.ErrInvalidCredentials), "expected invalid credentials for attempt %d, got %v", i+1, err)
		}
	}
	logIn := func(t *testing.T, f *fixture, client netip.Prefix) {
		t.Helper()
		_, err := f.Authenticate(ctx, logger, email, password, client)
		testhelpers.Ok(t, err, "expected the login to succeed")
	}
	assertRefused := func(t *testing.T, f *fixture, email string, client netip.Prefix, want identityaccess.TooManyFailedLoginsError) {
		t.Helper()
		_, err := f.Authenticate(ctx, logger, email, password, client)
		var tooMany *identityaccess.TooManyFailedLoginsError
		testhelpers.Assert(t, errors.As(err, &tooMany), "expected too many failures, got %v", err)
		testhelpers.Equals(t, want, *tooMany)
	}
	byClient := func(retryAfter time.Duration) identityaccess.TooManyFailedLoginsError {
		return identityaccess.TooManyFailedLoginsError{RetryAfter: retryAfter, ByClient: true}
	}

	tests := map[string]func(t *testing.T, f *fixture){
		"refuses only the client, until its failures expire": func(t *testing.T, f *fixture) {
			fail(t, f, client, 1)
			f.now = f.now.Add(5 * time.Minute)
			fail(t, f, client, limit-1)
			for _, email := range []string{email, "unknown@example.com"} {
				assertRefused(t, f, email, client, byClient(window-5*time.Minute))
			}
			logIn(t, f, otherClient)

			f.now = f.now.Add(window - 5*time.Minute)
			fail(t, f, client, 1)
			assertRefused(t, f, email, client, byClient(5*time.Minute))
		},
		"an unknown client is not limited": func(t *testing.T, f *fixture) {
			fail(t, f, netip.Prefix{}, limit+1)
			logIn(t, f, netip.Prefix{})
		},
		"a login neither counts nor resets the count": func(t *testing.T, f *fixture) {
			fail(t, f, client, limit-1)
			for range 3 {
				logIn(t, f, client)
			}
			fail(t, f, client, 1)
			assertRefused(t, f, email, client, byClient(window))
		},
		"server errors do not count": func(t *testing.T, f *fixture) {
			f.ProfileRepository = brokenRepo
			for range limit + 1 {
				_, err := f.Authenticate(ctx, logger, email, password, client)
				var tooMany *identityaccess.TooManyFailedLoginsError
				testhelpers.Assert(t, err != nil && !errors.As(err, &tooMany), "expected a server error, got %v", err)
			}
			f.ProfileRepository = repo
			fail(t, f, client, limit)
		},
		"a refusal by one limit does not count for the other": func(t *testing.T, f *fixture) {
			for range identityaccess.MaxFailedLogins {
				_, err := f.Authenticate(ctx, logger, email, "wrong", otherClient)
				testhelpers.Assert(t, errors.Is(err, identityaccess.ErrInvalidCredentials), "expected invalid credentials, got %v", err)
			}
			for range limit + 1 {
				assertRefused(t, f, email, client, identityaccess.TooManyFailedLoginsError{RetryAfter: window})
			}
			fail(t, f, client, limit)

			const unrelated = "unrelated@example.com"
			for range identityaccess.MaxFailedLogins + 1 {
				assertRefused(t, f, unrelated, client, byClient(window))
			}
			_, err := f.Authenticate(ctx, logger, unrelated, "wrong", otherClient)
			testhelpers.Assert(t, errors.Is(err, identityaccess.ErrInvalidCredentials), "expected invalid credentials, got %v", err)
		},
		"parallel attempts do not exceed the limit": func(t *testing.T, f *fixture) {
			const refusals = 40

			var refused, rejected atomic.Int64
			var wg sync.WaitGroup
			for i := range limit + refusals {
				wg.Go(func() {
					_, err := f.Authenticate(ctx, logger, fmt.Sprintf("parallel%d@example.com", i), "wrong", client)
					var tooMany *identityaccess.TooManyFailedLoginsError
					switch {
					case errors.As(err, &tooMany) && tooMany.ByClient:
						refused.Add(1)
					case errors.Is(err, identityaccess.ErrInvalidCredentials):
						rejected.Add(1)
					default:
						t.Errorf("unexpected error %v", err)
					}
				})
			}
			wg.Wait()
			testhelpers.Equals(t, int64(refusals), refused.Load())
			testhelpers.Equals(t, int64(limit), rejected.Load())
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := &fixture{now: time.Now()}
			// The stored password is not hashed, so that the test is fast.
			f.Authenticator = identityaccess.NewAuthenticatorWithCompare(repo, func(hash []byte, password string) error {
				if string(hash) == password {
					return nil
				}
				return bcrypt.ErrMismatchedHashAndPassword
			})
			f.SetClock(func() time.Time { return f.now })
			test(t, f)
		})
	}
}

func TestAuthenticator_Authenticate_LimitsParallelPasswordChecks(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "identityaccess_authenticator_parallel_checks_schema")
	logger := slog.New(slog.DiscardHandler)
	client := netip.MustParsePrefix("203.0.113.7/32")

	slots := runtime.GOMAXPROCS(0)
	started := make(chan struct{}, slots+1)
	release := make(chan struct{})
	auth := identityaccess.NewAuthenticatorWithCompare(store.NewProfileRepository(connPool), func([]byte, string) error {
		started <- struct{}{}
		<-release
		return bcrypt.ErrMismatchedHashAndPassword
	})

	var wg sync.WaitGroup
	defer wg.Wait()
	releaseAll := sync.OnceFunc(func() { close(release) })
	defer releaseAll()
	for i := range slots {
		wg.Go(func() {
			_, err := auth.Authenticate(ctx, logger, fmt.Sprintf("running%d@example.com", i), "wrong", netip.Prefix{})
			if !errors.Is(err, identityaccess.ErrInvalidCredentials) {
				t.Errorf("expected invalid credentials, got %v", err)
			}
		})
	}
	for range slots {
		select {
		case <-started:
		case <-time.After(30 * time.Second):
			t.Fatal("the password checks did not run at the same time")
		}
	}

	// Enough attempts to reach the limit of the email if giving up while waiting counted.
	const email = "waiting@example.com"
	var waiting sync.WaitGroup
	shortCtx, cancelShort := context.WithTimeout(ctx, 2*time.Second)
	defer cancelShort()
	// Only keeps the test from hanging, because the wait must end long before.
	longCtx, cancelLong := context.WithTimeout(ctx, 30*time.Second)
	defer cancelLong()
	for i := range identityaccess.MaxFailedLogins {
		waitCtx := shortCtx
		if i%2 == 0 {
			waitCtx = longCtx
		}
		waiting.Go(func() {
			_, err := auth.Authenticate(waitCtx, logger, email, "wrong", client)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("expected the wait to be cut off, got %v", err)
			}
		})
	}
	waiting.Wait()
	testhelpers.Ok(t, longCtx.Err(), "expected the wait to be limited even if the context is not done")
	testhelpers.Equals(t, 0, len(started))

	releaseAll()
	_, err := auth.Authenticate(ctx, logger, email, "wrong", client)
	testhelpers.Assert(t, errors.Is(err, identityaccess.ErrInvalidCredentials), "expected invalid credentials, got %v", err)
}
