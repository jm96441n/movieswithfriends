package store_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestLinkInvitations(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_link_invitations_schema", baseSchemaName))
	t.Cleanup(connPool.Close)

	idParty := seedParty(ctx, t, connPool, "party")
	idOtherParty := seedParty(ctx, t, connPool, "other party")
	idJoinedParty := seedParty(ctx, t, connPool, "joined party")
	idNew := seedProfile(ctx, t, connPool)
	idOther := seedProfile(ctx, t, connPool)
	partyRepo := store.NewPartyRepository(connPool)
	testhelpers.Ok(t, partyRepo.CreatePartyMember(ctx, idNew, idJoinedParty), "failed to add member")
	// Other members don't matter.
	testhelpers.Ok(t, partyRepo.CreatePartyMember(ctx, idOther, idParty), "failed to add other member")

	linked := []int{
		testhelpers.InsertInvitation(ctx, t, connPool, idParty, nil, "ingrid@example.com"),
		testhelpers.InsertInvitation(ctx, t, connPool, idParty, nil, "ingrid@example.com"),
		testhelpers.InsertInvitation(ctx, t, connPool, idOtherParty, nil, "ingrid@example.com"),
	}
	unlinked := testhelpers.InsertInvitation(ctx, t, connPool, idParty, nil, "not-ingrid@example.com")
	alreadyJoined := testhelpers.InsertInvitation(ctx, t, connPool, idJoinedParty, nil, "ingrid@example.com")
	taken := testhelpers.InsertInvitation(ctx, t, connPool, idParty, &idOther, "ingrid@example.com")

	txn, err := connPool.Begin(ctx)
	testhelpers.Ok(t, err, "failed to begin transaction")
	defer txn.Rollback(ctx)
	err = store.NewInvitationsRepository(connPool).LinkInvitations(ctx, txn, idNew, "ingrid@example.com")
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

func TestCreateInvite(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_create_invite_schema", baseSchemaName))

	idParty := seedParty(ctx, t, connPool, "party")
	idIngrid := seedProfileWithEmail(ctx, t, connPool, "ingrid@example.com")
	seedProfileWithEmail(ctx, t, connPool, "not-ingrid@example.com")

	tests := map[string]struct {
		email string
		want  *int
	}{
		"registered": {email: "ingrid@example.com", want: &idIngrid},
		"unknown":    {email: "sam@example.com"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			alreadyInvited, err := store.NewInvitationsRepository(connPool).CreateInvite(ctx, idParty, tc.email)
			testhelpers.Ok(t, err, "failed to invite")
			testhelpers.Equals(t, false, alreadyInvited)

			var id int
			err = connPool.QueryRow(ctx, "select id_invitation from invitations where id_party = $1 and email = $2", idParty, tc.email).Scan(&id)
			testhelpers.Ok(t, err, "failed to get invitation")
			assertInvitationProfile(ctx, t, connPool, id, tc.want)
		})
	}
}

