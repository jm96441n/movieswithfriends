package identityaccess_test

import (
	"context"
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

type linkerFunc func(ctx context.Context, txn pgx.Tx, idProfile int, email string) error

func (f linkerFunc) LinkInvitations(ctx context.Context, txn pgx.Tx, idProfile int, email string) error {
	return f(ctx, txn, idProfile, email)
}

// An invitation has to end up with the profile that gets its email at the same time, whichever of the two is first.
func TestInvitationDuringEmailAssignment(t *testing.T) {
	t.Parallel()

	const (
		schemaName   = "invitation_during_email_assignment_schema"
		oldEmail     = "jane@example.com"
		invitedEmail = "invited@example.com"
		password     = "0ldPassword"
	)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	logger := slog.New(slog.DiscardHandler)
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	repo := store.NewProfileRepository(connPool)
	invitationsRepo := partymgmtstore.NewInvitationsRepository(connPool)
	invitationsSvc := partymgmt.NewInvitationsService(invitationsRepo)
	invite := func(idParty int) error {
		_, err := invitationsSvc.CreateInvite(ctx, idParty, invitedEmail)
		return err
	}

	signUp := func(linker identityaccess.InvitationLinker, email string) error {
		_, err := identityaccess.NewProfileService(repo, linker, &identityaccess.Authenticator{}).CreateProfile(ctx, logger, identityaccess.SignupReq{
			Email: email, Password: password, FirstName: "Jane", LastName: "Doe",
		}, netip.Prefix{})
		return err
	}
	// Each of these gives a profile the invited email.
	assignments := map[string]func(linker identityaccess.InvitationLinker) error{
		"signup": func(linker identityaccess.InvitationLinker) error {
			return signUp(linker, invitedEmail)
		},
		"email change": func(linker identityaccess.InvitationLinker) error {
			err := signUp(invitationsRepo, oldEmail)
			if err != nil {
				return err
			}
			existing, err := repo.GetProfileByEmail(ctx, oldEmail)
			if err != nil {
				return err
			}
			profile, err := identityaccess.NewProfileService(repo, linker, &identityaccess.Authenticator{}).GetProfileByID(ctx, existing.ID)
			if err != nil {
				return err
			}
			return profile.Update(ctx, logger, identityaccess.ProfileUpdateReq{
				FirstName: "Janet", LastName: "Doe", Email: invitedEmail, CurrentPassword: password,
			})
		},
	}

	createParty := func(t *testing.T) int {
		t.Helper()
		var idOwner int
		err := connPool.QueryRow(ctx, "insert into profiles (first_name, last_name) values ('Olive', 'Test') returning id_profile").Scan(&idOwner)
		testhelpers.Ok(t, err, "failed to insert owner")
		idParty, err := partymgmtstore.NewPartyRepository(connPool).CreateParty(ctx, idOwner, "party", "party1")
		testhelpers.Ok(t, err, "failed to create party")
		return idParty
	}
	assertLinked := func(t *testing.T) {
		t.Helper()
		profile, err := repo.GetProfileByEmail(ctx, invitedEmail)
		testhelpers.Ok(t, err, "failed to get profile")
		var linked bool
		err = connPool.QueryRow(ctx, "select id_profile is not distinct from $1 from invitations where email = $2", profile.ID, invitedEmail).Scan(&linked)
		testhelpers.Ok(t, err, "failed to get invitation")
		if !linked {
			t.Errorf("expected the invitation to be linked to profile %d", profile.ID)
		}
	}

	// Subtests share the tables, so they run sequentially.
	for name, assign := range assignments {
		t.Run(name+" before invitation", func(t *testing.T) {
			t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })
			idParty := createParty(t)

			// The invitation starts after linking, but before the profile's transaction commits.
			invited := make(chan error, 1)
			err := assign(linkerFunc(func(ctx context.Context, txn pgx.Tx, idProfile int, email string) error {
				err := invitationsRepo.LinkInvitations(ctx, txn, idProfile, email)
				go func() { invited <- invite(idParty) }()
				testhelpers.WaitForBlockedBy(ctx, t, connPool, txn.Conn().PgConn().PID())
				return err
			}))
			testhelpers.Ok(t, err, "failed to assign the email")
			testhelpers.Ok(t, <-invited, "failed to invite")

			assertLinked(t)
		})

		t.Run("invitation before "+name, func(t *testing.T) {
			t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })
			idParty := createParty(t)

			// Inserting the invitation has to wait for the locked party, by which time it has looked for the account.
			partyTxn, err := connPool.Begin(ctx)
			testhelpers.Ok(t, err, "failed to begin transaction")
			defer partyTxn.Rollback(ctx)
			_, err = partyTxn.Exec(ctx, "select 1 from parties where id_party = $1 for update", idParty)
			testhelpers.Ok(t, err, "failed to lock party")

			invited, assigned := make(chan error, 1), make(chan error, 1)
			go func() { invited <- invite(idParty) }()
			invitePID := testhelpers.WaitForBlockedBy(ctx, t, connPool, partyTxn.Conn().PgConn().PID())
			go func() { assigned <- assign(invitationsRepo) }()
			testhelpers.WaitForBlockedBy(ctx, t, connPool, invitePID)

			testhelpers.Ok(t, partyTxn.Rollback(ctx), "failed to unlock party")
			testhelpers.Ok(t, <-invited, "failed to invite")
			testhelpers.Ok(t, <-assigned, "failed to assign the email")

			assertLinked(t)
		})
	}
}
