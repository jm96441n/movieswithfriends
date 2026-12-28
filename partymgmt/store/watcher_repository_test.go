package store_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestGetWatchedMoviesForWatcher_Runtime(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	schemaName := baseSchemaName + "_watched_movies_runtime_schema"
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })

	idMember := seedProfile(ctx, t, connPool)
	idParty, err := store.NewPartyRepository(connPool).CreateParty(ctx, idMember, "test-party", "abcdef")
	testhelpers.Ok(t, err, "failed to create party")

	want := map[int]int{}
	for _, tc := range []struct {
		stored *int
		want   int
	}{
		{stored: new(170), want: 170},
		{stored: new(45), want: 45},
		{stored: new(0), want: 0},
		{stored: nil, want: 0},
	} {
		idMovie := seedPartyMovie(ctx, t, connPool, idParty, idMember, store.WatchStatusWatched)
		_, err := connPool.Exec(ctx, "update movies set runtime = $1 where id_movie = $2", tc.stored, idMovie)
		testhelpers.Ok(t, err, "failed to set runtime")
		_, err = connPool.Exec(ctx, "update party_movies set watch_date = now() where id_movie = $1", idMovie)
		testhelpers.Ok(t, err, "failed to set watch date")
		want[idMovie] = tc.want
	}

	movies, err := store.NewWatcherRepository(connPool).GetWatchedMoviesForWatcher(ctx, idMember, 0)
	testhelpers.Ok(t, err, "failed to get watched movies")

	got := map[int]int{}
	for _, movie := range movies {
		got[movie.IDMovie] = movie.Runtime
	}
	testhelpers.Equals(t, want, got)
}

func TestGetWatchedMoviesForWatcher_Pages(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, baseSchemaName+"_watched_movies_pages_schema")
	repo := store.NewWatcherRepository(connPool)

	idMember := seedProfile(ctx, t, connPool)
	idParty, err := store.NewPartyRepository(connPool).CreateParty(ctx, idMember, "test-party", "abcdef")
	testhelpers.Ok(t, err, "failed to create party")

	type watched struct {
		idMovie int
		date    time.Time
	}
	older, newer := time.Date(2024, 3, 15, 12, 0, 0, 0, time.UTC), time.Date(2024, 4, 15, 12, 0, 0, 0, time.UTC)
	add := func(date *time.Time) watched {
		t.Helper()
		idMovie := seedPartyMovie(ctx, t, connPool, idParty, idMember, store.WatchStatusWatched)
		_, err := connPool.Exec(ctx, "update party_movies set watch_date = $1 where id_movie = $2", date, idMovie)
		testhelpers.Ok(t, err, "failed to set watch date")
		if date == nil {
			return watched{idMovie: idMovie}
		}
		return watched{idMovie, *date}
	}

	// More movies than fit on a page share a date, and as many have none.
	var sameDate, undated []watched
	for range 6 {
		undated = append(undated, add(nil))
		sameDate = append(sameDate, add(&older))
	}
	want := []watched{add(&newer)}
	slices.Reverse(sameDate)
	slices.Reverse(undated)
	want = append(append(want, sameDate...), undated...)

	var got []watched
	for offset := 0; offset < 20; offset += 5 {
		movies, err := repo.GetWatchedMoviesForWatcher(ctx, idMember, offset)
		testhelpers.Ok(t, err, "failed to get watched movies")
		for _, movie := range movies {
			got = append(got, watched{movie.IDMovie, movie.WatchDate.UTC()})
		}
	}
	testhelpers.Equals(t, want, got)

	count, err := repo.GetWatchedMoviesCountForMember(ctx, slog.Default(), idMember)
	testhelpers.Ok(t, err, "failed to count watched movies")
	testhelpers.Equals(t, len(got), count)
}