func TestCreateInvite_Again(t *testing.T) {
	t.Parallel()

	const email = "again@example.com"
	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_create_invite_again_schema", baseSchemaName))
	repo := store.NewInvitationsRepository(connPool)
	idHolder := seedProfileWithEmail(ctx, t, connPool, email)
	idFormerHolder := seedProfileWithEmail(ctx, t, connPool, "changed@example.com")

	// The profiles are those of the invitations to the email, where nil means that the invitation belongs to nobody yet.
	tests := map[string]struct {
		noHolder         bool
		existing, wanted []*int
	}{
		"same holder":                   {existing: []*int{&idHolder}, wanted: []*int{&idHolder}},
		"former and current holder":     {existing: []*int{&idFormerHolder}, wanted: []*int{&idFormerHolder, &idHolder}},
		"unlinked, now held":            {existing: []*int{nil}, wanted: []*int{nil, &idHolder}},
		"nobody has it":                 {noHolder: true, existing: []*int{nil}, wanted: []*int{nil}},
		"former holder, nobody has it":  {noHolder: true, existing: []*int{&idFormerHolder}, wanted: []*int{&idFormerHolder, nil}},
		"duplicates from older version": {existing: []*int{&idHolder, &idHolder}, wanted: []*int{&idHolder, &idHolder}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			invited := email
			if tc.noHolder {
				invited = "nobody@example.com"
			}
			idParty := seedParty(ctx, t, connPool, name)
			t.Cleanup(func() {
				_, err := connPool.Exec(ctx, "delete from invitations; delete from parties")
				testhelpers.Ok(t, err, "failed to delete the party")
			})
			for _, idProfile := range tc.existing {
				testhelpers.InsertInvitation(ctx, t, connPool, idParty, idProfile, invited)
			}
			var first time.Time
			testhelpers.Ok(t, connPool.QueryRow(ctx, "select min(created_at) from invitations").Scan(&first), "failed to get the first date")

			// The second one has nothing left to add.
			for range 2 {
				alreadyInvited, err := repo.CreateInvite(ctx, idParty, invited)
				testhelpers.Ok(t, err, "failed to invite")
				testhelpers.Assert(t, alreadyInvited, "expected the email to be invited already")
			}

			rows, err := connPool.Query(ctx, "select id_profile from invitations order by id_invitation")
			testhelpers.Ok(t, err, "failed to get invitations")
			got, err := pgx.CollectRows(rows, pgx.RowTo[*int])
			testhelpers.Ok(t, err, "failed to read invitations")
			testhelpers.Equals(t, tc.wanted, got)

			listed := 0
			err = repo.GetInvitationsForParty(ctx, idParty, func(_ int, gotEmail string, invitedAt time.Time) {
				listed++
				testhelpers.Equals(t, invited, gotEmail)
				testhelpers.Assert(t, invitedAt.Equal(first), "expected the date of the first invitation %s, got %s", first, invitedAt)
			})
			testhelpers.Ok(t, err, "failed to list invitations")
			testhelpers.Equals(t, 1, listed)
		})
	}
}

func TestCreateInvite_Member(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_create_invite_member_schema", baseSchemaName))
	repo := store.NewInvitationsRepository(connPool)
	partyRepo := store.NewPartyRepository(connPool)
	watcherRepo := store.NewWatcherRepository(connPool)
	// The list of invited parties needs an owner, who is also a member.
	idOwner := seedProfile(ctx, t, connPool)
	idParty, err := partyRepo.CreateParty(ctx, idOwner, "party")
	testhelpers.Ok(t, err, "failed to create party")
	idOtherParty, err := partyRepo.CreateParty(ctx, idOwner, "other party")
	testhelpers.Ok(t, err, "failed to create other party")
	idMember := seedProfileWithEmail(ctx, t, connPool, "member@example.com")

	pending := func(t *testing.T, idParty int) []string {
		t.Helper()
		var emails []string
		err := repo.GetInvitationsForParty(ctx, idParty, func(_ int, email string, _ time.Time) { emails = append(emails, email) })
		testhelpers.Ok(t, err, "failed to list invitations")
		return emails
	}
	invitedTo := func(t *testing.T) []int {
		t.Helper()
		var ids []int
		err := watcherRepo.GetInvitedPartiesForWatcher(ctx, idMember, 10, func(_ context.Context, id int, _ string, _, _, _ int) { ids = append(ids, id) })
		testhelpers.Ok(t, err, "failed to list invited parties")
		return ids
	}

	// The invite does not see a membership that is not committed yet, so it leaves an invitation behind.
	err = partyRepo.RunInTransaction(ctx, func(ctx context.Context, txn store.PartyRepository) error {
		err := txn.CreatePartyMember(ctx, idMember, idParty)
		if err != nil {
			return err
		}
		_, err = repo.CreateInvite(ctx, idParty, "member@example.com")
		return err
	})
	testhelpers.Ok(t, err, "failed to join and invite at the same time")
	// LinkInvitations leaves this one to nobody when a member gets the email.
	testhelpers.InsertInvitation(ctx, t, connPool, idParty, nil, "member@example.com")

	testhelpers.Equals(t, []string(nil), pending(t, idParty))
	testhelpers.Equals(t, []int(nil), invitedTo(t))

	_, err = connPool.Exec(ctx, "delete from invitations")
	testhelpers.Ok(t, err, "failed to delete invitations")
	_, err = repo.CreateInvite(ctx, idParty, "member@example.com")
	testhelpers.Assert(t, errors.Is(err, store.ErrAlreadyMember), "expected %v, got %v", store.ErrAlreadyMember, err)
	var count int
	testhelpers.Ok(t, connPool.QueryRow(ctx, "select count(*) from invitations").Scan(&count), "failed to count invitations")
	testhelpers.Equals(t, 0, count)

	// Being in one party does not matter for another.
	_, err = repo.CreateInvite(ctx, idOtherParty, "member@example.com")
	testhelpers.Ok(t, err, "failed to invite to the other party")
	testhelpers.Equals(t, []string{"member@example.com"}, pending(t, idOtherParty))
	testhelpers.Equals(t, []int{idOtherParty}, invitedTo(t))

	// Once the member has changed their email, others can be invited with it.
	_, err = connPool.Exec(ctx, "update accounts set email = 'changed@example.com' where email = 'member@example.com'")
	testhelpers.Ok(t, err, "failed to change the email")
	_, err = repo.CreateInvite(ctx, idParty, "member@example.com")
	testhelpers.Ok(t, err, "failed to invite with the former email of a member")
	testhelpers.Equals(t, []string{"member@example.com"}, pending(t, idParty))
}

