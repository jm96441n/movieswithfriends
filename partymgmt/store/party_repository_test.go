package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

const baseSchemaName = "partymgmt"

func TestGetPartyByID(t *testing.T) {
	ctx := context.Background()

	t.Parallel()
	schemaName := fmt.Sprintf("%s_get_party_by_id_schema", baseSchemaName)
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	repo := store.NewPartyRepository(connPool)
	idParty := seedParty(ctx, t, connPool, "test-party")

	testCases := map[string]struct {
		idParty           int
		expectedErr       error
		expectedPartyName string
	}{
		"partyExists": {
			idParty:           idParty,
			expectedErr:       nil,
			expectedPartyName: "test-party",
		},
		"partyDoesNotExist": {
			idParty:           0,
			expectedErr:       store.ErrNoRecord,
			expectedPartyName: "",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(tt *testing.T) {
			res, err := repo.GetPartyByID(ctx, tc.idParty)
			testhelpers.Assert(t, errors.Is(err, tc.expectedErr), "expected %v, got %v", tc.expectedErr, err)
			testhelpers.Assert(t, tc.expectedPartyName == res.Name, "expected %v, got %v", tc.expectedPartyName, res.Name)
			testhelpers.Assert(t, tc.idParty == res.ID, "expected %v, got %v", tc.idParty, res.ID)
		})
	}
}

func TestCreatePartySuccess(t *testing.T) {
	ctx := context.Background()

	t.Parallel()
	schemaName := fmt.Sprintf("%s_create_party_success_schema", baseSchemaName)
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	repo := store.NewPartyRepository(connPool)

	// create profile
	idMember := seedProfile(ctx, t, connPool)

	originalPartyCount := getPartyCount(ctx, t, connPool)

	partyID, err := repo.CreateParty(context.Background(), idMember, "test-party")

	// ensure no error from creation
	testhelpers.Ok(t, err, "expected error to be nil, got %v", err)

	// ensure party was persited
	got := getPartyCount(ctx, t, connPool)
	want := originalPartyCount + 1
	testhelpers.Assert(t, got == want, "expected %v, got %v", want, got)

	// ensure user is owner of party
	idOwner := getOwnerForParty(ctx, t, connPool, partyID)
	testhelpers.Assert(t, idOwner == idMember, "expected %v, got %v", idMember, idOwner)

	// check values are correct
	gotPartyName := getPartyName(ctx, t, connPool, partyID)
	testhelpers.Assert(t, gotPartyName == "test-party", "expected %v, got %v", "test-party", gotPartyName)
}

func TestRenameParty(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, baseSchemaName+"_rename_party_schema")
	t.Cleanup(connPool.Close)
	repo := store.NewPartyRepository(connPool)

	idParty, err := repo.CreateParty(ctx, seedProfile(ctx, t, connPool), "test-party")
	testhelpers.Ok(t, err, "failed to create party")
	idOther := seedParty(ctx, t, connPool, "other-party")

	// row returns the columns of a party that renaming must keep.
	row := func(id int) string {
		t.Helper()
		var row string
		err := connPool.QueryRow(ctx, "select (to_jsonb(p) - 'name' - 'updated_at')::text from parties p where id_party = $1", id).Scan(&row)
		testhelpers.Ok(t, err, "failed to get party")
		return row
	}
	party, other := row(idParty), row(idOther)

	// Names do not have to be unique.
	testhelpers.Ok(t, repo.RenameParty(ctx, idParty, "other-party"), "failed to rename party")

	name := getPartyName(ctx, t, connPool, idParty)
	testhelpers.Equals(t, "other-party", name)
	testhelpers.Equals(t, party, row(idParty))
	testhelpers.Equals(t, other, row(idOther))

	var updated, otherUpdated bool
	err = connPool.QueryRow(ctx, "select coalesce(updated_at between now() - interval '1 minute' and now(), false) from parties where id_party = $1", idParty).Scan(&updated)
	testhelpers.Ok(t, err, "failed to get updated_at")
	testhelpers.Assert(t, updated, "expected updated_at to be set to the current time")
	err = connPool.QueryRow(ctx, "select updated_at is not null from parties where id_party = $1", idOther).Scan(&otherUpdated)
	testhelpers.Ok(t, err, "failed to get updated_at")
	testhelpers.Assert(t, !otherUpdated, "expected the other party to be unchanged")

	err = repo.RenameParty(ctx, 0, "new-name")
	testhelpers.Assert(t, errors.Is(err, store.ErrNoRecord), "expected %v, got %v", store.ErrNoRecord, err)
}

