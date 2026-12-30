package identityaccess_test

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	partymgmtstore "github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

// Both saves load the profile before either of them writes it. The first one changes the email.
func TestProfileUpdate_Overlap(t *testing.T) {
	t.Parallel()

	const (
		schemaName  = "profile_update_overlap_schema"
		oldEmail    = "old@example.com"
		firstEmail  = "first@example.com"
		secondEmail = "second@example.com"
		password    = "0ldPassword"
		newPassword = "1NewPassword"
	)

	// All subtests share this, and they hash dozens of passwords, which is slow on a busy machine.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	logger := slog.New(slog.DiscardHandler)
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	repo := store.NewProfileRepository(connPool)
	invitationsRepo := partymgmtstore.NewInvitationsRepository(connPool)
	invitationsSvc := partymgmt.NewInvitationsService(invitationsRepo)
	auth := &identityaccess.Authenticator{ProfileRepository: repo}

	tests := map[string]struct {
		second       identityaccess.ProfileUpdateReq
		wantEmail    string
		wantPassword string
		// wantLinked tells for each email whether the invitation sent to it between the saves belongs to the profile.
		wantLinked map[string]bool
	}{
		"name": {
			second:    identityaccess.ProfileUpdateReq{Email: oldEmail},
			wantEmail: firstEmail, wantPassword: password,
			wantLinked: map[string]bool{oldEmail: false, firstEmail: true, secondEmail: false},
		},
		"password": {
			second:    identityaccess.ProfileUpdateReq{Email: oldEmail, CurrentPassword: password, NewPassword: newPassword, NewPasswordConfirmation: newPassword},
			wantEmail: firstEmail, wantPassword: newPassword,
			wantLinked: map[string]bool{oldEmail: false, firstEmail: true, secondEmail: false},
		},
		"email": {
			second:    identityaccess.ProfileUpdateReq{Email: secondEmail, CurrentPassword: password},
			wantEmail: secondEmail, wantPassword: password,
			wantLinked: map[string]bool{oldEmail: false, firstEmail: true, secondEmail: true},
		},
	}

	changeEmail := identityaccess.ProfileUpdateReq{FirstName: "Jane", LastName: "Doe", Email: firstEmail, CurrentPassword: password}

	// Subtests share the tables, so they run sequentially.
	for name, tc := range tests {
		// load signs up a user and loads their profile.
		load := func(t *testing.T, linker identityaccess.InvitationLinker) *identityaccess.Profile {
			t.Helper()
			t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })
			created, err := identityaccess.NewProfileService(repo, invitationsRepo, auth).CreateProfile(ctx, logger, identityaccess.SignupReq{
				Email: oldEmail, Password: password, FirstName: "Jane", LastName: "Doe",
			}, netip.Prefix{})
			testhelpers.Ok(t, err, "failed to create profile")
			profile, err := identityaccess.NewProfileService(repo, linker, auth).GetProfileByID(ctx, created.ID)
			testhelpers.Ok(t, err, "failed to get profile")
			return profile
		}
		second := tc.second
		second.FirstName, second.LastName = "Janet", "Doe"
		assertSaved := func(t *testing.T, profile *identityaccess.Profile) {
			t.Helper()
			saved, err := auth.Authenticate(ctx, logger, tc.wantEmail, tc.wantPassword, netip.Prefix{})
			testhelpers.Ok(t, err, "expected the credentials to authenticate")
			testhelpers.Equals(t, "Janet", saved.FirstName)
			// After a password change, the handler puts these in the session.
			testhelpers.Equals(t, tc.wantEmail, profile.Account.Email)
			testhelpers.Equals(t, saved.Account.SessionVersion, profile.Account.SessionVersion)
		}

		t.Run(name+" after the email is saved", func(t *testing.T) {
			firstCopy := load(t, invitationsRepo)
			secondCopy := new(*firstCopy)

			var idOwner int
			err := connPool.QueryRow(ctx, "insert into profiles (first_name, last_name) values ('Olive', 'Test') returning id_profile").Scan(&idOwner)
			testhelpers.Ok(t, err, "failed to insert owner")
			idParty, err := partymgmtstore.NewPartyRepository(connPool).CreateParty(ctx, idOwner, "party", "party1")
			testhelpers.Ok(t, err, "failed to create party")

			testhelpers.Ok(t, firstCopy.Update(ctx, logger, changeEmail), "failed to change the email")
			for email := range tc.wantLinked {
				_, err := invitationsSvc.CreateInvite(ctx, idParty, email)
				testhelpers.Ok(t, err, "failed to invite")
			}
			testhelpers.Ok(t, secondCopy.Update(ctx, logger, second), "failed to save the second copy")

			assertSaved(t, secondCopy)
			for email, want := range tc.wantLinked {
				var linked bool
				err := connPool.QueryRow(ctx, "select id_profile is not distinct from $1 from invitations where email = $2", firstCopy.ID, email).Scan(&linked)
				testhelpers.Ok(t, err, "failed to get invitation")
				testhelpers.Assert(t, linked == want, "expected the invitation to %s to be linked: %t, got %t", email, want, linked)
			}
		})

		t.Run(name+" while the email is being saved", func(t *testing.T) {
			var secondCopy *identityaccess.Profile
			secondErr := make(chan error, 1)
			// The second save starts before the first one commits, and has to wait for it.
			firstCopy := load(t, linkerFunc(func(ctx context.Context, txn pgx.Tx, _ int, _ string) error {
				go func() { secondErr <- secondCopy.Update(ctx, logger, second) }()
				testhelpers.WaitForBlockedBy(ctx, t, connPool, txn.Conn().PgConn().PID())
				return nil
			}))
			var err error
			secondCopy, err = identityaccess.NewProfileService(repo, invitationsRepo, auth).GetProfileByID(ctx, firstCopy.ID)
			testhelpers.Ok(t, err, "failed to get profile")

			testhelpers.Ok(t, firstCopy.Update(ctx, logger, changeEmail), "failed to change the email")
			testhelpers.Ok(t, <-secondErr, "failed to save the second copy")

			assertSaved(t, secondCopy)
		})
	}
}