func TestCreateInvite_AtTheSameTime(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_create_invite_same_time_schema", baseSchemaName))
	repo := store.NewInvitationsRepository(connPool)
	idParty := seedParty(ctx, t, connPool, "party")

	var created atomic.Int64
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			alreadyInvited, err := repo.CreateInvite(ctx, idParty, "simultaneous@example.com")
			if err != nil {
				t.Errorf("failed to invite: %v", err)
			} else if !alreadyInvited {
				created.Add(1)
			}
		})
	}
	wg.Wait()

	var count int
	testhelpers.Ok(t, connPool.QueryRow(ctx, "select count(*) from invitations").Scan(&count), "failed to count invitations")
	testhelpers.Equals(t, 1, count)
	testhelpers.Equals(t, int64(1), created.Load())
}

func TestRevokeInvitation(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_revoke_invitation_schema", baseSchemaName))
	repo := store.NewInvitationsRepository(connPool)
	partyRepo := store.NewPartyRepository(connPool)
	const email, otherEmail = "revoked@example.com", "other@example.com"
	idHolder := seedProfileWithEmail(ctx, t, connPool, email)
	idFormerHolder := seedProfileWithEmail(ctx, t, connPool, "changed@example.com")
	idMember := seedProfile(ctx, t, connPool)

	type invitation struct {
		email     string
		idProfile *int
	}
	tests := map[string]struct {
		// The first one is revoked.
		existing []invitation
		// wantLeft are the indexes of the invitations that stay.
		wantLeft []int
		wantErr  error
	}{
		"without an account": {existing: []invitation{{"nobody@example.com", nil}, {otherEmail, nil}}, wantLeft: []int{1}},
		"with an account":    {existing: []invitation{{email, &idHolder}, {otherEmail, nil}}, wantLeft: []int{1}},
		"several for the email": {
			existing: []invitation{{email, &idFormerHolder}, {email, &idHolder}, {email, &idHolder}, {email, nil}, {otherEmail, nil}},
			wantLeft: []int{4},
		},
		// The owner sees the other email in the list and can revoke it separately.
		"same person with another email": {
			existing: []invitation{{"changed@example.com", &idFormerHolder}, {email, &idFormerHolder}, {email, &idHolder}},
			wantLeft: []int{1, 2},
		},
		"leftover of a member":                {existing: []invitation{{email, &idMember}}, wantLeft: []int{0}, wantErr: store.ErrNoRecord},
		"former email of a member, now taken": {existing: []invitation{{email, &idHolder}, {email, &idMember}}, wantLeft: []int{1}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			idParty, idOtherParty := seedParty(ctx, t, connPool, name), seedParty(ctx, t, connPool, "other "+name)
			testhelpers.Ok(t, partyRepo.CreatePartyMember(ctx, idMember, idParty), "failed to add member")
			var ids []int
			for _, i := range tc.existing {
				ids = append(ids, testhelpers.InsertInvitation(ctx, t, connPool, idParty, i.idProfile, i.email))
			}
			revoked := tc.existing[0]
			idElsewhere := testhelpers.InsertInvitation(ctx, t, connPool, idOtherParty, revoked.idProfile, revoked.email)
			left := func(idParty int) []int {
				t.Helper()
				rows, err := connPool.Query(ctx, "select id_invitation from invitations where id_party = $1 order by id_invitation", idParty)
				testhelpers.Ok(t, err, "failed to get invitations")
				got, err := pgx.CollectRows(rows, pgx.RowTo[int])
				testhelpers.Ok(t, err, "failed to read invitations")
				return got
			}

			// The party has to match too.
			for _, id := range []int{idElsewhere, 999999} {
				_, err := repo.RevokeInvitation(ctx, idParty, id)
				testhelpers.Assert(t, errors.Is(err, store.ErrNoRecord), "expected %v, got %v", store.ErrNoRecord, err)
			}
			testhelpers.Equals(t, ids, left(idParty))

			got, err := repo.RevokeInvitation(ctx, idParty, ids[0])
			if tc.wantErr != nil {
				testhelpers.Assert(t, errors.Is(err, tc.wantErr), "expected %v, got %v", tc.wantErr, err)
				testhelpers.Equals(t, "", got)
			} else {
				testhelpers.Ok(t, err, "failed to revoke")
				testhelpers.Equals(t, revoked.email, got)
				_, err = repo.RevokeInvitation(ctx, idParty, ids[0])
				testhelpers.Assert(t, errors.Is(err, store.ErrNoRecord), "expected %v, got %v", store.ErrNoRecord, err)
			}

			var wantLeft []int
			for _, i := range tc.wantLeft {
				wantLeft = append(wantLeft, ids[i])
			}
			testhelpers.Equals(t, fmt.Sprint(wantLeft), fmt.Sprint(left(idParty)))
			testhelpers.Equals(t, []int{idElsewhere}, left(idOtherParty))
		})
	}
}

