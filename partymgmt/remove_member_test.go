package partymgmt_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

// removalDB sets up and reads the rows that matter when a member is removed.
type removalDB struct {
	pool *pgxpool.Pool
	repo store.PartyRepository
	svc  partymgmt.PartyService
}

// newRemovalDB returns a context that ends before the test run does, so that a test that hangs on a lock can still report it.
func newRemovalDB(t *testing.T, schemaName string) (context.Context, removalDB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	t.Cleanup(cancel)
	pool := testhelpers.SetupConnPool(ctx, t, schemaName)
	repo := store.NewPartyRepository(pool)
	return ctx, removalDB{pool: pool, repo: repo, svc: partymgmt.NewPartyService(repo)}
}

func (db removalDB) insertProfile(ctx context.Context, t *testing.T) int {
	t.Helper()
	var id int
	err := db.pool.QueryRow(ctx, "insert into profiles (first_name, last_name) values ('Sam', 'Test') returning id_profile").Scan(&id)
	testhelpers.Ok(t, err, "failed to insert profile")
	return id
}

var insertedMovies atomic.Int64

func (db removalDB) insertMovie(ctx context.Context, t *testing.T) int {
	t.Helper()
	var id int
	err := db.pool.QueryRow(ctx, "insert into movies (title, poster_url, tmdb_id, overview, tagline) values ('Heat', '', $1, '', '') returning id_movie", insertedMovies.Add(1)).Scan(&id)
	testhelpers.Ok(t, err, "failed to insert movie")
	return id
}

// createParty creates a party whose owner is nobody else in the test.
func (db removalDB) createParty(ctx context.Context, t *testing.T, idMembers ...int) int {
	t.Helper()
	idParty, err := db.svc.CreateParty(ctx, db.insertProfile(ctx, t), "Movie Club")
	testhelpers.Ok(t, err, "failed to create party")
	for _, id := range idMembers {
		testhelpers.Ok(t, db.repo.CreatePartyMember(ctx, id, idParty), "failed to add member")
	}
	return idParty
}

// partyMovie is a row of party_movies.
type partyMovie struct {
	idAddedBy int
	status    store.WatchStatusEnum
}

// getMovies returns the movies of the party by ID.
func (db removalDB) getMovies(ctx context.Context, t *testing.T, idParty int) map[int]partyMovie {
	t.Helper()
	rows, err := db.pool.Query(ctx, "select id_movie, id_added_by, watch_status from party_movies where id_party = $1", idParty)
	testhelpers.Ok(t, err, "failed to get movies")
	movies := map[int]partyMovie{}
	var (
		id    int
		movie partyMovie
	)
	_, err = pgx.ForEachRow(rows, []any{&id, &movie.idAddedBy, &movie.status}, func() error {
		movies[id] = movie
		return nil
	})
	testhelpers.Ok(t, err, "failed to read movies")
	return movies
}

func (db removalDB) isMember(ctx context.Context, t *testing.T, idWatcher, idParty int) bool {
	t.Helper()
	isMember, err := db.repo.IsPartyMember(ctx, idWatcher, idParty)
	testhelpers.Ok(t, err, "failed to check membership")
	return isMember
}

