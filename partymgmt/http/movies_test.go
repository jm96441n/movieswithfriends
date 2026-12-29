package http_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestMoviesIndexHandler_FragmentOnlyForHTMXSwaps(t *testing.T) {
	t.Parallel()

	// The search does not use the database.
	connPool, err := pgxpool.New(context.Background(), "postgres://localhost/unused")
	testhelpers.Ok(t, err, "failed to create pool")
	t.Cleanup(connPool.Close)
	handler := newPartyApp(t, connPool).handlerFor(1)

	tests := map[string]struct {
		headers  []string
		wantPage bool
	}{
		"browser request":      {wantPage: true},
		"htmx request":         {headers: []string{"HX-Request"}, wantPage: false},
		"htmx history request": {headers: []string{"HX-Request", "HX-History-Restore-Request"}, wantPage: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "/movies?search=heat", nil)
			for _, header := range tc.headers {
				req.Header.Set(header, "true")
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			testhelpers.Equals(t, http.StatusOK, rec.Code)
			testhelpers.Equals(t, tc.wantPage, strings.Contains(rec.Body.String(), "<html"))
			testhelpers.Equals(t, []string{"Accept-Encoding", "HX-Request, HX-History-Restore-Request"}, rec.Header().Values("Vary"))
		})
	}
}

func TestMoviesIndexHandler_NoResults(t *testing.T) {
	t.Parallel()

	// The search does not use the database.
	connPool, err := pgxpool.New(context.Background(), "postgres://localhost/unused")
	testhelpers.Ok(t, err, "failed to create pool")
	t.Cleanup(connPool.Close)

	const (
		start       = "Start typing"
		noMovies    = "No movies found"
		unavailable = "Movie search is unavailable"
	)
	brokenSearch := fmt.Sprintf("/movies?search=heat+%%26+%d", brokenTMDBID)
	searchBox := fmt.Sprintf(`value="heat &amp; %d"`, brokenTMDBID)
	retryLink := fmt.Sprintf(`href="/movies?search=heat%%20%%26%%20%d"`, brokenTMDBID)

	tests := map[string]struct {
		target      string
		htmx        bool
		canceled    bool
		wantMessage string
		want        []string
		wantCache   string
		wantErrors  int
	}{
		"no search": {target: "/movies", wantMessage: start},
		// Canceled, so that a search would fail.
		"empty search":  {target: "/movies?search=", htmx: true, canceled: true, wantMessage: start},
		"nothing found": {target: "/movies?search=heat", wantMessage: noMovies},
		"search fails": {
			target: brokenSearch, wantMessage: unavailable, want: []string{searchBox, retryLink, `hx-history="false"`},
			wantCache: "no-store", wantErrors: 1,
		},
		"search fails in htmx": {
			target: brokenSearch, htmx: true, wantMessage: unavailable, want: []string{retryLink, `hx-history="false"`},
			wantCache: "no-store", wantErrors: 1,
		},
		"canceled by the client": {
			target: "/movies?search=heat", htmx: true, canceled: true, wantMessage: unavailable, wantCache: "no-store",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			app := newPartyApp(t, connPool)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.canceled {
				cancel()
			}
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, tc.target, nil)
			if tc.htmx {
				req.Header.Set("HX-Request", "true")
			}
			rec := httptest.NewRecorder()
			app.handlerFor(1).ServeHTTP(rec, req)

			testhelpers.Equals(t, http.StatusOK, rec.Code)
			testhelpers.Equals(t, !tc.htmx, strings.Contains(rec.Body.String(), "<html"))
			testhelpers.Equals(t, tc.wantCache, rec.Header().Get("Cache-Control"))
			for _, message := range []string{start, noMovies, unavailable} {
				want := message == tc.wantMessage
				testhelpers.Assert(t, strings.Contains(rec.Body.String(), message) == want, "expected presence of %q to be %t", message, want)
			}
			for _, text := range tc.want {
				testhelpers.Assert(t, strings.Contains(rec.Body.String(), text), "expected %q in %s", text, rec.Body)
			}
			testhelpers.Equals(t, tc.wantErrors, strings.Count(app.errorLog.String(), "level=ERROR"))
			testhelpers.Equals(t, 0, len(app.flash.errors))
		})
	}
}

