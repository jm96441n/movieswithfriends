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
	partymgmtstore "github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestCreateProfile_LimitsSignupsPerClient(t *testing.T) {
	t.Parallel()

	const (
		limit  = identityaccess.MaxSignupsPerClient
		window = identityaccess.FailedLoginWindow
		taken  = "taken@example.com"
	)
	var (
		client      = netip.MustParsePrefix("203.0.113.7/32")
		otherClient = netip.MustParsePrefix("2001:db8::/64")
	)

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "identityaccess_signup_limit_schema")
	repo := store.NewProfileRepository(connPool)
	seedProfile(ctx, t, connPool, taken, []byte("1Password"))
	logger := slog.New(slog.DiscardHandler)

	closedPool, err := pgxpool.New(ctx, "postgres://localhost/unused")
	testhelpers.Ok(t, err, "failed to create pool")
	closedPool.Close()

	type fixture struct {
		auth *identityaccess.Authenticator
		now  time.Time
		// hashes counts the hashed passwords.
		hashes atomic.Int64
	}
	// Subtests share the tables, so every signup has its own email.
	var emails atomic.Int64
	newRequest := func() identityaccess.SignupReq {
		return identityaccess.SignupReq{Email: fmt.Sprintf("new%d@example.com", emails.Add(1)), Password: "1Password", FirstName: "Jane", LastName: "Doe"}
	}
	signUpWith := func(ctx context.Context, f *fixture, repo *store.ProfileRepository, req identityaccess.SignupReq, client netip.Prefix) error {
		_, err := identityaccess.NewProfileService(repo, partymgmtstore.NewInvitationsRepository(connPool), f.auth).CreateProfile(ctx, logger, req, client)
		return err
	}
	signUp := func(t *testing.T, f *fixture, client netip.Prefix, n int) {
		t.Helper()
		for i := range n {
			testhelpers.Ok(t, signUpWith(ctx, f, repo, newRequest(), client), "expected signup %d to succeed", i+1)
		}
	}
	assertRefused := func(t *testing.T, f *fixture, retryAfter time.Duration) {
		t.Helper()
		hashes := f.hashes.Load()
		var tooMany *identityaccess.TooManySignupsError
		err := signUpWith(ctx, f, repo, newRequest(), client)
		testhelpers.Assert(t, errors.As(err, &tooMany), "expected too many signups, got %v", err)
		testhelpers.Equals(t, retryAfter, tooMany.RetryAfter)
		testhelpers.Equals(t, hashes, f.hashes.Load())
	}

	tests := map[string]func(t *testing.T, f *fixture){
		"refuses only the client, until its oldest signup expires": func(t *testing.T, f *fixture) {
			signUp(t, f, client, 1)
			f.now = f.now.Add(5 * time.Minute)
			signUp(t, f, client, limit-1)
			assertRefused(t, f, window-5*time.Minute)
			signUp(t, f, otherClient, 1)

			f.now = f.now.Add(window - 5*time.Minute)
			signUp(t, f, client, 1)
			assertRefused(t, f, 5*time.Minute)
		},
		"an unknown client is not limited": func(t *testing.T, f *fixture) {
			signUp(t, f, netip.Prefix{}, limit+1)
		},
		"emails in use count": func(t *testing.T, f *fixture) {
			req := newRequest()
			req.Email = taken
			for range limit {
				err := signUpWith(ctx, f, repo, req, client)
				testhelpers.Assert(t, errors.Is(err, identityaccess.ErrAccountExists), "expected the email to be in use, got %v", err)
			}
			assertRefused(t, f, window)
		},
		"invalid fields neither count nor are refused": func(t *testing.T, f *fixture) {
			reject := func() {
				t.Helper()
				req := newRequest()
				req.Password = "weak"
				err := signUpWith(ctx, f, repo, req, client)
				var invalid *identityaccess.SignupValidationError
				testhelpers.Assert(t, errors.As(err, &invalid), "expected a validation error, got %v", err)
			}
			for range limit + 1 {
				reject()
			}
			signUp(t, f, client, limit)
			reject()
		},
		"server errors do not count": func(t *testing.T, f *fixture) {
			assertServerError := func(err error) {
				t.Helper()
				var tooMany *identityaccess.TooManySignupsError
				testhelpers.Assert(t, err != nil && !errors.As(err, &tooMany), "expected a server error, got %v", err)
			}
			for range limit + 1 {
				assertServerError(signUpWith(ctx, f, store.NewProfileRepository(closedPool), newRequest(), client))
			}
			f.auth.SetHash(func(string) ([]byte, error) { return nil, errors.New("hashing failed") })
			for range limit + 1 {
				assertServerError(signUpWith(ctx, f, repo, newRequest(), client))
			}
			f.auth.SetHash(func(string) ([]byte, error) { return []byte("hash"), nil })
			signUp(t, f, client, limit)
		},
		"a client that leaves after the hashing is counted": func(t *testing.T, f *fixture) {
			for range limit {
				leaving, leave := context.WithCancel(ctx)
				f.auth.SetHash(func(string) ([]byte, error) {
					leave()
					return []byte("hash"), nil
				})
				err := signUpWith(leaving, f, repo, newRequest(), client)
				testhelpers.Assert(t, errors.Is(err, context.Canceled), "expected the signup to be canceled, got %v", err)
			}
			assertRefused(t, f, window)
		},
		"logins are counted separately": func(t *testing.T, f *fixture) {
			logIn := func(i int) error {
				_, err := f.auth.Authenticate(ctx, logger, fmt.Sprintf("unknown%d@example.com", i), "wrong", client)
				return err
			}
			signUp(t, f, client, limit)
			for i := range identityaccess.MaxFailedLoginsPerClient {
				err := logIn(i)
				testhelpers.Assert(t, errors.Is(err, identityaccess.ErrInvalidCredentials), "expected invalid credentials, got %v", err)
			}

			f.now = f.now.Add(window)
			for i := range identityaccess.MaxFailedLoginsPerClient {
				_ = logIn(i)
			}
			var tooMany *identityaccess.TooManyFailedLoginsError
			err := logIn(0)
			testhelpers.Assert(t, errors.As(err, &tooMany), "expected too many failed logins, got %v", err)
			signUp(t, f, client, limit)
		},
		"parallel signups do not exceed the limit": func(t *testing.T, f *fixture) {
			const refusals = 20
			var refused atomic.Int64
			var wg sync.WaitGroup
			for range limit + refusals {
				wg.Go(func() {
					err := signUpWith(ctx, f, repo, newRequest(), client)
					var tooMany *identityaccess.TooManySignupsError
					if errors.As(err, &tooMany) {
						refused.Add(1)
					} else if err != nil {
						t.Errorf("unexpected error %v", err)
					}
				})
			}
			wg.Wait()
			testhelpers.Equals(t, int64(refusals), refused.Load())
			testhelpers.Equals(t, int64(limit), f.hashes.Load())
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := &fixture{now: time.Now()}
			// Nothing is really hashed, so that the test is fast.
			f.auth = identityaccess.NewAuthenticatorWithCompare(repo, func([]byte, string) error { return bcrypt.ErrMismatchedHashAndPassword })
			f.auth.SetHash(func(string) ([]byte, error) {
				f.hashes.Add(1)
				return []byte("hash"), nil
			})
			f.auth.SetClock(func() time.Time { return f.now })
			test(t, f)
		})
	}
}

