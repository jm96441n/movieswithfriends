package http_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jm96441n/movieswithfriends/testhelpers"
)

const (
	heatTrailer = "https://www.youtube.com/watch?v=heat"
	heatVideos  = `{"results":[{"key":"heat","type":"Trailer"}]}`
	noTrailer   = "No Trailer Available"
)

// fakeVideos is a TMDB that knows every movie, and counts and answers the requests for their videos.
type fakeVideos struct {
	requests atomic.Int64
	// answer is replaced between requests only.
	answer http.HandlerFunc
}

func (f *fakeVideos) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var tmdbID int
	if _, err := fmt.Sscanf(r.URL.Path, "/movie/%d", &tmdbID); err != nil {
		http.NotFound(w, r)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/videos") {
		f.requests.Add(1)
		f.answer(w, r)
		return
	}
	fmt.Fprintf(w, `{"id":%d,"title":"Heat","release_date":"1995-12-15"}`, tmdbID)
}

func answerVideos(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}
}

// insertMovieWithoutTrailer returns the page of a movie whose trailer was never looked up.
func insertMovieWithoutTrailer(ctx context.Context, t *testing.T, conn *pgxpool.Pool) string {
	t.Helper()

	var id int
	err := conn.QueryRow(ctx, `insert into movies (title, poster_url, tmdb_id, overview, tagline)
		values ('Heat', '', $1, '', '') returning id_movie`, nextTMDBID()).Scan(&id)
	testhelpers.Ok(t, err, "failed to insert movie")
	return fmt.Sprintf("/movies/%d", id)
}

// openMovie returns whether the page has the trailer.
func openMovie(t *testing.T, app partyApp, page string) bool {
	t.Helper()

	rec := app.send(1, http.MethodGet, page, nil, false)
	testhelpers.Equals(t, http.StatusOK, rec.Code)
	hasTrailer := strings.Contains(rec.Body.String(), heatTrailer)
	testhelpers.Assert(t, strings.Contains(rec.Body.String(), noTrailer) != hasTrailer, "expected either a trailer or %q", noTrailer)
	return hasTrailer
}

func TestMoviesShowHandler_FindsTrailerLater(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_trailer_later_schema")
	tmdb := &fakeVideos{answer: answerVideos(http.StatusNotImplemented, "")}
	app := newPartyAppWithTMDB(t, connPool, tmdb.ServeHTTP)
	moveLastCheckBack := func(age string) {
		t.Helper()
		_, err := connPool.Exec(ctx, "update movies set trailer_checked_at = trailer_checked_at - $1::interval", age)
		testhelpers.Ok(t, err, "failed to move the last check back")
	}

	rec := app.send(1, http.MethodPost, "/movies/create", url.Values{"tmdb_id": {"949"}}, false)
	testhelpers.Equals(t, http.StatusSeeOther, rec.Code)
	page := rec.Header().Get("Location")
	testhelpers.Equals(t, int64(1), tmdb.requests.Load())

	// TMDB recovers, but was asked a moment ago.
	tmdb.answer = answerVideos(http.StatusOK, heatVideos)
	testhelpers.Assert(t, !openMovie(t, app, page), "expected no trailer right after saving the movie")
	moveLastCheckBack("59 minutes")
	testhelpers.Assert(t, !openMovie(t, app, page), "expected no trailer within the interval")
	testhelpers.Equals(t, int64(1), tmdb.requests.Load())

	moveLastCheckBack("1 minute")
	testhelpers.Assert(t, openMovie(t, app, page), "expected the trailer after the interval")
	testhelpers.Equals(t, int64(2), tmdb.requests.Load())

	// The trailer is saved, so TMDB is not asked again.
	moveLastCheckBack("1 day")
	testhelpers.Assert(t, openMovie(t, app, page), "expected the saved trailer")
	testhelpers.Equals(t, int64(2), tmdb.requests.Load())
}

