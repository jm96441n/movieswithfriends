package store_test

import (
	"context"
	"log/slog"
	"testing"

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
	createMovie := func() int {
		idMovie, err := store.NewMoviesRepository(connPool).CreateMovie(ctx, store.CreateMovieParams{Title: "Ronin", TMDBID: savedTMDBID})
		testhelpers.Ok(t, err, "failed to create movie")
		return idMovie
	}
	idMovie := createMovie()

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
	empty := createParty(idWatcher, "no movies", "dddddd")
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

	// Two requests that save the same movie at once can leave two rows with its TMDB ID. A party has the movie
	// whichever row it was added with. This runs last, because it changes the parties.
	t.Run("by the TMDB ID of a movie that is saved twice", func(t *testing.T) {
		testhelpers.Ok(t, partyRepo.AddMovieToParties(ctx, []int{empty}, createMovie(), idWatcher), "failed to add movie")
		testhelpers.Equals(t, map[string]int{"two others": 2, "several members": 3}, byTMDBID(t, savedTMDBID))
	})
}
