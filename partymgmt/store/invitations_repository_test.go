package store_test

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestLinkInvitations(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_link_invitations_schema", baseSchemaName))
	t.Cleanup(connPool.Close)

	idParty := seedParty(ctx, t, connPool, "party", "party1")
	idOtherParty := seedParty(ctx, t, connPool, "other party", "party2")
	idJoinedParty := seedParty(ctx, t, connPool, "joined party", "party3")
	idNew := seedProfile(ctx, t, connPool)
	idOther := seedProfile(ctx, t, connPool)
	partyRepo := store.NewPartyRepository(connPool)
	testhelpers.Ok(t, partyRepo.CreatePartyMember(ctx, idNew, idJoinedParty), "failed to add member")
	// Other members don't matter.
	testhelpers.Ok(t, partyRepo.CreatePartyMember(ctx, idOther, idParty), "failed to add other member")

	linked := []int{
		seedInvitation(ctx, t, connPool, idParty, nil, "ingrid@example.com"),
		seedInvitation(ctx, t, connPool, idParty, nil, "ingrid@example.com"),
		seedInvitation(ctx, t, connPool, idOtherParty, nil, " Ingrid@Example.com "),
	}
	unlinked := seedInvitation(ctx, t, connPool, idParty, nil, "not-ingrid@example.com")
	alreadyJoined := seedInvitation(ctx, t, connPool, idJoinedParty, nil, "ingrid@example.com")
	taken := seedInvitation(ctx, t, connPool, idParty, &idOther, "ingrid@example.com")

	txn, err := connPool.Begin(ctx)
	testhelpers.Ok(t, err, "failed to begin transaction")
	defer txn.Rollback(ctx)
	err = store.NewInvitationsRepository(connPool).LinkInvitations(ctx, txn, idNew, "INGRID@example.com ")
	testhelpers.Ok(t, err, "failed to link invitations")

	for _, id := range linked {
		assertInvitationProfile(ctx, t, connPool, id, nil)
	}
	testhelpers.Ok(t, txn.Commit(ctx), "failed to commit")

	for _, id := range linked {
		assertInvitationProfile(ctx, t, connPool, id, &idNew)
	}
	assertInvitationProfile(ctx, t, connPool, unlinked, nil)
	assertInvitationProfile(ctx, t, connPool, alreadyJoined, nil)
	assertInvitationProfile(ctx, t, connPool, taken, &idOther)
}

func TestGetWatcherByEmail(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_get_watcher_by_email_schema", baseSchemaName))
	t.Cleanup(connPool.Close)

	idFirst := seedProfileWithEmail(ctx, t, connPool, "Ingrid@example.com")
	idSecond := seedProfileWithEmail(ctx, t, connPool, "ingrid@example.com")

	tests := map[string]struct {
		email   string
		want    int
		wantErr error
	}{
		"exact match of the first":  {email: "Ingrid@example.com", want: idFirst},
		"exact match of the second": {email: "ingrid@example.com", want: idSecond},
		"other case":                {email: "INGRID@example.com", want: idFirst},
		"surrounding spaces":        {email: " INGRID@example.com ", want: idFirst},
		"unknown":                   {email: "sam@example.com", wantErr: store.ErrNoRecord},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var got int
			err := store.NewWatcherRepository(connPool).GetWatcherByEmail(ctx, tc.email, func(id int) { got = id })
			testhelpers.Equals(t, tc.wantErr, err)
			testhelpers.Equals(t, tc.want, got)
		})
	}
}

func TestLinkInvitationsMigration(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_link_invitations_migration_schema", baseSchemaName))
	t.Cleanup(connPool.Close)

	idParty := seedParty(ctx, t, connPool, "party", "party1")
	idJoinedParty := seedParty(ctx, t, connPool, "joined party", "party2")
	idUpper := seedProfileWithEmail(ctx, t, connPool, "Ingrid@example.com")
	idLower := seedProfileWithEmail(ctx, t, connPool, "ingrid@example.com")
	testhelpers.Ok(t, store.NewPartyRepository(connPool).CreatePartyMember(ctx, idLower, idJoinedParty), "failed to add member")

	exact := seedInvitation(ctx, t, connPool, idParty, nil, "ingrid@example.com")
	repeated := seedInvitation(ctx, t, connPool, idParty, nil, "ingrid@example.com")
	otherCase := seedInvitation(ctx, t, connPool, idParty, nil, "INGRID@example.com")
	alreadyJoined := seedInvitation(ctx, t, connPool, idJoinedParty, nil, "ingrid@example.com")
	unregistered := seedInvitation(ctx, t, connPool, idParty, nil, "sam@example.com")
	alreadyLinked := seedInvitation(ctx, t, connPool, idParty, &idUpper, "ingrid@example.com")

	// It already ran on the empty schema. The file has a single statement in each direction, and down only selects.
	migration, err := os.ReadFile("../../migrations/migrations/20261227090000_link_invitations_to_existing_profiles.sql")
	testhelpers.Ok(t, err, "failed to read migration")
	conn, err := connPool.Acquire(ctx)
	testhelpers.Ok(t, err, "failed to acquire connection")
	defer conn.Release()
	_, err = conn.Conn().PgConn().Exec(ctx, string(migration)).ReadAll()
	testhelpers.Ok(t, err, "failed to run migration")

	assertInvitationProfile(ctx, t, connPool, exact, &idLower)
	assertInvitationProfile(ctx, t, connPool, repeated, &idLower)
	assertInvitationProfile(ctx, t, connPool, otherCase, &idUpper)
	assertInvitationProfile(ctx, t, connPool, alreadyJoined, nil)
	assertInvitationProfile(ctx, t, connPool, unregistered, nil)
	assertInvitationProfile(ctx, t, connPool, alreadyLinked, &idUpper)
}

func seedProfileWithEmail(ctx context.Context, t *testing.T, conn *pgxpool.Pool, email string) int {
	t.Helper()

	id := seedProfile(ctx, t, conn)
	_, err := conn.Exec(ctx, `with account as (insert into accounts (email, password) values ($1, 'hash') returning id_account)
		update profiles set id_account = account.id_account from account where id_profile = $2`, email, id)
	testhelpers.Ok(t, err, "failed to insert account")
	return id
}

func seedInvitation(ctx context.Context, t *testing.T, conn *pgxpool.Pool, idParty int, idProfile *int, email string) int {
	t.Helper()

	var id int
	err := conn.QueryRow(ctx, "insert into invitations (id_party, id_profile, email) values ($1, $2, $3) returning id_invitation", idParty, idProfile, email).Scan(&id)
	testhelpers.Ok(t, err, "failed to insert invitation")
	return id
}

func assertInvitationProfile(ctx context.Context, t *testing.T, conn *pgxpool.Pool, idInvitation int, want *int) {
	t.Helper()

	var got *int
	err := conn.QueryRow(ctx, "select id_profile from invitations where id_invitation = $1", idInvitation).Scan(&got)
	testhelpers.Ok(t, err, "failed to get invitation")
	testhelpers.Equals(t, want, got)
}