func TestMoviesShowHandler_NoTrailer(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_no_trailer_schema")

	tests := map[string]struct {
		answer    http.HandlerFunc
		wantWarns int
	}{
		"TMDB has none":    {answer: answerVideos(http.StatusOK, `{"results":[]}`)},
		"TMDB fails":       {answer: answerVideos(http.StatusNotImplemented, ""), wantWarns: 1},
		"TMDB unavailable": {answer: answerVideos(http.StatusServiceUnavailable, ""), wantWarns: 1},
		"TMDB hangs":       {answer: func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, wantWarns: 1},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tmdb := &fakeVideos{answer: tc.answer}
			app := newPartyAppWithTMDB(t, connPool, tmdb.ServeHTTP)
			page := insertMovieWithoutTrailer(ctx, t, connPool)

			start := time.Now()
			testhelpers.Assert(t, !openMovie(t, app, page), "expected no trailer")
			elapsed := time.Since(start)
			// The lookup may take 1 second.
			testhelpers.Assert(t, elapsed < 3*time.Second, "expected the page soon, took %s", elapsed)
			testhelpers.Equals(t, int64(1), tmdb.requests.Load())
			testhelpers.Equals(t, tc.wantWarns, strings.Count(app.infoLog.String(), "level=WARN"))
			testhelpers.Equals(t, "", app.errorLog.String())
			testhelpers.Equals(t, 0, len(app.flash.errors))

			testhelpers.Assert(t, !openMovie(t, app, page), "expected no trailer in the second view")
			testhelpers.Equals(t, int64(1), tmdb.requests.Load())
		})
	}
}

func TestMoviesShowHandler_ConcurrentViewsAskForTrailerOnce(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_concurrent_trailer_schema")
	// TMDB takes a while, so that the views overlap.
	tmdb := &fakeVideos{answer: func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		fmt.Fprint(w, heatVideos)
	}}
	app := newPartyAppWithTMDB(t, connPool, tmdb.ServeHTTP)
	page := insertMovieWithoutTrailer(ctx, t, connPool)

	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if rec := app.send(1, http.MethodGet, page, nil, false); rec.Code != http.StatusOK {
				t.Errorf("expected status 200, got %d", rec.Code)
			}
		})
	}
	wg.Wait()

	testhelpers.Equals(t, int64(1), tmdb.requests.Load())
	testhelpers.Assert(t, openMovie(t, app, page), "expected the saved trailer")
}

func TestMoviesShowHandler_KeepsTrailerSavedMeanwhile(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_trailer_meanwhile_schema")
	var connsInUse atomic.Int32
	tmdb := &fakeVideos{answer: func(w http.ResponseWriter, _ *http.Request) {
		connsInUse.Store(connPool.Stat().AcquiredConns())
		if _, err := connPool.Exec(ctx, "update movies set trailer_url = 'https://example.com/other'"); err != nil {
			t.Errorf("failed to save the other trailer: %v", err)
		}
		fmt.Fprint(w, heatVideos)
	}}
	app := newPartyAppWithTMDB(t, connPool, tmdb.ServeHTTP)

	testhelpers.Assert(t, openMovie(t, app, insertMovieWithoutTrailer(ctx, t, connPool)), "expected the trailer from TMDB")
	// A slow TMDB must not keep connections or transactions open.
	testhelpers.Equals(t, int32(0), connsInUse.Load())

	var saved string
	err := connPool.QueryRow(ctx, "select trailer_url from movies").Scan(&saved)
	testhelpers.Ok(t, err, "failed to read trailer")
	testhelpers.Equals(t, "https://example.com/other", saved)
}

// The canceled view used up the check, so a reload would not find the trailer if the lookup stopped.
func TestMoviesShowHandler_CanceledDuringTrailerLookup(t *testing.T) {
	t.Parallel()

	connPool := testhelpers.SetupConnPool(t.Context(), t, "partymgmt_http_trailer_canceled_schema")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tmdb := &fakeVideos{answer: func(w http.ResponseWriter, _ *http.Request) {
		cancel()
		fmt.Fprint(w, heatVideos)
	}}
	app := newPartyAppWithTMDB(t, connPool, tmdb.ServeHTTP)
	page := insertMovieWithoutTrailer(t.Context(), t, connPool)

	app.handlerFor(1).ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, page, nil))

	testhelpers.Assert(t, openMovie(t, app, page), "expected the saved trailer after a reload")
	testhelpers.Equals(t, int64(1), tmdb.requests.Load())
	testhelpers.Equals(t, 0, strings.Count(app.infoLog.String(), "level=WARN"))
	testhelpers.Equals(t, "", app.errorLog.String())
}

func TestGetAddMovieToPartyModal_DoesNotLookForTrailer(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_modal_trailer_schema")
	tmdb := &fakeVideos{answer: answerVideos(http.StatusOK, heatVideos)}
	app := newPartyAppWithTMDB(t, connPool, tmdb.ServeHTTP)

	rec := app.send(1, http.MethodGet, insertMovieWithoutTrailer(ctx, t, connPool)+"/modal?type=id", nil, true)
	testhelpers.Equals(t, http.StatusOK, rec.Code)
	testhelpers.Equals(t, int64(0), tmdb.requests.Load())
}
