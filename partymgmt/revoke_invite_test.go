package partymgmt_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

// Each test stops another transaction halfway, so that the order of the two is certain.
func TestRevokeInvite_LockOrder(t *testing.T) {
	t.Parallel()

	ctx, db := newRemovalDB(t, "partymgmt_revoke_invite_lock_order_schema")
	repo := store.NewInvitationsRepository(db.pool)
	svc := partymgmt.NewInvitationsService(repo)
	logger := slog.New(slog.DiscardHandler)

	begin := func(t *testing.T) pgx.Tx {
		t.Helper()
		tx, err := db.pool.Begin(ctx)
		testhelpers.Ok(t, err, "failed to begin transaction")
		t.Cleanup(func() { tx.Rollback(context.WithoutCancel(ctx)) })
		return tx
	}
	start := func(action func() error) <-chan error {
		result := make(chan error, 1)
		go func() { result <- action() }()
		return result
	}
	accept := func(idParty, idInvited int) error {
		_, err := db.svc.NewParty(ctx, idParty, "Movie Club", 0, 0, 0).AcceptInvite(ctx, logger, idInvited)
		return err
	}
	revoke := func(idParty, idInvitation int) error {
		_, err := svc.RevokeInvite(ctx, idParty, idInvitation)
		return err
	}
	countInvitations := func(t *testing.T, idParty int) int {
		t.Helper()
		var count int
		err := db.pool.QueryRow(ctx, "select count(*) from invitations where id_party = $1", idParty).Scan(&count)
		testhelpers.Ok(t, err, "failed to count invitations")
		return count
	}

	t.Run("an accept under way wins", func(t *testing.T) {
		idInvited := db.insertProfile(ctx, t)
		idParty := db.createParty(ctx, t)
		id := testhelpers.InsertInvitation(ctx, t, db.pool, idParty, &idInvited, "accepting@example.com")
		tx := begin(t)
		_, err := tx.Exec(ctx, "delete from invitations where id_invitation = $1", id)
		testhelpers.Ok(t, err, "failed to delete invitation")
		revoked := start(func() error { return revoke(idParty, id) })
		testhelpers.WaitForBlockedBy(ctx, t, db.pool, tx.Conn().PgConn().PID())
		_, err = tx.Exec(ctx, "insert into party_members (id_party, id_member) values ($1, $2)", idParty, idInvited)
		testhelpers.Ok(t, err, "failed to add member")
		testhelpers.Ok(t, tx.Commit(ctx), "failed to commit")

		err = <-revoked
		testhelpers.Assert(t, errors.Is(err, partymgmt.ErrInvitationNotFound), "expected ErrInvitationNotFound, got %v", err)
		testhelpers.Assert(t, db.isMember(ctx, t, idInvited, idParty), "expected the person to be in the party")
	})

	t.Run("a revocation under way wins", func(t *testing.T) {
		idInvited := db.insertProfile(ctx, t)
		idParty := db.createParty(ctx, t)
		id := testhelpers.InsertInvitation(ctx, t, db.pool, idParty, &idInvited, "revoking@example.com")
		tx := begin(t)
		_, err := tx.Exec(ctx, "delete from invitations where id_invitation = $1", id)
		testhelpers.Ok(t, err, "failed to delete invitation")
		accepted := start(func() error { return accept(idParty, idInvited) })
		testhelpers.WaitForBlockedBy(ctx, t, db.pool, tx.Conn().PgConn().PID())
		testhelpers.Ok(t, tx.Commit(ctx), "failed to commit")

		err = <-accepted
		testhelpers.Assert(t, errors.Is(err, partymgmt.ErrInvitationNotFound), "expected ErrInvitationNotFound, got %v", err)
		testhelpers.Assert(t, !db.isMember(ctx, t, idInvited, idParty), "expected the person not to be in the party")
	})

	// Somebody can have several invitations to one email, see store.InvitationsRepository.CreateInvite. Locking them in
	// different orders could deadlock.
	for name, run := range map[string]func(idParty, idInvited, idInvitation int) error{
		"accepting": func(idParty, idInvited, _ int) error { return accept(idParty, idInvited) },
		"revoking":  func(idParty, _, idInvitation int) error { return revoke(idParty, idInvitation) },
	} {
		t.Run(name+" locks the invitations by ID", func(t *testing.T) {
			idInvited := db.insertProfile(ctx, t)
			idParty := db.createParty(ctx, t)
			first := testhelpers.InsertInvitation(ctx, t, db.pool, idParty, &idInvited, name+"@example.com")
			second := testhelpers.InsertInvitation(ctx, t, db.pool, idParty, &idInvited, name+"@example.com")
			// This moves the first row behind the second one, so that a scan of the table finds it last.
			_, err := db.pool.Exec(ctx, "update invitations set updated_at = now() where id_invitation = $1", first)
			testhelpers.Ok(t, err, "failed to update invitation")

			tx := begin(t)
			_, err = tx.Exec(ctx, "select 1 from invitations where id_invitation = $1 for update", first)
			testhelpers.Ok(t, err, "failed to lock the first invitation")
			result := start(func() error { return run(idParty, idInvited, second) })
			testhelpers.WaitForBlockedBy(ctx, t, db.pool, tx.Conn().PgConn().PID())
			_, err = tx.Exec(ctx, "select 1 from invitations where id_invitation = $1 for update nowait", second)
			testhelpers.Ok(t, err, "expected the second invitation not to be locked before the first")
			testhelpers.Ok(t, tx.Commit(ctx), "failed to commit")

			testhelpers.Ok(t, <-result, "%s failed", name)
			testhelpers.Equals(t, 0, countInvitations(t, idParty))
		})
	}

	// The person who is getting the email keeps the invitation to their old one.
	t.Run("revoking waits for linking", func(t *testing.T) {
		idInvited := db.insertProfile(ctx, t)
		idParty := db.createParty(ctx, t)
		idOld := testhelpers.InsertInvitation(ctx, t, db.pool, idParty, &idInvited, "old-linking@example.com")
		id := testhelpers.InsertInvitation(ctx, t, db.pool, idParty, nil, "linking@example.com")
		tx := begin(t)
		testhelpers.Ok(t, repo.LinkInvitations(ctx, tx, idInvited, "linking@example.com"), "failed to link")
		revoked := start(func() error { return revoke(idParty, id) })
		testhelpers.WaitForBlockedBy(ctx, t, db.pool, tx.Conn().PgConn().PID())
		testhelpers.Ok(t, tx.Commit(ctx), "failed to commit")

		testhelpers.Ok(t, <-revoked, "failed to revoke")
		testhelpers.Equals(t, 1, countInvitations(t, idParty))
		var idLeft int
		err := db.pool.QueryRow(ctx, "select id_invitation from invitations where id_party = $1", idParty).Scan(&idLeft)
		testhelpers.Ok(t, err, "failed to get the invitation that is left")
		testhelpers.Equals(t, idOld, idLeft)
	})
}