func TestPartyService_AddMovieToParties(t *testing.T) {
	t.Parallel()

	ctx, db := newRemovalDB(t, "partymgmt_add_movie_to_parties_schema")
	const missing = 999999

	tests := map[string]struct {
		// parties returns the parties to add the movie to. The watcher is a member of a and b, but not of foreign.
		parties   func(a, b, foreign int) []int
		noMovie   bool
		wantErr   error
		wantAdded [3]bool
	}{
		"member of all":        {parties: func(a, b, _ int) []int { return []int{b, a} }, wantAdded: [3]bool{true, true, false}},
		"repeated parties":     {parties: func(a, b, _ int) []int { return []int{b, a, b, a} }, wantAdded: [3]bool{true, true, false}},
		"no parties":           {parties: func(_, _, _ int) []int { return nil }},
		"not a member":         {parties: func(_, _, foreign int) []int { return []int{foreign} }, wantErr: partymgmt.ErrPartyNotFound},
		"not a member of one":  {parties: func(a, _, foreign int) []int { return []int{a, foreign} }, wantErr: partymgmt.ErrPartyNotFound},
		"repeated and foreign": {parties: func(a, _, foreign int) []int { return []int{a, a, foreign} }, wantErr: partymgmt.ErrPartyNotFound},
		"missing party":        {parties: func(a, _, _ int) []int { return []int{a, missing} }, wantErr: partymgmt.ErrPartyNotFound},
		"unknown movie":        {parties: func(a, b, _ int) []int { return []int{a, b} }, noMovie: true, wantErr: partymgmt.ErrMovieDoesNotExist},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			idWatcher, idMovie := db.insertProfile(ctx, t), missing
			if !tc.noMovie {
				idMovie = db.insertMovie(ctx, t)
			}
			ids := [3]int{db.createParty(ctx, t, idWatcher), db.createParty(ctx, t, idWatcher), db.createParty(ctx, t)}
			idParties := tc.parties(ids[0], ids[1], ids[2])
			passed := slices.Clone(idParties)

			err := db.svc.AddMovieToParties(ctx, idWatcher, idMovie, passed)

			if !errors.Is(err, tc.wantErr) {
				t.Errorf("adding movie %d of watcher %d to parties %v: expected error %v, got %v", idMovie, idWatcher, idParties, tc.wantErr, err)
			}
			testhelpers.Equals(t, idParties, passed)
			for i, idParty := range ids {
				want := map[int]partyMovie{}
				if tc.wantAdded[i] {
					want[idMovie] = partyMovie{idWatcher, store.WatchStatusUnwatched}
				}
				testhelpers.Equals(t, want, db.getMovies(ctx, t, idParty))
			}
		})
	}
}

// createLink returns the token of a new invite link. The messages of this and requireLink leave out the token, because anyone
// who has it can join.
func (db removalDB) createLink(ctx context.Context, t *testing.T, idParty int) string {
	t.Helper()
	token, err := db.svc.CreateInviteToken(ctx, idParty)
	testhelpers.Ok(t, err, "failed to create invite link of party %d", idParty)
	return token
}

func (db removalDB) requireLink(ctx context.Context, t *testing.T, idParty int, want string) {
	t.Helper()
	got, err := db.svc.GetInviteToken(ctx, idParty)
	testhelpers.Ok(t, err, "failed to get invite link of party %d", idParty)
	testhelpers.Assert(t, got == want, "party %d: expected a link: %t, got a link: %t, and they differ", idParty, want != "", got != "")
}

