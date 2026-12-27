package store_test

import (
	"context"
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
