package http_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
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
			testhelpers.Equals(t, []string{"HX-Request, HX-History-Restore-Request"}, rec.Header().Values("Vary"))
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
