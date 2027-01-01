package http_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestAddMovieToParties(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_add_movie_to_parties_schema")
	t.Cleanup(connPool.Close)
	app := newPartyApp(t, connPool)

	tests := map[string]struct {
		// form is completed with the ID of the party, unless noParty is set.
		form    func(f partyFixture) url.Values
		noParty bool
		// brokenTable is not available during the request.
		brokenTable string

		wantStatus int
		wantAdded  int
		wantErrors int
	}{
		"new movie": {
			form:       func(f partyFixture) url.Values { return url.Values{"movie_id": {fmt.Sprint(f.idOtherMovie)}} },
			wantStatus: http.StatusOK, wantAdded: 1,
		},
		"already added": {
			form:       func(f partyFixture) url.Values { return url.Values{"movie_id": {fmt.Sprint(f.idSelected)}} },
			wantStatus: http.StatusOK,
		},
		"no party": {
			// Looking up this movie would fail.
			form:       func(partyFixture) url.Values { return url.Values{"tmdb_id": {fmt.Sprint(brokenTMDBID)}} },
			noParty:    true,
			wantStatus: http.StatusOK,
		},
		"missing movie": {
			form:       func(partyFixture) url.Values { return url.Values{"movie_id": {"999999"}} },
			wantStatus: http.StatusNotFound,
		},
		"movie unknown to TMDB": {
			form:       func(partyFixture) url.Values { return url.Values{"tmdb_id": {fmt.Sprint(missingTMDBID)}} },
			wantStatus: http.StatusNotFound,
		},
		"no movie": {
			form:       func(partyFixture) url.Values { return url.Values{} },
			wantStatus: http.StatusBadRequest,
		},
		"two kinds of movie ID": {
			form:       func(partyFixture) url.Values { return url.Values{"movie_id": {"1"}, "tmdb_id": {"1"}} },
			wantStatus: http.StatusBadRequest,
		},
		"invalid movie ID": {
			form:       func(partyFixture) url.Values { return url.Values{"movie_id": {"abc"}} },
			wantStatus: http.StatusBadRequest,
		},
		"movie ID out of range": {
			form:       func(partyFixture) url.Values { return url.Values{"movie_id": {"99999999999"}} },
			wantStatus: http.StatusBadRequest,
		},
		"invalid TMDB ID": {
			form:       func(partyFixture) url.Values { return url.Values{"tmdb_id": {"abc"}} },
			wantStatus: http.StatusBadRequest,
		},
		"TMDB fails": {
			form:       func(partyFixture) url.Values { return url.Values{"tmdb_id": {fmt.Sprint(brokenTMDBID)}} },
			wantStatus: http.StatusInternalServerError, wantErrors: 1,
		},
		"database fails to find the movie": {
			form:        func(partyFixture) url.Values { return url.Values{"tmdb_id": {"1"}} },
			brokenTable: "movies",
			wantStatus:  http.StatusInternalServerError, wantErrors: 1,
		},
		"database fails to add the movie": {
			form:        func(f partyFixture) url.Values { return url.Values{"movie_id": {fmt.Sprint(f.idOtherMovie)}} },
			brokenTable: "party_movies",
			wantStatus:  http.StatusInternalServerError, wantErrors: 1,
		},
	}

	// Some cases rename a table of the shared schema, so they must not run in parallel.
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			f := seedPartyFixture(ctx, t, connPool)
			form := tc.form(f)
			if !tc.noParty {
				form.Set("party_ids[]", fmt.Sprint(f.idParty))
			}
			before := countRows(ctx, t, connPool, "party_movies", f.idParty)
			moviesBefore := databaseState(ctx, t, connPool)["movies"]
			app.errorLog.Reset()
			app.infoLog.Reset()

			if tc.brokenTable != "" {
				_, err := connPool.Exec(ctx, fmt.Sprintf("alter table %[1]s rename to %[1]s_gone", tc.brokenTable))
				testhelpers.Ok(t, err, "failed to break table")
			}
			rec := app.send(f.idMember, http.MethodPost, "/party_movies", form, true)
			if tc.brokenTable != "" {
				_, err := connPool.Exec(ctx, fmt.Sprintf("alter table %[1]s_gone rename to %[1]s", tc.brokenTable))
				testhelpers.Ok(t, err, "failed to repair table")
			}

			testhelpers.Equals(t, tc.wantStatus, rec.Code)
			wantTrigger := ""
			if tc.wantStatus == http.StatusOK {
				wantTrigger = "MovieAddedToParties"
			}
			testhelpers.Equals(t, wantTrigger, rec.Header().Get("HX-Trigger"))
			testhelpers.Equals(t, before+tc.wantAdded, countRows(ctx, t, connPool, "party_movies", f.idParty))
			testhelpers.Equals(t, moviesBefore, databaseState(ctx, t, connPool)["movies"])
			if tc.wantStatus == http.StatusNotFound {
				testhelpers.Equals(t, 1, strings.Count(app.infoLog.String(), "level=WARN"))
			}
			testhelpers.Assert(t, strings.Count(app.errorLog.String(), "\n") == tc.wantErrors, "expected %d logged errors, got: %s", tc.wantErrors, app.errorLog)
		})
	}
}

func TestAddMovieToParties_RemovedAfterAccessCheck(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_add_movie_after_removal_schema")
	app := newPartyApp(t, connPool)
	f := seedPartyFixture(ctx, t, connPool)
	before := countRows(ctx, t, connPool, "party_movies", f.idParty)

	// The access check still sees the membership, and adding the movie waits for the commit.
	removal, err := connPool.Begin(ctx)
	testhelpers.Ok(t, err, "failed to begin transaction")
	defer removal.Rollback(ctx)
	_, err = removal.Exec(ctx, "delete from party_members where id_party = $1 and id_member = $2", f.idParty, f.idMember)
	testhelpers.Ok(t, err, "failed to delete membership")

	response := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		form := url.Values{"movie_id": {fmt.Sprint(f.idOtherMovie)}, "party_ids[]": {fmt.Sprint(f.idParty)}}
		response <- app.send(f.idMember, http.MethodPost, "/party_movies", form, true)
	}()
	testhelpers.WaitForBlockedBy(ctx, t, connPool, removal.Conn().PgConn().PID())
	testhelpers.Ok(t, removal.Commit(ctx), "failed to commit")
	rec := <-response

	testhelpers.Equals(t, http.StatusNotFound, rec.Code)
	testhelpers.Equals(t, "", rec.Header().Get("HX-Trigger"))
	testhelpers.Equals(t, before, countRows(ctx, t, connPool, "party_movies", f.idParty))
	testhelpers.Equals(t, "", app.errorLog.String())
	logs := app.infoLog.String()
	testhelpers.Assert(t, strings.Count(logs, "level=WARN") == 1, "expected one warning, got: %s", logs)
	// Only the handler logs party_ids, so this also shows that the access check let the request through.
	want := fmt.Sprintf("watcher_id=%d party_ids=[%d]", f.idMember, f.idParty)
	testhelpers.Assert(t, strings.Contains(logs, want), "expected a warning with %s, got: %s", want, logs)
}
