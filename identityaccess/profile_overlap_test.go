package identityaccess_test

import (
	"context"
	"log/slog"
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

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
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
			created, err := identityaccess.NewProfileService(repo, invitationsRepo).CreateProfile(ctx, logger, identityaccess.SignupReq{
				Email: oldEmail, Password: password, FirstName: "Jane", LastName: "Doe",
			})
			testhelpers.Ok(t, err, "failed to create profile")
			profile, err := identityaccess.NewProfileService(repo, linker).GetProfileByID(ctx, created.ID)
			testhelpers.Ok(t, err, "failed to get profile")
			return profile
		}
		second := tc.second
		second.FirstName, second.LastName = "Janet", "Doe"
		assertSaved := func(t *testing.T, profile *identityaccess.Profile) {
			t.Helper()
			saved, err := auth.Authenticate(ctx, logger, tc.wantEmail, tc.wantPassword)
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
				testhelpers.Ok(t, invitationsSvc.CreateInvite(ctx, idParty, email), "failed to invite")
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
			secondCopy, err = identityaccess.NewProfileService(repo, invitationsRepo).GetProfileByID(ctx, firstCopy.ID)
			testhelpers.Ok(t, err, "failed to get profile")

			testhelpers.Ok(t, firstCopy.Update(ctx, logger, changeEmail), "failed to change the email")
			testhelpers.Ok(t, <-secondErr, "failed to save the second copy")

			assertSaved(t, secondCopy)
		})
	}
}