func TestCreatePartyMember(t *testing.T) {
	ctx := context.Background()
	testCases := map[string]struct {
		expectedErr                      error
		backgroundSeedFn                 func(context.Context, *testing.T, *pgxpool.Pool, int, int)
		expectedPartyMemberCountIncrease int
	}{
		"successAddMember": {
			expectedErr:                      nil,
			backgroundSeedFn:                 func(ctx context.Context, t *testing.T, conn *pgxpool.Pool, id int, partyID int) {},
			expectedPartyMemberCountIncrease: 1,
		},
		"memberAlreadyExistsInParty": {
			expectedErr: store.ErrMemberPartyCombinationNotUnique,
			backgroundSeedFn: func(ctx context.Context, t *testing.T, conn *pgxpool.Pool, id int, partyID int) {
				query := `insert into party_members (id_member, id_party) values($1, $2)`
				_, err := conn.Exec(ctx, query, id, partyID)
				testhelpers.Ok(t, err, "failed to insert party member")
			},
			expectedPartyMemberCountIncrease: 0,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(tt *testing.T) {
			tt.Parallel()
			schemaName := fmt.Sprintf("%s_create_party_member_%s_schema", baseSchemaName, name)
			connPool := testhelpers.SetupConnPool(ctx, t, schemaName)

			t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })

			// create party and profile
			idParty := seedParty(ctx, t, connPool, "test-party")
			idMember := seedProfile(ctx, t, connPool)

			// run the test specific seeding
			tc.backgroundSeedFn(ctx, t, connPool, idMember, idParty)

			originalPartyMemberCount := getPartyMemberCount(ctx, t, connPool, idParty)

			repo := store.NewPartyRepository(connPool)

			err := repo.CreatePartyMember(context.Background(), idMember, idParty)
			// ensure we got the expected error
			testhelpers.Assert(t, errors.Is(err, tc.expectedErr), "expected %v, got %v", tc.expectedErr, err)

			// check that the party member count increased
			got := getPartyMemberCount(ctx, t, connPool, idParty)
			want := originalPartyMemberCount + tc.expectedPartyMemberCountIncrease
			testhelpers.Assert(t, got == want, "expected %v, got %v", want, got)
		})
	}
}

func TestCreatePartyMember_ExistingMemberKeepsTransactionUsable(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	schemaName := baseSchemaName + "_create_party_member_in_transaction_schema"
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })

	idParty := seedParty(ctx, t, connPool, "test-party")
	idMember := seedProfile(ctx, t, connPool)
	idOther := seedProfile(ctx, t, connPool)

	repo := store.NewPartyRepository(connPool)
	testhelpers.Ok(t, repo.CreatePartyMember(ctx, idMember, idParty), "failed to add member")

	err := repo.RunInTransaction(ctx, func(ctx context.Context, tx store.PartyRepository) error {
		err := tx.CreatePartyMember(ctx, idMember, idParty)
		testhelpers.Assert(t, errors.Is(err, store.ErrMemberPartyCombinationNotUnique), "expected %v, got %v", store.ErrMemberPartyCombinationNotUnique, err)
		return tx.CreatePartyMember(ctx, idOther, idParty)
	})
	testhelpers.Ok(t, err, "expected the transaction to commit")
	testhelpers.Equals(t, 2, getPartyMemberCount(ctx, t, connPool, idParty))
}

