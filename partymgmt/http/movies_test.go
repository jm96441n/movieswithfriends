package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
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