func TestPartyService_RemoveMember(t *testing.T) {
	t.Parallel()

	ctx, db := newRemovalDB(t, "partymgmt_service_remove_member_schema")
	const missing = 999999

	requireError := func(t *testing.T, idParty, idMember int, want error) {
		t.Helper()
		removed, err := db.svc.RemoveMember(ctx, idParty, idMember)
		testhelpers.Assert(t, errors.Is(err, want), "removing member %d from party %d: expected %v, got %v", idMember, idParty, want, err)
		testhelpers.Equals(t, store.RemovedMember{}, removed)
	}

	tests := map[string]func(t *testing.T){
		"party with a link": func(t *testing.T) {
			idMember := db.insertProfile(ctx, t)
			idParty := db.createParty(ctx, t, idMember)
			token := db.createLink(ctx, t, idParty)

			removed, err := db.svc.RemoveMember(ctx, idParty, idMember)

			testhelpers.Ok(t, err, "failed to remove member %d from party %d", idMember, idParty)
			testhelpers.Equals(t, store.RemovedMember{FirstName: "Sam", LastName: "Test", PartyName: "Movie Club", InviteLinkDisabled: true}, removed)
			testhelpers.Assert(t, !db.isMember(ctx, t, idMember, idParty), "expected member %d to be removed from party %d", idMember, idParty)
			db.requireLink(ctx, t, idParty, "")
			_, err = db.svc.GetPartyByInviteToken(ctx, token)
			testhelpers.Assert(t, errors.Is(err, partymgmt.ErrInviteLinkNotFound), "party %d: expected ErrInviteLinkNotFound, got %v", idParty, err)
		},
		"party without a link": func(t *testing.T) {
			idMember := db.insertProfile(ctx, t)
			idParty := db.createParty(ctx, t, idMember)

			removed, err := db.svc.RemoveMember(ctx, idParty, idMember)

			testhelpers.Ok(t, err, "failed to remove member %d from party %d", idMember, idParty)
			testhelpers.Equals(t, store.RemovedMember{FirstName: "Sam", LastName: "Test", PartyName: "Movie Club"}, removed)
		},
		"already removed": func(t *testing.T) {
			idMember := db.insertProfile(ctx, t)
			idParty := db.createParty(ctx, t, idMember)
			db.createLink(ctx, t, idParty)
			_, err := db.svc.RemoveMember(ctx, idParty, idMember)
			testhelpers.Ok(t, err, "failed to remove member %d from party %d", idMember, idParty)

			requireError(t, idParty, idMember, partymgmt.ErrNotAMember)
			db.requireLink(ctx, t, idParty, "")

			newToken := db.createLink(ctx, t, idParty)
			requireError(t, idParty, idMember, partymgmt.ErrNotAMember)
			db.requireLink(ctx, t, idParty, newToken)
		},
		"never a member": func(t *testing.T) {
			idParty := db.createParty(ctx, t)
			token := db.createLink(ctx, t, idParty)

			requireError(t, idParty, db.insertProfile(ctx, t), partymgmt.ErrNotAMember)
			db.requireLink(ctx, t, idParty, token)
		},
		"missing party": func(t *testing.T) {
			requireError(t, missing, db.insertProfile(ctx, t), partymgmt.ErrNotAMember)
		},
		"owner": func(t *testing.T) {
			idParty, idMovie := db.createParty(ctx, t), db.insertMovie(ctx, t)
			idOwner, _, err := db.repo.GetPartyOwnerAndName(ctx, idParty)
			testhelpers.Ok(t, err, "failed to get owner of party %d", idParty)
			testhelpers.Ok(t, db.svc.AddMovieToParties(ctx, idOwner, idMovie, []int{idParty}), "failed to add movie")
			token := db.createLink(ctx, t, idParty)

			requireError(t, idParty, idOwner, partymgmt.ErrOwnerCannotLeave)

			testhelpers.Assert(t, db.isMember(ctx, t, idOwner, idParty), "expected owner %d to stay in party %d", idOwner, idParty)
			testhelpers.Equals(t, map[int]partyMovie{idMovie: {idOwner, store.WatchStatusUnwatched}}, db.getMovies(ctx, t, idParty))
			db.requireLink(ctx, t, idParty, token)
		},
		"canceled context": func(t *testing.T) {
			idMember := db.insertProfile(ctx, t)
			idParty := db.createParty(ctx, t, idMember)
			canceled, cancel := context.WithCancel(ctx)
			cancel()

			_, err := db.svc.RemoveMember(canceled, idParty, idMember)

			testhelpers.Assert(t, errors.Is(err, context.Canceled), "expected context.Canceled, got %v", err)
			testhelpers.Assert(t, !errors.Is(err, partymgmt.ErrNotAMember) && !errors.Is(err, partymgmt.ErrOwnerCannotLeave), "expected neither domain error, got %v", err)
			want := fmt.Sprintf("failed to remove member %d from party %d: ", idMember, idParty)
			testhelpers.Assert(t, strings.HasPrefix(err.Error(), want), "expected an error that starts with %q, got %q", want, err)
			for _, name := range []string{"Sam", "Test", "Movie Club"} {
				testhelpers.Assert(t, !strings.Contains(err.Error(), name), "expected an error without %q, got %q", name, err)
			}
			testhelpers.Assert(t, db.isMember(ctx, t, idMember, idParty), "expected member %d to stay in party %d", idMember, idParty)
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t)
		})
	}
}