func TestRemoveMember(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	schemaName := baseSchemaName + "_remove_member_schema"
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	repo := store.NewPartyRepository(connPool)

	const unwatched, selected, watched = store.WatchStatusUnwatched, store.WatchStatusSelected, store.WatchStatusWatched
	const email, formerEmail, otherEmail = "mia@example.com", "mia.old@example.com", "tom@example.com"

	// fixture is a party with an owner, a member and another member, who are also together in a second party.
	type fixture struct {
		idParty, idSecondParty         int
		idOwner, idMember, idTom       int
		membership, link               string
		openMovies                     []string
		linkedInvites, unlinkedInvites []string
	}
	exec := func(t *testing.T, sql string, args ...any) {
		t.Helper()
		_, err := connPool.Exec(ctx, sql, args...)
		testhelpers.Ok(t, err, "failed to run %q", sql)
	}
	setup := func(t *testing.T) fixture {
		t.Helper()
		t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })

		f := fixture{
			idOwner:  seedProfile(ctx, t, connPool),
			idMember: seedProfileWithEmail(ctx, t, connPool, email),
			idTom:    seedProfileWithEmail(ctx, t, connPool, otherEmail),
		}
		exec(t, "update profiles set first_name = 'Mia', last_name = 'Moss' where id_profile = $1", f.idMember)

		for i, id := range []*int{&f.idParty, &f.idSecondParty} {
			idParty, err := repo.CreateParty(ctx, f.idOwner, fmt.Sprintf("party-%d", i+1))
			testhelpers.Ok(t, err, "failed to create party")
			*id = idParty
			testhelpers.Ok(t, repo.CreatePartyMember(ctx, f.idMember, idParty), "failed to add member")
			testhelpers.Ok(t, repo.CreatePartyMember(ctx, f.idTom, idParty), "failed to add other member")
			_, err = repo.CreateInviteToken(ctx, idParty, fmt.Sprintf("token-%d", i+1))
			testhelpers.Ok(t, err, "failed to create invite link")
		}
		f.membership = fmt.Sprintf("member: party %d, profile %d", f.idParty, f.idMember)
		f.link = fmt.Sprintf("invite link: party %d, token-1", f.idParty)

		for _, status := range []store.WatchStatusEnum{unwatched, unwatched, selected} {
			id := seedPartyMovie(ctx, t, connPool, f.idParty, f.idMember, status)
			f.openMovies = append(f.openMovies, fmt.Sprintf("movie %d: party %d, added by %d, %s", id, f.idParty, f.idMember, status))
		}
		seedPartyMovie(ctx, t, connPool, f.idParty, f.idMember, watched)
		seedPartyMovie(ctx, t, connPool, f.idSecondParty, f.idMember, unwatched)
		seedPartyMovie(ctx, t, connPool, f.idSecondParty, f.idMember, selected)
		for _, idAddedBy := range []int{f.idOwner, f.idTom} {
			seedPartyMovie(ctx, t, connPool, f.idParty, idAddedBy, unwatched)
			seedPartyMovie(ctx, t, connPool, f.idParty, idAddedBy, watched)
		}

		for _, invited := range []string{email, email, formerEmail} {
			id := testhelpers.InsertInvitation(ctx, t, connPool, f.idParty, &f.idMember, invited)
			f.linkedInvites = append(f.linkedInvites, fmt.Sprintf("invitation %d: party %d, profile %d, %s", id, f.idParty, f.idMember, invited))
		}
		for range 2 {
			id := testhelpers.InsertInvitation(ctx, t, connPool, f.idParty, nil, email)
			f.unlinkedInvites = append(f.unlinkedInvites, fmt.Sprintf("invitation %d: party %d, profile none, %s", id, f.idParty, email))
		}
		testhelpers.InsertInvitation(ctx, t, connPool, f.idParty, &f.idTom, otherEmail)
		testhelpers.InsertInvitation(ctx, t, connPool, f.idParty, nil, otherEmail)
		testhelpers.InsertInvitation(ctx, t, connPool, f.idParty, nil, "nobody@example.com")
		testhelpers.InsertInvitation(ctx, t, connPool, f.idSecondParty, &f.idMember, email)
		testhelpers.InsertInvitation(ctx, t, connPool, f.idSecondParty, nil, email)
		return f
	}

	// getRows describes everything that removing a member could change, one line per row.
	getRows := func(t *testing.T) []string {
		t.Helper()
		var rows []string
		err := connPool.QueryRow(ctx, `
			SELECT array_agg(line ORDER BY line) FROM (
				SELECT format('member: party %s, profile %s', id_party, id_member) AS line FROM party_members
				UNION ALL
				SELECT format('movie %s: party %s, added by %s, %s', id_movie, id_party, id_added_by, watch_status) FROM party_movies
				UNION ALL
				SELECT format('invitation %s: party %s, profile %s, %s', id_invitation, id_party, coalesce(id_profile::text, 'none'), email) FROM invitations
				UNION ALL
				SELECT format('invite link: party %s, %s', id_party, invite_token) FROM parties WHERE invite_token IS NOT NULL
				UNION ALL
				SELECT format('party %s: owner %s, %s', id_party, id_owner, name) FROM parties
			) lines`).Scan(&rows)
		testhelpers.Ok(t, err, "failed to get rows")
		return rows
	}

	removedMia := store.RemovedMember{FirstName: "Mia", LastName: "Moss", PartyName: "party-1"}
	removedMiaAndLink := removedMia
	removedMiaAndLink.InviteLinkDisabled = true
	errIs := func(want error) func(error) bool {
		return func(err error) bool { return errors.Is(err, want) }
	}

	tests := map[string]struct {
		// prepare changes the fixture, including whom to remove from which party.
		prepare  func(t *testing.T, f *fixture)
		keepLink bool
		want     store.RemovedMember
		wantErr  func(error) bool
		// wantGone returns the rows that are deleted. All others have to stay as they are.
		wantGone func(f fixture) []string
	}{
		"with the invite link": {
			want: removedMiaAndLink,
			wantGone: func(f fixture) []string {
				return slices.Concat([]string{f.membership, f.link}, f.openMovies, f.linkedInvites, f.unlinkedInvites)
			},
		},
		"without the invite link": {
			keepLink: true,
			want:     removedMia,
			wantGone: func(f fixture) []string {
				return slices.Concat([]string{f.membership}, f.openMovies, f.linkedInvites, f.unlinkedInvites)
			},
		},
		"party has no invite link": {
			prepare: func(t *testing.T, f *fixture) {
				exec(t, "update parties set invite_token = null where id_party = $1", f.idParty)
			},
			want: removedMia,
			wantGone: func(f fixture) []string {
				return slices.Concat([]string{f.membership}, f.openMovies, f.linkedInvites, f.unlinkedInvites)
			},
		},
		"member without an account": {
			prepare: func(t *testing.T, f *fixture) {
				exec(t, "update profiles set id_account = null where id_profile = $1", f.idMember)
			},
			want: removedMiaAndLink,
			wantGone: func(f fixture) []string {
				return slices.Concat([]string{f.membership, f.link}, f.openMovies, f.linkedInvites)
			},
		},
		"owner": {
			prepare: func(_ *testing.T, f *fixture) { f.idMember = f.idOwner },
			wantErr: errIs(store.ErrMemberIsOwner),
		},
		// Their invitations are still there, and have to survive the rollback.
		"not a member": {
			prepare: func(t *testing.T, f *fixture) {
				exec(t, "delete from party_members where id_party = $1 and id_member = $2", f.idParty, f.idMember)
			},
			wantErr: errIs(store.ErrNoRecord),
		},
		"missing party": {
			prepare: func(_ *testing.T, f *fixture) { f.idParty = 999999 },
			wantErr: errIs(store.ErrNoRecord),
		},
		"last step fails": {
			prepare: func(t *testing.T, _ *fixture) {
				exec(t, `create function refuse_update() returns trigger language plpgsql as $$ begin raise exception 'refused'; end $$`)
				t.Cleanup(func() { exec(t, "drop function refuse_update cascade") })
				exec(t, "create trigger refuse_update before update on parties for each row execute function refuse_update()")
			},
			wantErr: func(err error) bool {
				var pgErr *pgconn.PgError
				return errors.As(err, &pgErr) && pgErr.Message == "refused"
			},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			if tc.prepare != nil {
				tc.prepare(t, &f)
			}
			before := getRows(t)
			want := before
			if tc.wantGone != nil {
				gone := tc.wantGone(f)
				want = slices.DeleteFunc(slices.Clone(before), func(row string) bool { return slices.Contains(gone, row) })
				if len(before)-len(want) != len(gone) {
					t.Fatalf("the rows to delete are not all there before the removal\nto delete:\n  %s\nbefore:\n  %s",
						strings.Join(gone, "\n  "), strings.Join(before, "\n  "))
				}
			}

			got, err := repo.RemoveMember(ctx, f.idParty, f.idMember, !tc.keepLink)

			if tc.wantErr == nil && err != nil || tc.wantErr != nil && !tc.wantErr(err) {
				t.Errorf("removing profile %d from party %d returned the wrong error: %v", f.idMember, f.idParty, err)
			}
			if got != tc.want {
				t.Errorf("removing profile %d from party %d: expected %#v, got %#v", f.idMember, f.idParty, tc.want, got)
			}
			if rows := getRows(t); !slices.Equal(want, rows) {
				t.Errorf("removing profile %d from party %d left the wrong rows\nexpected:\n  %s\ngot:\n  %s",
					f.idMember, f.idParty, strings.Join(want, "\n  "), strings.Join(rows, "\n  "))
			}
		})
	}
}