// Both saves load the profile before either of them writes it. The first one changes the password, so the second one may
// not use the old password to change the email or password.
func TestProfileUpdate_OverlapWithPasswordChange(t *testing.T) {
	t.Parallel()

	const (
		schemaName     = "profile_update_password_overlap_schema"
		oldEmail       = "old@example.com"
		firstEmail     = "first@example.com"
		secondEmail    = "second@example.com"
		takenEmail     = "taken@example.com"
		password       = "0ldPassword"
		firstPassword  = "1NewPassword"
		secondPassword = "2NewPassword"
	)

	// All subtests share this, and they hash dozens of passwords, which is slow on a busy machine.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	logger := slog.New(slog.DiscardHandler)
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	repo := store.NewProfileRepository(connPool)
	invitationsRepo := partymgmtstore.NewInvitationsRepository(connPool)
	auth := &identityaccess.Authenticator{ProfileRepository: repo}

	tests := map[string]struct {
		second       identityaccess.ProfileUpdateReq
		wantRejected bool
	}{
		"name": {
			second: identityaccess.ProfileUpdateReq{Email: oldEmail},
		},
		"password": {
			second:       identityaccess.ProfileUpdateReq{Email: oldEmail, CurrentPassword: password, NewPassword: secondPassword, NewPasswordConfirmation: secondPassword},
			wantRejected: true,
		},
		"email": {
			second:       identityaccess.ProfileUpdateReq{Email: secondEmail, CurrentPassword: password},
			wantRejected: true,
		},
		"taken email": {
			second:       identityaccess.ProfileUpdateReq{Email: takenEmail, CurrentPassword: password},
			wantRejected: true,
		},
	}

	// The first save also changes the email, because the linker only runs, before the commit, when the email changes.
	first := identityaccess.ProfileUpdateReq{
		FirstName: "Jane", LastName: "Doe", Email: firstEmail,
		CurrentPassword: password, NewPassword: firstPassword, NewPasswordConfirmation: firstPassword,
	}

	// Subtests share the tables, so they run sequentially.
	for name, tc := range tests {
		second := tc.second
		second.FirstName, second.LastName = "Janet", "Smith"

		// load signs up a user, whose second email has an invitation, and loads their profile twice. Only the first copy
		// uses the linker.
		load := func(t *testing.T, linker identityaccess.InvitationLinker) (firstCopy, secondCopy *identityaccess.Profile) {
			t.Helper()
			t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })
			svc := identityaccess.NewProfileService(repo, invitationsRepo, auth)
			created, err := svc.CreateProfile(ctx, logger, identityaccess.SignupReq{Email: oldEmail, Password: password, FirstName: "Jane", LastName: "Doe"}, netip.Prefix{})
			testhelpers.Ok(t, err, "failed to create profile")
			other, err := svc.CreateProfile(ctx, logger, identityaccess.SignupReq{Email: takenEmail, Password: password, FirstName: "Olive", LastName: "Test"}, netip.Prefix{})
			testhelpers.Ok(t, err, "failed to create the other profile")
			idParty, err := partymgmtstore.NewPartyRepository(connPool).CreateParty(ctx, other.ID, "party", "party1")
			testhelpers.Ok(t, err, "failed to create party")
			_, err = partymgmt.NewInvitationsService(invitationsRepo).CreateInvite(ctx, idParty, secondEmail)
			testhelpers.Ok(t, err, "failed to invite")

			firstCopy, err = identityaccess.NewProfileService(repo, linker, auth).GetProfileByID(ctx, created.ID)
			testhelpers.Ok(t, err, "failed to get the first copy")
			secondCopy, err = svc.GetProfileByID(ctx, created.ID)
			testhelpers.Ok(t, err, "failed to get the second copy")
			return firstCopy, secondCopy
		}
		assertResult := func(t *testing.T, err error) {
			t.Helper()
			wantFirstName, wantLastName := "Janet", "Smith"
			if tc.wantRejected {
				wantFirstName, wantLastName = "Jane", "Doe"
				var editErr *identityaccess.ProfileEditValidationError
				testhelpers.Assert(t, errors.As(err, &editErr), "expected a validation error, got %v", err)
				testhelpers.Equals(t, identityaccess.ProfileEditValidationError{PasswordError: identityaccess.ErrCurrentPasswordIncorrect}, *editErr)
			} else {
				testhelpers.Ok(t, err, "failed to save the second copy")
			}

			saved, err := auth.Authenticate(ctx, logger, firstEmail, firstPassword, netip.Prefix{})
			testhelpers.Ok(t, err, "expected the credentials of the first save to authenticate")
			testhelpers.Equals(t, []string{wantFirstName, wantLastName}, []string{saved.FirstName, saved.LastName})
			testhelpers.Equals(t, 2, saved.Account.SessionVersion)
			var linked bool
			err = connPool.QueryRow(ctx, "select id_profile is not null from invitations where email = $1", secondEmail).Scan(&linked)
			testhelpers.Ok(t, err, "failed to get invitation")
			testhelpers.Assert(t, !linked, "expected the invitation not to be linked")
		}

		t.Run(name+" after the password is saved", func(t *testing.T) {
			firstCopy, secondCopy := load(t, invitationsRepo)

			testhelpers.Ok(t, firstCopy.Update(ctx, logger, first), "failed to change the password")

			assertResult(t, secondCopy.Update(ctx, logger, second))
		})

		t.Run(name+" while the password is being saved", func(t *testing.T) {
			var firstCopy, secondCopy *identityaccess.Profile
			secondErr := make(chan error, 1)
			// The second save starts before the first one commits, and has to wait for it.
			firstCopy, secondCopy = load(t, linkerFunc(func(ctx context.Context, txn pgx.Tx, _ int, _ string) error {
				go func() { secondErr <- secondCopy.Update(ctx, logger, second) }()
				testhelpers.WaitForBlockedBy(ctx, t, connPool, txn.Conn().PgConn().PID())
				return nil
			}))

			testhelpers.Ok(t, firstCopy.Update(ctx, logger, first), "failed to change the password")

			assertResult(t, <-secondErr)
		})
	}
}