func TestPartyService_LeaveParty(t *testing.T) {
	t.Parallel()

	ctx, db := newRemovalDB(t, "partymgmt_service_leave_party_schema")
	requireError := func(t *testing.T, idWatcher, idParty int, want error) {
		t.Helper()
		left, err := db.svc.LeaveParty(ctx, idWatcher, idParty)
		testhelpers.Assert(t, errors.Is(err, want), "watcher %d leaving party %d: expected %v, got %v", idWatcher, idParty, want, err)
		testhelpers.Equals(t, store.RemovedMember{}, left)
	}

	tests := map[string]func(t *testing.T){
		"member": func(t *testing.T) {
			idOther := db.insertProfile(ctx, t)
			idParty := db.createParty(ctx, t, idOther)
			// Every party has an owner of its own, so a profile that is inserted after the party has a higher ID.
			idMember := db.insertProfile(ctx, t)
			testhelpers.Ok(t, db.repo.CreatePartyMember(ctx, idMember, idParty), "failed to add member")
			idSecondParty := db.createParty(ctx, t, idMember)
			testhelpers.Assert(t, idMember != idParty, "expected different IDs, so that mixing them up fails, got %d twice", idParty)
			token := db.createLink(ctx, t, idParty)

			left, err := db.svc.LeaveParty(ctx, idMember, idParty)

			testhelpers.Ok(t, err, "watcher %d failed to leave party %d", idMember, idParty)
			testhelpers.Equals(t, store.RemovedMember{FirstName: "Sam", LastName: "Test", PartyName: "Movie Club"}, left)
			testhelpers.Assert(t, !db.isMember(ctx, t, idMember, idParty), "expected member %d to have left party %d", idMember, idParty)
			testhelpers.Assert(t, db.isMember(ctx, t, idOther, idParty), "expected member %d to stay in party %d", idOther, idParty)
			testhelpers.Assert(t, db.isMember(ctx, t, idMember, idSecondParty), "expected member %d to stay in party %d", idMember, idSecondParty)
			db.requireLink(ctx, t, idParty, token)

			requireError(t, idMember, idParty, partymgmt.ErrNotAMember)
			db.requireLink(ctx, t, idParty, token)
		},
		"never a member": func(t *testing.T) {
			requireError(t, db.insertProfile(ctx, t), db.createParty(ctx, t), partymgmt.ErrNotAMember)
		},
		"owner": func(t *testing.T) {
			idParty, idMovie := db.createParty(ctx, t), db.insertMovie(ctx, t)
			idOwner, _, err := db.repo.GetPartyOwnerAndName(ctx, idParty)
			testhelpers.Ok(t, err, "failed to get owner of party %d", idParty)
			testhelpers.Ok(t, db.svc.AddMovieToParties(ctx, idOwner, idMovie, []int{idParty}), "failed to add movie")
			token := db.createLink(ctx, t, idParty)

			requireError(t, idOwner, idParty, partymgmt.ErrOwnerCannotLeave)

			testhelpers.Assert(t, db.isMember(ctx, t, idOwner, idParty), "expected owner %d to stay in party %d", idOwner, idParty)
			testhelpers.Equals(t, map[int]partyMovie{idMovie: {idOwner, store.WatchStatusUnwatched}}, db.getMovies(ctx, t, idParty))
			db.requireLink(ctx, t, idParty, token)
		},
		"canceled context": func(t *testing.T) {
			idMember := db.insertProfile(ctx, t)
			idParty := db.createParty(ctx, t, idMember)
			canceled, cancel := context.WithCancel(ctx)
			cancel()

			_, err := db.svc.LeaveParty(canceled, idMember, idParty)

			testhelpers.Assert(t, errors.Is(err, context.Canceled), "expected context.Canceled, got %v", err)
			want := fmt.Sprintf("failed to remove member %d from party %d: ", idMember, idParty)
			testhelpers.Assert(t, strings.HasPrefix(err.Error(), want), "expected an error that starts with %q, got %q", want, err)
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t)
		})
	}
}

// Both requests wait for the party, so they overlap, and the one that came first wins.
func TestPartyService_LeavePartyWhileBeingRemoved(t *testing.T) {
	t.Parallel()

	ctx, db := newRemovalDB(t, "partymgmt_leave_while_removed_schema")

	for name, leaveFirst := range map[string]bool{"leaving wins": true, "the removal wins": false} {
		t.Run(name, func(t *testing.T) {
			idMember := db.insertProfile(ctx, t)
			idParty := db.createParty(ctx, t, idMember)
			token := db.createLink(ctx, t, idParty)
			leave := func() error {
				_, err := db.svc.LeaveParty(ctx, idMember, idParty)
				return err
			}
			remove := func() error {
				_, err := db.svc.RemoveMember(ctx, idParty, idMember)
				return err
			}
			first, second, wantToken := remove, leave, ""
			if leaveFirst {
				first, second, wantToken = leave, remove, token
			}

			tx, err := db.pool.Begin(ctx)
			testhelpers.Ok(t, err, "failed to begin transaction")
			t.Cleanup(func() { tx.Rollback(context.WithoutCancel(ctx)) })
			_, err = tx.Exec(ctx, "select 1 from parties where id_party = $1 for no key update", idParty)
			testhelpers.Ok(t, err, "failed to lock party %d", idParty)
			firstErr, secondErr := make(chan error, 1), make(chan error, 1)
			go func() { firstErr <- first() }()
			idFirst := testhelpers.WaitForBlockedBy(ctx, t, db.pool, tx.Conn().PgConn().PID())
			go func() { secondErr <- second() }()
			testhelpers.WaitForBlockedBy(ctx, t, db.pool, idFirst)
			testhelpers.Ok(t, tx.Commit(ctx), "failed to commit")

			testhelpers.Ok(t, <-firstErr, "the first request for member %d of party %d failed", idMember, idParty)
			err = <-secondErr
			testhelpers.Assert(t, errors.Is(err, partymgmt.ErrNotAMember), "second request for member %d of party %d: expected ErrNotAMember, got %v", idMember, idParty, err)
			testhelpers.Assert(t, !db.isMember(ctx, t, idMember, idParty), "expected member %d to be gone from party %d", idMember, idParty)
			db.requireLink(ctx, t, idParty, wantToken)
		})
	}
}