func TestMoviesIndexHandler_LongSearch(t *testing.T) {
	t.Parallel()

	// The search does not use the database.
	connPool, err := pgxpool.New(context.Background(), "postgres://localhost/unused")
	testhelpers.Ok(t, err, "failed to create pool")
	t.Cleanup(connPool.Close)

	// Two bytes per character, because the limit counts characters.
	longest := strings.Repeat("é", 200)
	tests := map[string]struct {
		term         string
		wantSearches int64
	}{
		"longest":              {longest, 1},
		"longest, with spaces": {" " + longest + " ", 1},
		"too long":             {longest + "é", 0},
	}
	for name, tc := range tests {
		for _, htmx := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, htmx %t", name, htmx), func(t *testing.T) {
				t.Parallel()

				var searches atomic.Int64
				app := newPartyAppWithTMDB(t, connPool, func(w http.ResponseWriter, _ *http.Request) {
					searches.Add(1)
					fmt.Fprint(w, "{}")
				})
				rec := app.send(1, http.MethodGet, "/movies?search="+url.QueryEscape(tc.term), nil, htmx)

				testhelpers.Equals(t, http.StatusOK, rec.Code)
				testhelpers.Equals(t, tc.wantSearches, searches.Load())
				testhelpers.Assert(t, strings.Contains(rec.Body.String(), "No movies found for &ldquo;"+tc.term+"&rdquo;"), "expected no results in %s", rec.Body)
				testhelpers.Assert(t, htmx || strings.Contains(rec.Body.String(), `value="`+tc.term+`"`), "expected the term in the search box in %s", rec.Body)
				testhelpers.Assert(t, !strings.Contains(app.infoLog.String(), "é"), "expected no search term in log %s", app.infoLog)
			})
		}
	}
}