func seedParty(ctx context.Context, t *testing.T, conn *pgxpool.Pool, name string) int {
	t.Helper()
	var idParty int
	err := conn.QueryRow(ctx, "insert into parties (name) values($1) returning id_party", name).Scan(&idParty)
	testhelpers.Ok(t, err, "failed to insert party")

	return idParty
}

func seedProfile(ctx context.Context, t *testing.T, conn *pgxpool.Pool) int {
	var idMember int

	err := conn.QueryRow(ctx, "insert into profiles (first_name, last_name) values($1, $2) returning id_profile", "tom", "bomba").Scan(&idMember)

	testhelpers.Ok(t, err, "failed to insert profile")
	return idMember
}

func getPartyMemberCount(ctx context.Context, t *testing.T, conn *pgxpool.Pool, partyID int) int {
	t.Helper()
	var count int
	err := conn.QueryRow(ctx, "select count(*) from party_members where id_party = $1", partyID).Scan(&count)
	testhelpers.Ok(t, err, "failed to get party member count")
	return count
}

func getPartyCount(ctx context.Context, t *testing.T, conn *pgxpool.Pool) int {
	t.Helper()
	var count int
	err := conn.QueryRow(ctx, "select count(*) from parties").Scan(&count)
	testhelpers.Ok(t, err, "failed to get party count")
	return count
}

func getOwnerForParty(ctx context.Context, t *testing.T, conn *pgxpool.Pool, partyID int) int {
	t.Helper()
	var idOwner int
	err := conn.QueryRow(ctx, "select id_owner from parties where id_party = $1", partyID).Scan(&idOwner)
	testhelpers.Ok(t, err, "failed to get owner for party")
	return idOwner
}

func getPartyName(ctx context.Context, t *testing.T, conn *pgxpool.Pool, partyID int) string {
	t.Helper()
	var name string
	err := conn.QueryRow(ctx, "select name from parties where id_party = $1", partyID).Scan(&name)
	testhelpers.Ok(t, err, "failed to get party name")
	return name
}