// Each test stops another transaction halfway, so that a wrong order of the locks fails every time.
func TestRemoveMember_LockOrder(t *testing.T) {
	t.Parallel()

	ctx, db := newRemovalDB(t, "partymgmt_remove_member_lock_order_schema")

	// begin starts the transaction that is under way. It returns functions to run a statement in it, to wait until another
	// connection is blocked by it, and to commit it.
	begin := func(t *testing.T) (exec func(sql string, args ...any), waitForBlocked, commit func()) {
		t.Helper()
		tx, err := db.pool.Begin(ctx)
		testhelpers.Ok(t, err, "failed to begin transaction")
		t.Cleanup(func() { tx.Rollback(context.WithoutCancel(ctx)) })
		exec = func(sql string, args ...any) {
			t.Helper()
			_, err := tx.Exec(ctx, sql, args...)
			testhelpers.Ok(t, err, "failed to run %q with %v", sql, args)
		}
		waitForBlocked = func() {
			t.Helper()
			testhelpers.WaitForBlockedBy(ctx, t, db.pool, tx.Conn().PgConn().PID())
		}
		commit = func() {
			t.Helper()
			testhelpers.Ok(t, tx.Commit(ctx), "failed to commit")
		}
		return exec, waitForBlocked, commit
	}
	start := func(action func() error) <-chan error {
		result := make(chan error, 1)
		go func() { result <- action() }()
		return result
	}
	const insertMovie = "insert into party_movies (id_party, id_movie, id_added_by) values ($1, $2, $3)"
	const deleteMember = "delete from party_members where id_party = $1 and id_member = $2"

	tests := map[string]func(t *testing.T){
		"an add under way": func(t *testing.T) {
			idMember, idMovie := db.insertProfile(ctx, t), db.insertMovie(ctx, t)
			idParty := db.createParty(ctx, t, idMember)
			_, err := db.svc.CreateInviteToken(ctx, idParty)
			testhelpers.Ok(t, err, "failed to create invite link")

			exec, waitForBlocked, commit := begin(t)
			exec("select 1 from party_members where id_party = $1 and id_member = $2 for key share", idParty, idMember)
			removal := start(func() error {
				_, err := db.repo.RemoveMember(ctx, idParty, idMember, true)
				return err
			})
			waitForBlocked()
			exec(insertMovie, idParty, idMovie, idMember)
			commit()

			testhelpers.Ok(t, <-removal, "failed to remove member %d from party %d", idMember, idParty)
			testhelpers.Equals(t, map[int]partyMovie{}, db.getMovies(ctx, t, idParty))
			testhelpers.Assert(t, !db.isMember(ctx, t, idMember, idParty), "expected member %d to be removed from party %d", idMember, idParty)
		},
		"a removal under way": func(t *testing.T) {
			idMember, idMovie := db.insertProfile(ctx, t), db.insertMovie(ctx, t)
			idParty, idSecondParty := db.createParty(ctx, t, idMember), db.createParty(ctx, t, idMember)

			exec, waitForBlocked, commit := begin(t)
			exec(deleteMember, idParty, idMember)
			add := start(func() error { return db.svc.AddMovieToParties(ctx, idMember, idMovie, []int{idParty, idSecondParty}) })
			waitForBlocked()
			commit()

			err := <-add
			testhelpers.Assert(t, errors.Is(err, partymgmt.ErrPartyNotFound), "expected ErrPartyNotFound, got %v", err)
			for _, id := range []int{idParty, idSecondParty} {
				testhelpers.Equals(t, map[int]partyMovie{}, db.getMovies(ctx, t, id))
			}
		},
		"an accept under way": func(t *testing.T) {
			idMember := db.insertProfile(ctx, t)
			idParty := db.createParty(ctx, t, idMember)
			testhelpers.InsertInvitation(ctx, t, db.pool, idParty, &idMember, "sam@example.com")

			exec, waitForBlocked, commit := begin(t)
			exec("delete from invitations where id_party = $1 and id_profile = $2", idParty, idMember)
			removal := start(func() error {
				_, err := db.repo.RemoveMember(ctx, idParty, idMember, true)
				return err
			})
			waitForBlocked()
			exec("insert into party_members (id_party, id_member) values ($1, $2) on conflict do nothing", idParty, idMember)
			commit()

			testhelpers.Ok(t, <-removal, "failed to remove member %d from party %d", idMember, idParty)
			testhelpers.Assert(t, !db.isMember(ctx, t, idMember, idParty), "expected member %d to be removed from party %d", idMember, idParty)
			var invitations int
			err := db.pool.QueryRow(ctx, "select count(*) from invitations where id_party = $1", idParty).Scan(&invitations)
			testhelpers.Ok(t, err, "failed to count invitations")
			testhelpers.Equals(t, 0, invitations)
		},
		"another member adds the movie that a removal has deleted": func(t *testing.T) {
			idMember, idOther, idMovie := db.insertProfile(ctx, t), db.insertProfile(ctx, t), db.insertMovie(ctx, t)
			idParty := db.createParty(ctx, t, idMember, idOther)
			testhelpers.Ok(t, db.svc.AddMovieToParties(ctx, idMember, idMovie, []int{idParty}), "failed to add movie")

			exec, waitForBlocked, commit := begin(t)
			exec(deleteMember, idParty, idMember)
			exec("delete from party_movies where id_party = $1 and id_added_by = $2", idParty, idMember)
			add := start(func() error { return db.svc.AddMovieToParties(ctx, idOther, idMovie, []int{idParty}) })
			waitForBlocked()
			commit()

			testhelpers.Ok(t, <-add, "failed to add movie %d of member %d to party %d", idMovie, idOther, idParty)
			testhelpers.Equals(t, map[int]partyMovie{idMovie: {idOther, store.WatchStatusUnwatched}}, db.getMovies(ctx, t, idParty))
		},
	}
	for name, test := range tests {
		t.Run(name, test)
	}
}