func TestMoviesIndexHandler_ResultDetails(t *testing.T) {
	t.Parallel()

	// The search does not use the database.
	connPool, err := pgxpool.New(context.Background(), "postgres://localhost/unused")
	testhelpers.Ok(t, err, "failed to create pool")
	t.Cleanup(connPool.Close)

	detailsLine := regexp.MustCompile(`(?s)<p class="text-muted small mb-2">(.*?)</p>`)
	tests := map[string]struct {
		releaseDate string
		genreIDs    string
		// want is the line with the release date and genres. The line is left out if there is nothing to show.
		want []string
	}{
		"complete":                {"1999-03-31", "[80]", []string{"Mar 31, 1999 • Crime"}},
		"only the date":           {"1999-03-31", "[]", []string{"Mar 31, 1999"}},
		"only genres":             {"", "[80]", []string{"Crime"}},
		"neither":                 {"", "[]", nil},
		"invalid date":            {"soon", "[80]", []string{"Crime"}},
		"invalid date, no genres": {"soon", "[]", nil},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			app := newPartyAppWithTMDB(t, connPool, func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"results":[{"id":1,"title":"Heat","release_date":%q,"genre_ids":%s}]}`, tc.releaseDate, tc.genreIDs)
			})
			for _, htmx := range []bool{false, true} {
				rec := app.send(1, http.MethodGet, "/movies?search=heat", nil, htmx)
				body := rec.Body.String()

				testhelpers.Equals(t, http.StatusOK, rec.Code)
				testhelpers.Equals(t, !htmx, strings.Contains(body, "<html"))
				testhelpers.Assert(t, strings.Contains(body, ">Heat</h5>"), "expected the movie in %s", body)
				var details []string
				for _, match := range detailsLine.FindAllStringSubmatch(body, -1) {
					details = append(details, strings.Join(strings.Fields(match[1]), " "))
				}
				testhelpers.Equals(t, tc.want, details)
			}
		})
	}
}

func TestMoviesCreateHandler_TMDBFails(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_create_movie_schema")
	t.Cleanup(connPool.Close)

	tests := map[string]struct {
		tmdbID     int
		wantFlash  string
		wantWarns  int
		wantErrors int
	}{
		"unknown movie": {tmdbID: missingTMDBID, wantFlash: "This movie could not be found.", wantWarns: 1},
		"broken response": {
			tmdbID:     brokenTMDBID,
			wantFlash:  "There was an error navigating to this movie, try again.",
			wantErrors: 1,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			app := newPartyApp(t, connPool)
			rec := app.send(1, http.MethodPost, "/movies/create", url.Values{"tmdb_id": {fmt.Sprint(tc.tmdbID)}}, false)

			testhelpers.Equals(t, http.StatusSeeOther, rec.Code)
			testhelpers.Equals(t, "/movies", rec.Header().Get("Location"))
			testhelpers.Equals(t, []string{tc.wantFlash}, app.flash.errors)
			testhelpers.Equals(t, tc.wantWarns, strings.Count(app.infoLog.String(), "level=WARN"))
			testhelpers.Equals(t, tc.wantErrors, strings.Count(app.errorLog.String(), "level=ERROR"))
			testhelpers.Equals(t, "[]", databaseState(ctx, t, connPool)["movies"])
		})
	}
}

func TestMoviesShowHandler_UnknownDetails(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_show_movie_schema")
	t.Cleanup(connPool.Close)
	app := newPartyApp(t, connPool)

	// The icons are in the quick info row and the labels in the Details card.
	date := []string{"fa-calendar", ">Release Date<", "Jun 15, 1995"}
	runtime := []string{"fa-clock", ">Runtime<", "2h 50m"}
	genres := []string{"fa-film", "Crime, Drama"}
	trailer := []string{"Watch Trailer"}
	budget := []string{">Budget<", "$60 million"}
	card := []string{">Details<", `class="col-lg-4"`}
	all := slices.Concat(date, runtime, genres, trailer, budget, card)

	tests := map[string]struct {
		// set is applied to a movie that has all details.
		set         string
		wantMissing []string
	}{
		"complete":        {"title = title", nil},
		"all null":        {"runtime = null, release_date = null, genres = null, trailer_url = null, budget = null", all},
		"null date":       {"release_date = null", date},
		"null runtime":    {"runtime = null", runtime},
		"runtime of zero": {"runtime = 0", runtime},
		"null genres":     {"genres = null", genres},
		"no genres":       {"genres = '{}'", genres},
		"null trailer":    {"trailer_url = null", trailer},
		"null budget":     {"budget = null", budget},
		"budget of zero":  {"budget = 0", budget},
		"negative budget": {"budget = -1", budget},
		"only date":       {"runtime = null, budget = 0", slices.Concat(runtime, budget)},
		"only runtime":    {"release_date = null, budget = 0", slices.Concat(date, budget)},
		"only budget":     {"release_date = null, runtime = null", slices.Concat(date, runtime)},
		"no card rows":    {"release_date = null, runtime = 0, budget = 0", slices.Concat(date, runtime, budget, card)},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var id int
			err := connPool.QueryRow(ctx, `insert into movies (title, poster_url, tmdb_id, overview, tagline, runtime, release_date, genres, trailer_url, budget)
				values ('Heat', '', $1, '', '', 170, '1995-06-15', '{Crime,Drama}', 'https://www.youtube.com/watch?v=heat', 60000000) returning id_movie`, nextTMDBID()).Scan(&id)
			testhelpers.Ok(t, err, "failed to insert movie")
			_, err = connPool.Exec(ctx, "update movies set "+tc.set+" where id_movie = $1", id)
			testhelpers.Ok(t, err, "failed to set details")

			rec := app.send(1, http.MethodGet, fmt.Sprintf("/movies/%d", id), nil, false)
			testhelpers.Equals(t, http.StatusOK, rec.Code)
			// The navigation and footer have some of the same icons.
			_, body, foundStart := strings.Cut(rec.Body.String(), `id="movie-header"`)
			body, _, foundEnd := strings.Cut(body, `id="addToPartyModalContainer"`)
			testhelpers.Assert(t, foundStart && foundEnd, "expected the movie on the page")
			for _, text := range all {
				want := !slices.Contains(tc.wantMissing, text)
				testhelpers.Assert(t, strings.Contains(body, text) == want, "expected presence of %q to be %t", text, want)
			}
			testhelpers.Assert(t, !strings.Contains(body, "0h 0m"), "unexpected runtime of zero")
		})
	}
}