func TestGetRecentActivity(t *testing.T) {
	ctx := context.Background()

	t.Parallel()
	schemaName := fmt.Sprintf("%s_get_recent_activity_schema", baseSchemaName)
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	repo := store.NewPartyRepository(connPool)

	idOwner := seedProfile(ctx, t, connPool)
	idMember := seedProfile(ctx, t, connPool)
	idParty := seedParty(ctx, t, connPool, "test-party")
	idOtherParty := seedParty(ctx, t, connPool, "other-party")

	exec := func(query string, args ...any) {
		t.Helper()
		_, err := connPool.Exec(ctx, query, args...)
		testhelpers.Ok(t, err, "failed to seed activity")
	}
	day := func(n int) time.Time { return time.Date(2026, time.March, n, 12, 0, 0, 0, time.UTC) }
	addMovie := func(idParty int, title string, addedOn time.Time, status store.WatchStatusEnum, watchedOn *time.Time) {
		t.Helper()
		var idMovie int
		err := connPool.QueryRow(ctx, "insert into movies (title, poster_url, tmdb_id, overview, tagline) values ($1, '', $2, '', '') returning id_movie", title, nextTMDBID()).Scan(&idMovie)
		testhelpers.Ok(t, err, "failed to insert movie")
		exec("insert into party_movies (id_party, id_movie, id_added_by, created_at, watch_status, watch_date) values ($1, $2, $3, $4, $5, $6)", idParty, idMovie, idMember, addedOn, status, watchedOn)
	}

	exec("update parties set id_owner = $1", idOwner)
	exec("insert into party_members (id_party, id_member, created_at) values ($1, $2, $3), ($1, $4, $5)", idParty, idOwner, day(1), idMember, day(2))
	watchedOn := day(5)
	addMovie(idParty, "Heat", day(3), store.WatchStatusWatched, &watchedOn)
	addMovie(idParty, "Alien", day(4), store.WatchStatusUnwatched, nil)
	addMovie(idParty, "Undated", day(6), store.WatchStatusWatched, nil)
	addMovie(idOtherParty, "Elsewhere", day(7), store.WatchStatusUnwatched, nil)

	want := []string{
		"added tom Undated 6",
		"watched  Heat 5",
		"added tom Alien 4",
		"added tom Heat 3",
		"joined tom  2",
		"created tom  1",
	}

	for name, limit := range map[string]int{"all": 10, "limited": 2} {
		t.Run(name, func(t *testing.T) {
			var got []string
			err := repo.GetRecentActivity(ctx, idParty, limit, func(kind store.ActivityKind, occurredAt time.Time, firstName, _ string, _ int, title string) {
				got = append(got, fmt.Sprintf("%s %s %s %d", kind, firstName, title, occurredAt.UTC().Day()))
			})
			testhelpers.Ok(t, err, "failed to get recent activity")
			testhelpers.Equals(t, want[:min(limit, len(want))], got)
		})
	}
}

func TestSelectMovieForParty(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	schemaName := baseSchemaName + "_select_movie_for_party_schema"
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })
	repo := store.NewPartyRepository(connPool)
	ann, bob := seedProfile(ctx, t, connPool), seedProfile(ctx, t, connPool)

	const unwatched, selected, watched = store.WatchStatusUnwatched, store.WatchStatusSelected, store.WatchStatusWatched
	type movie struct {
		addedBy int
		status  store.WatchStatusEnum
	}

	tests := map[string]struct {
		movies []movie
		// wantPicks are the indexes of the movies that can be picked.
		wantPicks []int
	}{
		"no movies":                              {},
		"nothing unwatched":                      {movies: []movie{{ann, watched}, {bob, watched}}},
		"one member watched all of theirs":       {movies: []movie{{ann, watched}, {ann, watched}, {bob, unwatched}}, wantPicks: []int{2}},
		"only the selected movie is left":        {movies: []movie{{ann, selected}, {bob, watched}}, wantPicks: []int{0}},
		"the selected movie is not picked again": {movies: []movie{{ann, selected}, {ann, unwatched}, {bob, watched}}, wantPicks: []int{1}},
		"the selected one was the member's last": {movies: []movie{{ann, selected}, {bob, unwatched}}, wantPicks: []int{1}},
		"several members":                        {movies: []movie{{ann, unwatched}, {ann, unwatched}, {bob, unwatched}}, wantPicks: []int{0, 1, 2}},
		"several selected movies become one":     {movies: []movie{{ann, selected}, {bob, selected}}, wantPicks: []int{0, 1}},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			picked := map[int]bool{}
			// Enough rounds to see every possible pick.
			for range 40 {
				idParty := seedParty(ctx, t, connPool, "test-party")
				want := map[int]store.WatchStatusEnum{}
				ids := make([]int, len(tc.movies))
				for i, m := range tc.movies {
					ids[i] = seedPartyMovie(ctx, t, connPool, idParty, m.addedBy, m.status)
					want[ids[i]] = m.status
				}

				err := repo.SelectMovieForParty(ctx, idParty)
				got := getMovieStatuses(ctx, t, connPool, idParty)
				if len(tc.wantPicks) == 0 {
					testhelpers.Assert(t, errors.Is(err, store.ErrNoMovieToPick), "expected %v, got %v", store.ErrNoMovieToPick, err)
					testhelpers.Equals(t, want, got)
					continue
				}
				testhelpers.Ok(t, err, "failed to select movie")

				// Exactly one movie is selected, and the others are unwatched unless they were watched.
				for i, m := range tc.movies {
					if m.status == selected {
						want[ids[i]] = unwatched
					}
					if got[ids[i]] == selected {
						picked[i] = true
						want[ids[i]] = selected
					}
				}
				testhelpers.Equals(t, want, got)
				testhelpers.Equals(t, 1, countStatus(got, selected))
			}

			want := map[int]bool{}
			for _, i := range tc.wantPicks {
				want[i] = true
			}
			testhelpers.Equals(t, want, picked)
		})
	}

	t.Run("members have equal chances", func(t *testing.T) {
		idParty := seedParty(ctx, t, connPool, "test-party")
		for range 19 {
			seedPartyMovie(ctx, t, connPool, idParty, ann, unwatched)
		}
		idBobs := seedPartyMovie(ctx, t, connPool, idParty, bob, unwatched)

		bobs := 0
		for range 200 {
			_, err := connPool.Exec(ctx, "update party_movies set watch_status = 'unwatched' where id_party = $1", idParty)
			testhelpers.Ok(t, err, "failed to reset movies")
			testhelpers.Ok(t, repo.SelectMovieForParty(ctx, idParty), "failed to select movie")
			if getMovieStatuses(ctx, t, connPool, idParty)[idBobs] == selected {
				bobs++
			}
		}
		// About 100 are expected, but only 10 if every movie had the same chance.
		testhelpers.Assert(t, bobs > 50 && bobs < 150, "expected about 100 of 200 picks to be Bob's, got %d", bobs)
	})
}