func TestRemoveMember_Concurrent(t *testing.T) {
	t.Parallel()

	ctx, db := newRemovalDB(t, "partymgmt_remove_member_concurrently_schema")
	logger := slog.New(slog.DiscardHandler)
	idMember, idOther := db.insertProfile(ctx, t), db.insertProfile(ctx, t)
	const unwatched, watched = store.WatchStatusUnwatched, store.WatchStatusWatched

	for round := range 30 {
		idParty, idSecondParty := db.createParty(ctx, t, idMember, idOther), db.createParty(ctx, t, idMember)
		token, err := db.svc.CreateInviteToken(ctx, idParty)
		testhelpers.Ok(t, err, "failed to create invite link")
		testhelpers.InsertInvitation(ctx, t, db.pool, idParty, &idMember, "sam@example.com")

		// Both add idShared during the round. The others are in the party from the start.
		idShared := db.insertMovie(ctx, t)
		idMembers, idMembersToWatch := db.insertMovie(ctx, t), db.insertMovie(ctx, t)
		idOthers, idOthersToWatch := db.insertMovie(ctx, t), db.insertMovie(ctx, t)
		for idMovie, idAddedBy := range map[int]int{idMembers: idMember, idMembersToWatch: idMember, idOthers: idOther, idOthersToWatch: idOther} {
			testhelpers.Ok(t, db.svc.AddMovieToParties(ctx, idAddedBy, idMovie, []int{idParty}), "failed to add movie")
		}
		ids := fmt.Sprintf("party %d, second party %d, member %d, other member %d, shared movie %d, movies of the member %d and %d, movies of the other member %d and %d",
			idParty, idSecondParty, idMember, idOther, idShared, idMembers, idMembersToWatch, idOthers, idOthersToWatch)

		actions := []struct {
			name string
			run  func() error
			// allowed is the error that is expected when the removal comes first.
			allowed error
		}{
			{"remove", func() error {
				_, err := db.repo.RemoveMember(ctx, idParty, idMember, true)
				return err
			}, nil},
			{"member adds to two parties", func() error {
				return db.svc.AddMovieToParties(ctx, idMember, idShared, []int{idSecondParty, idParty})
			}, partymgmt.ErrPartyNotFound},
			{"member joins by link", func() error {
				_, _, err := db.svc.JoinByInviteToken(ctx, idMember, token)
				return err
			}, partymgmt.ErrInviteLinkNotFound},
			{"member accepts the invitation", func() error {
				_, err := db.svc.NewParty(ctx, idParty, "Movie Club", 0, 0, 0).AcceptInvite(ctx, logger, idMember)
				return err
			}, partymgmt.ErrInvitationNotFound},
			{"other member picks", func() error { return db.repo.SelectMovieForParty(ctx, idParty) }, store.ErrNoMovieToPick},
			{"other member watches a movie of the member", func() error {
				return db.repo.MarkPartyMovieAsWatched(ctx, idParty, idMembersToWatch)
			}, store.ErrNoRecord},
			{"other member watches their own movie", func() error {
				return db.repo.MarkPartyMovieAsWatched(ctx, idParty, idOthersToWatch)
			}, nil},
			{"other member adds the same movie", func() error {
				return db.svc.AddMovieToParties(ctx, idOther, idShared, []int{idParty})
			}, nil},
		}
		errs := make([]error, len(actions))
		ready := make(chan struct{})
		var wg sync.WaitGroup
		for i, action := range actions {
			wg.Go(func() {
				<-ready
				errs[i] = action.run()
			})
		}
		close(ready)
		wg.Wait()

		for i, action := range actions {
			err := errs[i]
			if err == nil || action.allowed != nil && errors.Is(err, action.allowed) {
				continue
			}
			code := "none"
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) {
				code = pgErr.Code
			}
			t.Errorf("round %d, %s: unexpected error with Postgres code %s: %s (%s)", round, action.name, code, strings.ReplaceAll(err.Error(), token, "<token>"), ids)
		}
		if t.Failed() {
			// The state below follows from the errors, and after a timeout it cannot be read.
			return
		}

		if db.isMember(ctx, t, idMember, idParty) {
			t.Errorf("round %d: the member is still in the party (%s)", round, ids)
		}
		got := db.getMovies(ctx, t, idParty)
		for idMovie, movie := range got {
			if movie.idAddedBy == idMember && movie.status != watched {
				t.Errorf("round %d: movie %d of the removed member is still %s (%s)", round, idMovie, movie.status, ids)
			}
		}
		// The other member's add does nothing while the movie is the removed member's, and then it goes with them.
		if movie := got[idShared]; movie.idAddedBy != idOther && errs[1] != nil {
			t.Errorf("round %d: expected movie %d to be by the other member, because the member did not add it, got %+v (%s)", round, idShared, movie, ids)
		}
		// The pick decides whether an open movie is selected.
		if movie := got[idOthers]; movie.idAddedBy != idOther || movie.status == watched {
			t.Errorf("round %d: expected movie %d to be open and by the other member, got %+v (%s)", round, idOthers, movie, ids)
		}
		if movie := got[idOthersToWatch]; movie != (partyMovie{idOther, watched}) {
			t.Errorf("round %d: expected movie %d to be watched and by the other member, got %+v (%s)", round, idOthersToWatch, movie, ids)
		}

		// The member's add reaches both parties or none.
		wantSecond := map[int]partyMovie{}
		if errs[1] == nil {
			wantSecond[idShared] = partyMovie{idMember, unwatched}
		}
		if second := db.getMovies(ctx, t, idSecondParty); fmt.Sprint(second) != fmt.Sprint(wantSecond) {
			t.Errorf("round %d: expected the movies %v in the second party, got %v (%s)", round, wantSecond, second, ids)
		}
		if !db.isMember(ctx, t, idMember, idSecondParty) {
			t.Errorf("round %d: the member is no longer in the second party (%s)", round, ids)
		}
		if t.Failed() {
			return
		}
	}
}