// The ID in the list is that of an invitation that can be revoked, even if the email also has a leftover one of a member.
func TestGetInvitationsForParty_ListsRevocableID(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_list_revocable_invitation_schema", baseSchemaName))
	repo := store.NewInvitationsRepository(connPool)
	idParty, idMember := seedParty(ctx, t, connPool, "party"), seedProfile(ctx, t, connPool)
	testhelpers.Ok(t, store.NewPartyRepository(connPool).CreatePartyMember(ctx, idMember, idParty), "failed to add member")
	testhelpers.InsertInvitation(ctx, t, connPool, idParty, &idMember, "listed@example.com")
	want := testhelpers.InsertInvitation(ctx, t, connPool, idParty, nil, "listed@example.com")

	var got []int
	err := repo.GetInvitationsForParty(ctx, idParty, func(id int, _ string, _ time.Time) { got = append(got, id) })
	testhelpers.Ok(t, err, "failed to list invitations")
	testhelpers.Equals(t, []int{want}, got)
}

func TestInvitedEmailLock(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_invited_email_lock_schema", baseSchemaName))
	repo := store.NewInvitationsRepository(connPool)

	idParty := seedParty(ctx, t, connPool, "party")
	idIngrid := seedProfile(ctx, t, connPool)
	idSam := seedProfile(ctx, t, connPool)

	link := func(ctx context.Context, idProfile int, email string) error {
		txn, err := connPool.Begin(ctx)
		if err != nil {
			return err
		}
		defer txn.Rollback(context.WithoutCancel(ctx))
		err = repo.LinkInvitations(ctx, txn, idProfile, email)
		if err != nil {
			return err
		}
		return txn.Commit(ctx)
	}

	// This holds the lock on the email during all subtests. Advisory locks apply to the whole database rather than one
	// schema, so no other test here may use the emails of this one.
	holder, err := connPool.Begin(ctx)
	testhelpers.Ok(t, err, "failed to begin transaction")
	defer holder.Rollback(ctx)
	testhelpers.Ok(t, repo.LinkInvitations(ctx, holder, idIngrid, "locked@example.com"), "failed to link invitations")

	waiting := map[string]func(ctx context.Context) error{
		"inviting": func(ctx context.Context) error {
			_, err := repo.CreateInvite(ctx, idParty, "locked@example.com")
			return err
		},
		"linking": func(ctx context.Context) error { return link(ctx, idSam, "locked@example.com") },
	}
	for name, wait := range waiting {
		t.Run(name+" stops waiting when canceled", func(t *testing.T) {
			waitCtx, cancelWait := context.WithCancel(ctx)
			defer cancelWait()
			done := make(chan error, 1)
			go func() { done <- wait(waitCtx) }()
			testhelpers.WaitForBlockedBy(ctx, t, connPool, holder.Conn().PgConn().PID())
			cancelWait()

			err := <-done
			testhelpers.Assert(t, errors.Is(err, context.Canceled), "expected %v, got %v", context.Canceled, err)
			var invitations int
			testhelpers.Ok(t, connPool.QueryRow(ctx, "select count(*) from invitations where email = 'locked@example.com'").Scan(&invitations), "failed to count invitations")
			testhelpers.Equals(t, 0, invitations)
		})
	}

	// These would wait until the context times out if they needed the same lock.
	t.Run("other emails do not wait", func(t *testing.T) {
		_, err := repo.CreateInvite(ctx, idParty, "not-locked@example.com")
		testhelpers.Ok(t, err, "failed to invite")
		testhelpers.Ok(t, link(ctx, idSam, "not-locked@example.com"), "failed to link invitations")
	})
}

