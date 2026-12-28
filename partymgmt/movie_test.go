package partymgmt_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestMovieService_ConcurrentFirstSaves(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_concurrent_first_saves_schema")
	logger := slog.New(slog.DiscardHandler)

	// TMDB answers once both requests ask for the movie, so neither found it in the database.
	const tmdbID = 949
	var waiting, connsInUse atomic.Int32
	bothWaiting := make(chan struct{})
	tmdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case fmt.Sprintf("/movie/%d", tmdbID):
			if waiting.Add(1) == 2 {
				connsInUse.Store(connPool.Stat().AcquiredConns())
				close(bothWaiting)
			}
			select {
			case <-bothWaiting:
			case <-r.Context().Done():
				return
			}
			fmt.Fprintf(w, `{"id":%d,"title":"Heat","release_date":"1995-12-15"}`, tmdbID)
		default:
			fmt.Fprint(w, "{}")
		}
	}))
	t.Cleanup(tmdb.Close)
	client, err := partymgmt.NewTMDBClient(ctx, tmdb.URL, "key", logger)
	testhelpers.Ok(t, err, "failed to create TMDB client")
	service := partymgmt.NewMovieService(client, store.NewMoviesRepository(connPool))

	var (
		wg                sync.WaitGroup
		created, gotten   int
		createErr, getErr error
		wantedID          = tmdbID
	)
	wg.Go(func() { created, createErr = service.CreateMovie(ctx, logger, tmdbID) })
	wg.Go(func() {
		gotten, getErr = service.GetOrCreateMovie(ctx, logger, partymgmt.MovieID{TMDBID: &wantedID})
	})
	wg.Wait()

	testhelpers.Ok(t, createErr, "failed to create movie")
	testhelpers.Ok(t, getErr, "failed to get or create movie")
	testhelpers.Equals(t, int32(2), waiting.Load())
	// A slow TMDB must not keep connections or transactions open.
	testhelpers.Equals(t, int32(0), connsInUse.Load())

	var rows int
	err = connPool.QueryRow(ctx, "select count(*) from movies where tmdb_id = $1", tmdbID).Scan(&rows)
	testhelpers.Ok(t, err, "failed to count movies")
	testhelpers.Assert(t, rows == 1 && created == gotten, "expected both requests to get the same single movie, got IDs %d and %d, and %d rows", created, gotten, rows)
}