func TestHashing_SharesTheLimitOfPasswordChecks(t *testing.T) {
	t.Parallel()

	const (
		email    = "changing@example.com"
		password = "1Password"
	)
	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "identityaccess_hashing_limit_schema")
	repo := store.NewProfileRepository(connPool)
	seedProfile(ctx, t, connPool, email, []byte(password))
	found, err := repo.GetProfileByEmail(ctx, email)
	testhelpers.Ok(t, err, "failed to find the profile")
	logger := slog.New(slog.DiscardHandler)
	client := netip.MustParsePrefix("203.0.113.7/32")
	slots := runtime.GOMAXPROCS(0)

	newService := func(auth *identityaccess.Authenticator) *identityaccess.ProfileService {
		return identityaccess.NewProfileService(repo, partymgmtstore.NewInvitationsRepository(connPool), auth)
	}
	signUp := func(ctx context.Context, svc *identityaccess.ProfileService, email string) error {
		_, err := svc.CreateProfile(ctx, logger, identityaccess.SignupReq{Email: email, Password: password, FirstName: "Jane", LastName: "Doe"}, client)
		return err
	}
	changePassword := func(t *testing.T, svc *identityaccess.ProfileService) error {
		t.Helper()
		profile, err := svc.GetProfileByID(ctx, found.ID)
		testhelpers.Ok(t, err, "failed to get the profile")
		return profile.Update(ctx, logger, identityaccess.ProfileUpdateReq{
			FirstName: "Jane", LastName: "Doe", Email: email,
			CurrentPassword: password, NewPassword: "2Password", NewPasswordConfirmation: "2Password",
		})
	}
	await := func(t *testing.T, ch <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(30 * time.Second):
			t.Fatalf("expected %s", what)
		}
	}
	// occupy starts n logins and returns once all of them are checking their passwords.
	occupy := func(t *testing.T, auth *identityaccess.Authenticator, started <-chan struct{}, wg *sync.WaitGroup, n int) {
		t.Helper()
		for i := range n {
			wg.Go(func() {
				_, _ = auth.Authenticate(ctx, logger, fmt.Sprintf("running%d@example.com", i), "wrong", netip.Prefix{})
			})
		}
		for range n {
			await(t, started, "the logins to check their passwords")
		}
	}

	t.Run("a signup waits for the password checks, and does not count if it gives up", func(t *testing.T) {
		started, release := make(chan struct{}, slots), make(chan struct{})
		auth := identityaccess.NewAuthenticatorWithCompare(repo, func([]byte, string) error {
			started <- struct{}{}
			<-release
			return bcrypt.ErrMismatchedHashAndPassword
		})
		var hashes atomic.Int64
		auth.SetHash(func(string) ([]byte, error) {
			hashes.Add(1)
			return []byte("hash"), nil
		})
		svc := newService(auth)

		var logins sync.WaitGroup
		defer logins.Wait()
		releaseAll := sync.OnceFunc(func() { close(release) })
		defer releaseAll()
		occupy(t, auth, started, &logins, slots)

		for range identityaccess.MaxSignupsPerClient {
			shortCtx, cancel := context.WithTimeout(ctx, time.Millisecond)
			err := signUp(shortCtx, svc, "waiting@example.com")
			cancel()
			testhelpers.Assert(t, errors.Is(err, context.DeadlineExceeded), "expected to give up, got %v", err)
		}
		testhelpers.Equals(t, int64(0), hashes.Load())

		releaseAll()
		testhelpers.Ok(t, signUp(ctx, svc, "waiting@example.com"), "expected the signup to succeed")
	})

	t.Run("a new password waits for the hashing of signups", func(t *testing.T) {
		started, release := make(chan struct{}, slots+1), make(chan struct{})
		checked := make(chan struct{})
		auth := identityaccess.NewAuthenticatorWithCompare(repo, func([]byte, string) error {
			close(checked)
			return nil
		})
		auth.SetHash(func(string) ([]byte, error) {
			started <- struct{}{}
			<-release
			return []byte(password), nil
		})
		svc := newService(auth)

		var wg sync.WaitGroup
		defer wg.Wait()
		releaseAll := sync.OnceFunc(func() { close(release) })
		defer releaseAll()
		// One slot stays free, so that the current password can be checked. The new password then takes it.
		for i := range slots - 1 {
			wg.Go(func() {
				_, err := svc.CreateProfile(ctx, logger, identityaccess.SignupReq{Email: fmt.Sprintf("hashing%d@example.com", i), Password: password, FirstName: "Jane", LastName: "Doe"}, netip.Prefix{})
				if err != nil {
					t.Errorf("expected the signup to succeed, got %v", err)
				}
			})
		}
		wg.Go(func() {
			if err := changePassword(t, svc); err != nil {
				t.Errorf("expected the password to be changed, got %v", err)
			}
		})
		await(t, checked, "the current password to be checked")
		for range slots {
			await(t, started, "the passwords to be hashed at the same time")
		}

		shortCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		err := signUp(shortCtx, svc, "late@example.com")
		testhelpers.Assert(t, errors.Is(err, context.DeadlineExceeded), "expected no slot to be free, got %v", err)
		testhelpers.Equals(t, 0, len(started))
	})

	t.Run("a password change waits only once as long as a login", func(t *testing.T) {
		const checkTime = 3 * time.Second
		started, release := make(chan struct{}, slots), make(chan struct{})
		checking := make(chan struct{})
		auth := identityaccess.NewAuthenticatorWithCompare(repo, func(hash []byte, _ string) error {
			if string(hash) == password {
				close(checking)
				time.Sleep(checkTime)
				return nil
			}
			started <- struct{}{}
			<-release
			return bcrypt.ErrMismatchedHashAndPassword
		})
		svc := newService(auth)

		var logins sync.WaitGroup
		defer logins.Wait()
		releaseAll := sync.OnceFunc(func() { close(release) })
		defer releaseAll()
		occupy(t, auth, started, &logins, slots-1)

		begin := time.Now()
		result := make(chan error, 1)
		go func() {
			var err error
			defer func() { result <- err }()
			err = changePassword(t, svc)
		}()
		await(t, checking, "the current password to be checked")
		// Waits for the slot of the check, and gets it before the new password does.
		time.Sleep(checkTime / 2)
		logins.Go(func() { _, _ = auth.Authenticate(ctx, logger, "next@example.com", "wrong", netip.Prefix{}) })

		err := <-result
		testhelpers.Assert(t, errors.Is(err, context.DeadlineExceeded), "expected to give up, got %v", err)
		waited := time.Since(begin)
		testhelpers.Assert(t, waited < identityaccess.MaxPasswordCheckWait+checkTime/2, "expected both waits to share the limit, but they took %s", waited)
	})
}