func TestLinkInvitationsMigration(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_link_invitations_migration_schema", baseSchemaName))
	t.Cleanup(connPool.Close)

	idParty := seedParty(ctx, t, connPool, "party")
	idJoinedParty := seedParty(ctx, t, connPool, "joined party")
	// Later migrations only allow normalized emails.
	_, err := connPool.Exec(ctx, `alter table accounts drop constraint accounts_email_normalized;
		alter table invitations drop constraint invitations_email_normalized`)
	testhelpers.Ok(t, err, "failed to drop constraints")
	idUpper := seedProfileWithEmail(ctx, t, connPool, "Ingrid@example.com")
	idLower := seedProfileWithEmail(ctx, t, connPool, "ingrid@example.com")
	testhelpers.Ok(t, store.NewPartyRepository(connPool).CreatePartyMember(ctx, idLower, idJoinedParty), "failed to add member")

	exact := testhelpers.InsertInvitation(ctx, t, connPool, idParty, nil, "ingrid@example.com")
	repeated := testhelpers.InsertInvitation(ctx, t, connPool, idParty, nil, "ingrid@example.com")
	otherCase := testhelpers.InsertInvitation(ctx, t, connPool, idParty, nil, "INGRID@example.com")
	alreadyJoined := testhelpers.InsertInvitation(ctx, t, connPool, idJoinedParty, nil, "ingrid@example.com")
	unregistered := testhelpers.InsertInvitation(ctx, t, connPool, idParty, nil, "sam@example.com")
	alreadyLinked := testhelpers.InsertInvitation(ctx, t, connPool, idParty, &idUpper, "ingrid@example.com")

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

func assertInvitationProfile(ctx context.Context, t *testing.T, conn *pgxpool.Pool, idInvitation int, want *int) {
	t.Helper()

	var got *int
	err := conn.QueryRow(ctx, "select id_profile from invitations where id_invitation = $1", idInvitation).Scan(&got)
	testhelpers.Ok(t, err, "failed to get invitation")
	testhelpers.Equals(t, want, got)
}