func TestGetWatcherPartiesWithoutMovie(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, baseSchemaName+"_parties_without_movie_schema")
	partyRepo := store.NewPartyRepository(connPool)
	watcherRepo := store.NewWatcherRepository(connPool)

	const (
		savedTMDBID   = 100
		unsavedTMDBID = 999
	)
	idMovie, err := store.NewMoviesRepository(connPool).CreateMovie(ctx, store.CreateMovieParams{Title: "Ronin", TMDBID: savedTMDBID})
	testhelpers.Ok(t, err, "failed to create movie")

	idWatcher := seedProfile(ctx, t, connPool)
	idOther := seedProfile(ctx, t, connPool)
	idThird := seedProfile(ctx, t, connPool)
	createParty := func(idOwner int, name, shortID string, others ...store.WatchStatusEnum) int {
		idParty, err := partyRepo.CreateParty(ctx, idOwner, name, shortID)
		testhelpers.Ok(t, err, "failed to create party")
		for _, status := range others {
			seedPartyMovie(ctx, t, connPool, idParty, idOwner, status)
		}
		return idParty
	}

	withOnly := createParty(idWatcher, "only the movie", "aaaaaa")
	withOthers := createParty(idWatcher, "the movie and others", "bbbbbb", store.WatchStatusUnwatched, store.WatchStatusWatched)
	createParty(idWatcher, "two others", "cccccc", store.WatchStatusUnwatched, store.WatchStatusWatched)
	createParty(idWatcher, "no movies", "dddddd")
	shared := createParty(idOther, "several members", "eeeeee", store.WatchStatusWatched, store.WatchStatusSelected, store.WatchStatusUnwatched)
	for _, idMember := range []int{idWatcher, idThird} {
		testhelpers.Ok(t, partyRepo.CreatePartyMember(ctx, idMember, shared), "failed to add member")
	}
	invited := createParty(idOther, "only invited", "ffffff", store.WatchStatusUnwatched)
	testhelpers.InsertInvitation(ctx, t, connPool, invited, &idWatcher, "invited@example.com")
	createParty(idOther, "not a member", "gggggg", store.WatchStatusUnwatched)
	testhelpers.Ok(t, partyRepo.AddMovieToParties(ctx, []int{withOnly, withOthers}, idMovie, idWatcher), "failed to add movie")

	byTMDBID := func(t *testing.T, tmdbID int) map[string]int {
		t.Helper()
		got := map[string]int{}
		err := watcherRepo.GetWatcherPartiesWithoutMovieByTMDBID(ctx, slog.Default(), idWatcher, tmdbID, func(_ int, name string, movieCount int) {
			got[name] = movieCount
		})
		testhelpers.Ok(t, err, "failed to get parties by TMDB ID")
		return got
	}
	wantWithout := map[string]int{"two others": 2, "no movies": 0, "several members": 3}

	t.Run("by TMDB ID", func(t *testing.T) {
		testhelpers.Equals(t, wantWithout, byTMDBID(t, savedTMDBID))
	})

	t.Run("by movie ID", func(t *testing.T) {
		got := map[string]int{}
		err := watcherRepo.GetWatcherPartiesWithoutMovie(ctx, slog.Default(), idWatcher, idMovie, func(_ int, name string, movieCount int) {
			got[name] = movieCount
		})
		testhelpers.Ok(t, err, "failed to get parties by movie ID")
		testhelpers.Equals(t, wantWithout, got)
	})

	t.Run("by the TMDB ID of a movie that is not saved", func(t *testing.T) {
		want := map[string]int{"only the movie": 1, "the movie and others": 3, "two others": 2, "no movies": 0, "several members": 3}
		testhelpers.Equals(t, want, byTMDBID(t, unsavedTMDBID))
	})
}