func TestRevokeInvite_Concurrent(t *testing.T) {
	t.Parallel()

	ctx, db := newRemovalDB(t, "partymgmt_revoke_invite_concurrently_schema")
	svc := partymgmt.NewInvitationsService(store.NewInvitationsRepository(db.pool))
	logger := slog.New(slog.DiscardHandler)

	for round := range 30 {
		idInvited := db.insertProfile(ctx, t)
		idParty := db.createParty(ctx, t)
		ids := [2]int{
			testhelpers.InsertInvitation(ctx, t, db.pool, idParty, &idInvited, "concurrent@example.com"),
			testhelpers.InsertInvitation(ctx, t, db.pool, idParty, &idInvited, "concurrent@example.com"),
		}

		var errs [3]error
		ready := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			<-ready
			_, errs[0] = db.svc.NewParty(ctx, idParty, "Movie Club", 0, 0, 0).AcceptInvite(ctx, logger, idInvited)
		})
		for i, id := range ids {
			wg.Go(func() {
				<-ready
				_, errs[i+1] = svc.RevokeInvite(ctx, idParty, id)
			})
		}
		close(ready)
		wg.Wait()

		wins := 0
		for i, err := range errs {
			if err == nil {
				wins++
			} else if !errors.Is(err, partymgmt.ErrInvitationNotFound) {
				t.Errorf("round %d, request %d: unexpected error %v", round, i, err)
			}
		}
		testhelpers.Equals(t, 1, wins)
		testhelpers.Equals(t, errs[0] == nil, db.isMember(ctx, t, idInvited, idParty))
	}
}