func TestSelectMovieForParty_Concurrent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	schemaName := baseSchemaName + "_select_movie_concurrently_schema"
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })
	repo := store.NewPartyRepository(connPool)
	idMember := seedProfile(ctx, t, connPool)

	for range 30 {
		idParty := seedParty(ctx, t, connPool, "test-party")
		want := map[int]store.WatchStatusEnum{}
		var toWatch []int
		for i := range 8 {
			id := seedPartyMovie(ctx, t, connPool, idParty, idMember, store.WatchStatusUnwatched)
			want[id] = store.WatchStatusUnwatched
			if i < 4 {
				toWatch = append(toWatch, id)
				want[id] = store.WatchStatusWatched
			}
		}

		var wg sync.WaitGroup
		errs := make(chan error, 2*len(toWatch))
		for _, idMovie := range toWatch {
			wg.Go(func() { errs <- repo.SelectMovieForParty(ctx, idParty) })
			wg.Go(func() { errs <- repo.MarkPartyMovieAsWatched(ctx, idParty, idMovie) })
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			testhelpers.Ok(t, err, "failed to pick or watch a movie")
		}

		// Watched movies stay watched. The last pick may have been one of them, so there can be no selected movie.
		got := getMovieStatuses(ctx, t, connPool, idParty)
		testhelpers.Assert(t, countStatus(got, store.WatchStatusSelected) <= 1, "expected at most one selected movie, got %v", got)
		for id, status := range got {
			if status == store.WatchStatusSelected && want[id] == store.WatchStatusUnwatched {
				want[id] = status
			}
		}
		testhelpers.Equals(t, want, got)
	}
}

var seededMovies atomic.Int64

// nextTMDBID returns a new ID that is higher than those the tests choose themselves.
func nextTMDBID() int64 {
	return 1_000_000 + seededMovies.Add(1)
}

func seedPartyMovie(ctx context.Context, t *testing.T, conn *pgxpool.Pool, idParty, idAddedBy int, status store.WatchStatusEnum) int {
	t.Helper()
	var idMovie int
	err := conn.QueryRow(ctx, "insert into movies (title, poster_url, tmdb_id, overview, tagline) values ('Heat', '', $1, '', '') returning id_movie", nextTMDBID()).Scan(&idMovie)
	testhelpers.Ok(t, err, "failed to insert movie")
	_, err = conn.Exec(ctx, "insert into party_movies (id_party, id_movie, id_added_by, watch_status) values ($1, $2, $3, $4)", idParty, idMovie, idAddedBy, status)
	testhelpers.Ok(t, err, "failed to add movie to party")
	return idMovie
}

func getMovieStatuses(ctx context.Context, t *testing.T, conn *pgxpool.Pool, idParty int) map[int]store.WatchStatusEnum {
	t.Helper()
	statuses := map[int]store.WatchStatusEnum{}
	rows, err := conn.Query(ctx, "select id_movie, watch_status from party_movies where id_party = $1", idParty)
	testhelpers.Ok(t, err, "failed to get movies")
	defer rows.Close()
	for rows.Next() {
		var (
			id     int
			status store.WatchStatusEnum
		)
		testhelpers.Ok(t, rows.Scan(&id, &status), "failed to scan movie")
		statuses[id] = status
	}
	testhelpers.Ok(t, rows.Err(), "failed to read movies")
	return statuses
}

func countStatus(statuses map[int]store.WatchStatusEnum, status store.WatchStatusEnum) int {
	n := 0
	for _, s := range statuses {
		if s == status {
			n++
		}
	}
	return n
}