// TestPartiesToAddMovieAreOrderedByName checks that the order is the same for a movie ID as for a TMDB ID.
func TestPartiesToAddMovieAreOrderedByName(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, baseSchemaName+"_parties_order_schema")
	partyRepo := store.NewPartyRepository(connPool)
	watcherRepo := store.NewWatcherRepository(connPool)

	const tmdbID = 100
	idMovie, err := store.NewMoviesRepository(connPool).CreateMovie(ctx, store.CreateMovieParams{Title: "Ronin", TMDBID: tmdbID})
	testhelpers.Ok(t, err, "failed to create movie")
	idWatcher := seedProfile(ctx, t, connPool)

	type party struct {
		id   int
		name string
	}
	// createParties returns the parties in the order in which the queries should list them.
	createParties := func(shortIDPrefix string) []party {
		var created []party
		for i, name := range []string{"delta", "Bravo", "Charlie", "bravo", "alpha", "Bravo"} {
			id, err := partyRepo.CreateParty(ctx, idWatcher, name, fmt.Sprintf("%s%d", shortIDPrefix, i))
			testhelpers.Ok(t, err, "failed to create party")
			created = append(created, party{id, name})
		}
		return []party{created[4], created[1], created[3], created[5], created[2], created[0]}
	}
	with, without := createParties("with"), createParties("none")
	// Not in the wanted order, so that the rows of party_movies are not in it either.
	for _, p := range slices.Backward(with) {
		testhelpers.Ok(t, partyRepo.AddMovieToParties(ctx, []int{p.id}, idMovie, idWatcher), "failed to add movie")
	}

	var got []party
	add := func(id int, name string) { got = append(got, party{id, name}) }
	addWithCount := func(id int, name string, _ int) { add(id, name) }
	tests := map[string]struct {
		query func() error
		want  []party
	}{
		"with the movie, by movie ID": {func() error {
			return watcherRepo.GetWatcherPartiesWithMovie(ctx, slog.Default(), idWatcher, idMovie, add)
		}, with},
		"with the movie, by TMDB ID": {func() error {
			return watcherRepo.GetWatcherPartiesWithMovieByTMDBID(ctx, slog.Default(), idWatcher, tmdbID, add)
		}, with},
		"without the movie, by movie ID": {func() error {
			return watcherRepo.GetWatcherPartiesWithoutMovie(ctx, slog.Default(), idWatcher, idMovie, addWithCount)
		}, without},
		"without the movie, by TMDB ID": {func() error {
			return watcherRepo.GetWatcherPartiesWithoutMovieByTMDBID(ctx, slog.Default(), idWatcher, tmdbID, addWithCount)
		}, without},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got = nil
			testhelpers.Ok(t, tc.query(), "failed to get parties")
			testhelpers.Equals(t, tc.want, got)
		})
	}
}

// Postgres reports an error that occurs while a query runs only after pgx has returned the rows.
func TestQueriesReturnErrorsFromReadingRows(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, baseSchemaName+"_reading_rows_schema")
	partyRepo := store.NewPartyRepository(connPool)
	watcherRepo := store.NewWatcherRepository(connPool)

	const tmdbID = 100
	idMovie, err := store.NewMoviesRepository(connPool).CreateMovie(ctx, store.CreateMovieParams{Title: "Ronin", TMDBID: tmdbID})
	testhelpers.Ok(t, err, "failed to create movie")
	idWatcher := seedProfile(ctx, t, connPool)
	withMovie, err := partyRepo.CreateParty(ctx, idWatcher, "with the movie", "aaaaaa")
	testhelpers.Ok(t, err, "failed to create party")
	testhelpers.Ok(t, partyRepo.AddMovieToParties(ctx, []int{withMovie}, idMovie, idWatcher), "failed to add movie")
	_, err = partyRepo.CreateParty(ctx, idWatcher, "without the movie", "bbbbbb")
	testhelpers.Ok(t, err, "failed to create party")

	// The queries stay valid, but divide by zero as soon as they read a member.
	_, err = connPool.Exec(ctx, `
		alter table party_members rename to real_party_members;
		create view party_members as select * from real_party_members where 1 / (id_party - id_party) = 0;`)
	testhelpers.Ok(t, err, "failed to replace party_members")

	tests := map[string]func() error{
		"GetPartyMembers": func() error {
			return partyRepo.GetPartyMembers(ctx, withMovie, func(string, string, int, time.Time, int) {})
		},
		"GetWatcherPartiesWithMovie": func() error {
			return watcherRepo.GetWatcherPartiesWithMovie(ctx, slog.Default(), idWatcher, idMovie, func(int, string) {})
		},
		"GetWatcherPartiesWithoutMovie": func() error {
			return watcherRepo.GetWatcherPartiesWithoutMovie(ctx, slog.Default(), idWatcher, idMovie, func(int, string, int) {})
		},
		"GetWatcherPartiesWithoutMovieByTMDBID": func() error {
			return watcherRepo.GetWatcherPartiesWithoutMovieByTMDBID(ctx, slog.Default(), idWatcher, tmdbID, func(int, string, int) {})
		},
	}
	for name, query := range tests {
		t.Run(name, func(t *testing.T) {
			err := query()
			var pgErr *pgconn.PgError
			testhelpers.Assert(t, errors.As(err, &pgErr) && pgErr.Code == "22012", "expected a division by zero, got %v", err)
		})
	}
}
