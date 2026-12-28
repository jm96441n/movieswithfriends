package partymgmt_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestPartyService_InviteLink(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_invite_link_schema")
	svc := partymgmt.NewPartyService(slog.New(slog.DiscardHandler), store.NewPartyRepository(connPool))

	insertProfile := func(t *testing.T) int {
		t.Helper()
		var id int
		err := connPool.QueryRow(ctx, "insert into profiles (first_name, last_name) values ('Sam', 'Test') returning id_profile").Scan(&id)
		testhelpers.Ok(t, err, "failed to insert profile")
		return id
	}
	createParty := func(t *testing.T) int {
		t.Helper()
		id, err := svc.CreateParty(ctx, insertProfile(t), "Movie Club")
		testhelpers.Ok(t, err, "failed to create party")
		return id
	}
	count := func(t *testing.T, table string, idParty int) int {
		t.Helper()
		var n int
		err := connPool.QueryRow(ctx, "select count(*) from "+table+" where id_party = $1", idParty).Scan(&n)
		testhelpers.Ok(t, err, "failed to count %s", table)
		return n
	}

	tests := map[string]func(t *testing.T){
		"the link is created once and replaced by a reset": func(t *testing.T) {
			idParty, idOther := createParty(t), createParty(t)
			token, err := svc.GetInviteToken(ctx, idParty)
			testhelpers.Ok(t, err, "failed to get token")
			testhelpers.Equals(t, "", token)

			first, err := svc.CreateInviteToken(ctx, idParty)
			testhelpers.Ok(t, err, "failed to create token")
			// 26 characters of base32 are 130 bits.
			testhelpers.Assert(t, len(first) >= 26, "expected at least 128 bits, got %d characters", len(first))
			again, err := svc.CreateInviteToken(ctx, idParty)
			testhelpers.Ok(t, err, "failed to create token again")
			testhelpers.Equals(t, first, again)

			other, err := svc.CreateInviteToken(ctx, idOther)
			testhelpers.Ok(t, err, "failed to create token of other party")
			second, err := svc.ResetInviteToken(ctx, idParty)
			testhelpers.Ok(t, err, "failed to reset token")
			testhelpers.Assert(t, second != first && second != other, "expected a new token")
			token, err = svc.GetInviteToken(ctx, idParty)
			testhelpers.Ok(t, err, "failed to get token")
			testhelpers.Equals(t, second, token)

			_, err = svc.GetPartyByInviteToken(ctx, first)
			testhelpers.Assert(t, errors.Is(err, partymgmt.ErrInviteLinkNotFound), "expected the old link to be gone, got %v", err)
			party, err := svc.GetPartyByInviteToken(ctx, other)
			testhelpers.Ok(t, err, "expected the other party's link to work")
			testhelpers.Equals(t, idOther, party.ID)
		},
		"a missing party has no link": func(t *testing.T) {
			for name, call := range map[string]func(context.Context, int) (string, error){
				"get": svc.GetInviteToken, "create": svc.CreateInviteToken, "reset": svc.ResetInviteToken,
			} {
				_, err := call(ctx, 999999)
				testhelpers.Assert(t, errors.Is(err, partymgmt.ErrPartyNotFound), "%s: expected ErrPartyNotFound, got %v", name, err)
			}
		},
		"an empty token does not match parties without a link": func(t *testing.T) {
			createParty(t)
			_, _, err := svc.JoinByInviteToken(ctx, insertProfile(t), "")
			testhelpers.Assert(t, errors.Is(err, partymgmt.ErrInviteLinkNotFound), "expected ErrInviteLinkNotFound, got %v", err)
		},
		"joining many times at once uses up the invitation and adds one member": func(t *testing.T) {
			idParty, idWatcher := createParty(t), insertProfile(t)
			idOther := insertProfile(t)
			testhelpers.InsertInvitation(ctx, t, connPool, idParty, &idWatcher, "sam@example.com")
			testhelpers.InsertInvitation(ctx, t, connPool, idParty, &idOther, "other@example.com")
			token, err := svc.CreateInviteToken(ctx, idParty)
			testhelpers.Ok(t, err, "failed to create token")

			var joined atomic.Int64
			var wg sync.WaitGroup
			for range 4 {
				wg.Go(func() {
					party, ok, err := svc.JoinByInviteToken(ctx, idWatcher, token)
					if err != nil || party.ID != idParty {
						t.Errorf("expected to join party %d, got %d and error %v", idParty, party.ID, err)
					}
					if ok {
						joined.Add(1)
					}
				})
			}
			wg.Wait()

			testhelpers.Equals(t, int64(1), joined.Load())
			testhelpers.Equals(t, 2, count(t, "party_members", idParty))
			testhelpers.Equals(t, 1, count(t, "invitations", idParty))
		},
		"a failure keeps the invitation": func(t *testing.T) {
			idParty := createParty(t)
			idWatcher := insertProfile(t)
			testhelpers.InsertInvitation(ctx, t, connPool, idParty, &idWatcher, "sam@example.com")
			token, err := svc.CreateInviteToken(ctx, idParty)
			testhelpers.Ok(t, err, "failed to create token")
			_, err = connPool.Exec(ctx, "alter table party_members rename to party_members_gone")
			testhelpers.Ok(t, err, "failed to rename table")
			_, _, joinErr := svc.JoinByInviteToken(ctx, idWatcher, token)
			_, err = connPool.Exec(ctx, "alter table party_members_gone rename to party_members")
			testhelpers.Ok(t, err, "failed to restore table")

			testhelpers.Assert(t, joinErr != nil, "expected joining to fail")
			testhelpers.Equals(t, 1, count(t, "invitations", idParty))
		},
		"a reset that is under way does not let the old link through": func(t *testing.T) {
			idParty, idWatcher := createParty(t), insertProfile(t)
			token, err := svc.CreateInviteToken(ctx, idParty)
			testhelpers.Ok(t, err, "failed to create token")

			reset, err := connPool.Begin(ctx)
			testhelpers.Ok(t, err, "failed to begin transaction")
			defer reset.Rollback(ctx)
			_, err = reset.Exec(ctx, "update parties set invite_token = 'replaced' where id_party = $1", idParty)
			testhelpers.Ok(t, err, "failed to replace token")

			result := make(chan error, 1)
			go func() {
				_, _, err := svc.JoinByInviteToken(ctx, idWatcher, token)
				result <- err
			}()
			testhelpers.WaitForBlockedBy(ctx, t, connPool, reset.Conn().PgConn().PID())
			testhelpers.Ok(t, reset.Commit(ctx), "failed to commit")

			err = <-result
			testhelpers.Assert(t, errors.Is(err, partymgmt.ErrInviteLinkNotFound), "expected ErrInviteLinkNotFound, got %v", err)
			testhelpers.Equals(t, 1, count(t, "party_members", idParty))
		},
	}
	// Not parallel, because one of them renames a table.
	for name, test := range tests {
		t.Run(name, test)
	}
}