func TestGetMoviesForParty_Details(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	schemaName := baseSchemaName + "_movies_for_party_details_schema"
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })
	repo := store.NewPartyRepository(connPool)
	idProfile := seedProfile(ctx, t, connPool)
	idParty := seedParty(ctx, t, connPool, "test-party")

	complete := seedPartyMovie(ctx, t, connPool, idParty, idProfile, store.WatchStatusSelected)
	_, err := connPool.Exec(ctx, `update movies set runtime = 170, rating = 7.853, release_date = '1995-12-15', tagline = 'A Los Angeles crime saga',
		trailer_url = 'https://www.youtube.com/watch?v=heat', genres = '{Crime,Drama}' where id_movie = $1`, complete)
	testhelpers.Ok(t, err, "failed to set details")
	nulls := seedPartyMovie(ctx, t, connPool, idParty, idProfile, store.WatchStatusUnwatched)
	// This is how a movie is saved when TMDB does not know its details.
	empty, err := store.NewMoviesRepository(connPool).CreateMovie(ctx, store.CreateMovieParams{Title: "Empty", Genres: []string{}})
	testhelpers.Ok(t, err, "failed to create movie")
	testhelpers.Ok(t, repo.AddMovieToParties(ctx, []int{idParty}, empty, idProfile), "failed to add movie")

	type details struct {
		ID          int      `json:"id_movie"`
		Runtime     *int     `json:"runtime"`
		Rating      *float64 `json:"rating"`
		ReleaseDate *string  `json:"release_date"`
		Tagline     string   `json:"tagline"`
		TrailerURL  *string  `json:"trailer_url"`
		Genres      []string `json:"genres"`
	}
	got := map[int]details{}
	err = repo.GetMoviesForParty(ctx, idParty, 0, func(_ store.WatchStatusEnum, movieJSON []byte) error {
		var movies []details
		err := json.Unmarshal(movieJSON, &movies)
		for _, m := range movies {
			got[m.ID] = m
		}
		return err
	})
	testhelpers.Ok(t, err, "failed to get movies")

	runtime, zero, rating, noRating, date, trailer, noTrailer := 170, 0, 7.853, 0.0, "1995-12-15", "https://www.youtube.com/watch?v=heat", ""
	testhelpers.Equals(t, map[int]details{
		complete: {ID: complete, Runtime: &runtime, Rating: &rating, ReleaseDate: &date, Tagline: "A Los Angeles crime saga", TrailerURL: &trailer, Genres: []string{"Crime", "Drama"}},
		nulls:    {ID: nulls},
		empty:    {ID: empty, Runtime: &zero, Rating: &noRating, TrailerURL: &noTrailer, Genres: []string{}},
	}, got)
}

func TestGetMoviesForParty_Order(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	schemaName := baseSchemaName + "_movies_for_party_order_schema"
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	repo := store.NewPartyRepository(connPool)

	const unwatched, selected, watched = store.WatchStatusUnwatched, store.WatchStatusSelected, store.WatchStatusWatched
	day := func(n int) *time.Time {
		d := time.Date(2026, time.March, n, 12, 0, 0, 0, time.UTC)
		return &d
	}
	type movie struct {
		status    store.WatchStatusEnum
		addedOn   *time.Time
		watchedOn *time.Time
	}
	// Movie 0 was added first but watched last. The others were watched in the order they were added.
	addedLongAgo := []movie{{watched, day(1), day(31)}}
	for n := 2; n <= 12; n++ {
		addedLongAgo = append(addedLongAgo, movie{watched, day(n), day(n)})
	}
	var manyUnwatched []movie
	for n := 1; n <= 12; n++ {
		manyUnwatched = append(manyUnwatched, movie{unwatched, day(n), nil})
	}

	tests := map[string]struct {
		movies []movie
		// want has the indexes of the movies in the expected order.
		want map[store.WatchStatusEnum][]int
	}{
		"the last watched movies, even if added long ago": {
			movies: addedLongAgo,
			want:   map[store.WatchStatusEnum][]int{watched: {0, 11, 10, 9, 8, 7, 6, 5, 4, 3}},
		},
		"all unwatched movies": {
			movies: manyUnwatched,
			want:   map[store.WatchStatusEnum][]int{unwatched: {11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 0}},
		},
		"equal and missing watch dates": {
			movies: []movie{
				{watched, day(9), nil}, {watched, day(8), day(2)}, {watched, day(7), day(2)},
				{watched, day(6), nil}, {watched, day(5), day(3)}, {watched, day(4), day(2)},
			},
			want: map[store.WatchStatusEnum][]int{watched: {4, 5, 2, 1, 3, 0}},
		},
		"other statuses by the time they were added": {
			// The watch dates must not matter.
			movies: []movie{
				{unwatched, day(3), day(1)}, {unwatched, day(5), nil}, {unwatched, day(3), nil}, {unwatched, day(4), day(9)},
				{selected, day(1), day(9)}, {selected, day(2), nil}, {selected, day(2), day(1)},
			},
			want: map[store.WatchStatusEnum][]int{unwatched: {1, 3, 2, 0}, selected: {6, 5, 4}},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName)
			idProfile := seedProfile(ctx, t, connPool)
			idParty := seedParty(ctx, t, connPool, "test-party")
			indexes := map[int]int{}
			for i, m := range tc.movies {
				idMovie := seedPartyMovie(ctx, t, connPool, idParty, idProfile, m.status)
				indexes[idMovie] = i
				_, err := connPool.Exec(ctx, "update party_movies set created_at = $1, watch_date = $2 where id_movie = $3", m.addedOn, m.watchedOn, idMovie)
				testhelpers.Ok(t, err, "failed to set dates")
			}

			got := map[store.WatchStatusEnum][]int{}
			err := repo.GetMoviesForParty(ctx, idParty, 0, func(status store.WatchStatusEnum, movieJSON []byte) error {
				var movies []struct {
					ID int `json:"id_movie"`
				}
				err := json.Unmarshal(movieJSON, &movies)
				for _, m := range movies {
					got[status] = append(got[status], indexes[m.ID])
				}
				return err
			})
			testhelpers.Ok(t, err, "failed to get movies")
			testhelpers.Equals(t, tc.want, got)
		})
	}
}

func TestAddMovieToParties(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	schemaName := baseSchemaName + "_add_movie_to_parties_schema"
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })
	repo := store.NewPartyRepository(connPool)
	idProfile, idOtherProfile := seedProfile(ctx, t, connPool), seedProfile(ctx, t, connPool)

	const missing = 999999
	isForeignKeyViolation := func(err error) bool {
		var pgErr *pgconn.PgError
		return errors.As(err, &pgErr) && pgErr.Code == "23503"
	}
	unwatched, watched := store.WatchStatusUnwatched, store.WatchStatusWatched

	tests := map[string]struct {
		// parties returns the parties to add the movie to. The movie is new to a and b, and already watched in c.
		parties    func(a, b, c int) []int
		movie      int
		addedBy    int
		wantErr    func(error) bool
		wantStatus [3]store.WatchStatusEnum
	}{
		"all parties": {
			parties:    func(a, b, _ int) []int { return []int{b, a} },
			wantStatus: [3]store.WatchStatusEnum{unwatched, unwatched, watched},
		},
		"already added to one": {
			parties:    func(a, b, c int) []int { return []int{c, a, b} },
			wantStatus: [3]store.WatchStatusEnum{unwatched, unwatched, watched},
		},
		"the same party twice": {
			parties:    func(a, _, _ int) []int { return []int{a, a} },
			wantStatus: [3]store.WatchStatusEnum{unwatched, "", watched},
		},
		"no parties": {
			parties:    func(_, _, _ int) []int { return nil },
			wantStatus: [3]store.WatchStatusEnum{"", "", watched},
		},
		"one missing party saves none": {
			parties:    func(a, b, _ int) []int { return []int{a, b, missing} },
			wantErr:    isForeignKeyViolation,
			wantStatus: [3]store.WatchStatusEnum{"", "", watched},
		},
		"missing member": {
			parties:    func(a, b, _ int) []int { return []int{a, b} },
			addedBy:    missing,
			wantErr:    isForeignKeyViolation,
			wantStatus: [3]store.WatchStatusEnum{"", "", watched},
		},
		"missing movie": {
			parties:    func(a, b, _ int) []int { return []int{a, b} },
			movie:      missing,
			wantErr:    func(err error) bool { return errors.Is(err, store.ErrNoRecord) },
			wantStatus: [3]store.WatchStatusEnum{"", "", watched},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var ids [3]int
			for i := range ids {
				ids[i] = seedParty(ctx, t, connPool, "test-party")
			}
			t.Cleanup(func() {
				_, err := connPool.Exec(ctx, "truncate parties cascade")
				testhelpers.Ok(t, err, "failed to remove parties")
			})
			idMovie := seedPartyMovie(ctx, t, connPool, ids[2], idOtherProfile, watched)

			toAdd, addedBy := idMovie, idProfile
			if tc.movie != 0 {
				toAdd = tc.movie
			}
			if tc.addedBy != 0 {
				addedBy = tc.addedBy
			}
			err := repo.AddMovieToParties(ctx, tc.parties(ids[0], ids[1], ids[2]), toAdd, addedBy)
			if tc.wantErr == nil {
				testhelpers.Ok(t, err, "failed to add movie")
			} else {
				testhelpers.Assert(t, tc.wantErr(err), "unexpected error %v", err)
			}

			var got [3]store.WatchStatusEnum
			for i, id := range ids {
				got[i] = getMovieStatuses(ctx, t, connPool, id)[idMovie]
			}
			testhelpers.Equals(t, tc.wantStatus, got)

			// The member who added the movie first is kept.
			var idAddedBy int
			err = connPool.QueryRow(ctx, "select id_added_by from party_movies where id_party = $1", ids[2]).Scan(&idAddedBy)
			testhelpers.Ok(t, err, "failed to get the member")
			testhelpers.Equals(t, idOtherProfile, idAddedBy)
		})
	}

	t.Run("does not wait for a pick", func(t *testing.T) {
		idParty := seedParty(ctx, t, connPool, "test-party")
		idMovie := seedPartyMovie(ctx, t, connPool, seedParty(ctx, t, connPool, "test-party"), idProfile, unwatched)

		// The lock that SelectMovieForParty holds.
		txn, err := connPool.Begin(ctx)
		testhelpers.Ok(t, err, "failed to begin transaction")
		defer txn.Rollback(ctx)
		_, err = txn.Exec(ctx, "select 1 from parties where id_party = $1 for no key update", idParty)
		testhelpers.Ok(t, err, "failed to lock party")

		addCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		testhelpers.Ok(t, repo.AddMovieToParties(addCtx, []int{idParty}, idMovie, idProfile), "expected the movie to be added during a pick")
	})
}
