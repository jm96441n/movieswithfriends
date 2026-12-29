package http_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestInvalidIDs(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_invalid_ids_schema")
	t.Cleanup(connPool.Close)
	f := seedPartyFixture(ctx, t, connPool)
	idParty := fmt.Sprint(f.idParty)
	before := databaseState(ctx, t, connPool)

	badRequest := errorResponse{status: http.StatusBadRequest}
	notFound := errorResponse{status: http.StatusNotFound}

	tests := map[string]struct {
		method string
		// request returns the target and the form for an ID.
		request func(id string) (string, url.Values)
		want    errorResponse
		// wantLog is empty if the handler does not log the invalid ID.
		wantLog string
	}{
		"movie page": {
			http.MethodGet,
			func(id string) (string, url.Values) { return "/movies/" + id, nil },
			badRequest,
			"",
		},
		"dialog, movie ID": {
			http.MethodGet,
			func(id string) (string, url.Values) { return "/movies/" + id + "/modal?type=id", nil },
			badRequest,
			"",
		},
		"dialog, TMDB ID": {
			http.MethodGet,
			func(id string) (string, url.Values) { return "/movies/" + id + "/modal?type=tmdb", nil },
			badRequest,
			"",
		},
		"create movie": {
			http.MethodPost,
			func(id string) (string, url.Values) { return "/movies/create", url.Values{"tmdb_id": {id}} },
			errorResponse{status: http.StatusSeeOther, redirect: "/movies", flash: "There was an error navigating to this movie, try again."},
			"invalid tmdb_id",
		},
		"add movie, movie ID": {
			http.MethodPost,
			func(id string) (string, url.Values) {
				return "/party_movies", url.Values{"movie_id": {id}, "party_ids[]": {idParty}}
			},
			badRequest,
			"invalid movie",
		},
		"add movie, TMDB ID": {
			http.MethodPost,
			func(id string) (string, url.Values) {
				return "/party_movies", url.Values{"tmdb_id": {id}, "party_ids[]": {idParty}}
			},
			badRequest,
			"invalid movie",
		},
		"add movie, party ID": {
			http.MethodPost,
			func(id string) (string, url.Values) {
				return "/party_movies", url.Values{"movie_id": {"1"}, "party_ids[]": {idParty, id}}
			},
			notFound,
			"rejected request for a party",
		},
		"party page": {
			http.MethodGet,
			func(id string) (string, url.Values) { return "/parties/" + id, nil },
			notFound,
			"rejected request for a party",
		},
		"mark as watched": {
			http.MethodPost,
			func(id string) (string, url.Values) { return "/parties/" + idParty + "/movies/" + id, nil },
			notFound,
			"",
		},
		"accept invitation": {
			http.MethodPost,
			func(id string) (string, url.Values) { return "/party_members", url.Values{"partyID": {id}} },
			errorResponse{status: http.StatusSeeOther, redirect: "/parties", flash: acceptError},
			"invalid partyID",
		},
		"decline invitation": {
			http.MethodDelete,
			func(id string) (string, url.Values) { return "/invitations?partyID=" + id, nil },
			errorResponse{status: http.StatusSeeOther, redirect: "/parties", flash: declineError},
			"invalid partyID",
		},
	}
	for name, tc := range tests {
		// The first and the fifth one are just outside the range of the 32-bit database columns.
		for _, id := range []string{"-2147483649", "-1", "0", "abc", "2147483648", strings.Repeat("7", 1000)} {
			t.Run(fmt.Sprintf("%s %.15s", name, id), func(t *testing.T) {
				t.Parallel()

				app := newPartyApp(t, connPool)
				target, form := tc.request(id)
				rec := app.send(f.idMember, tc.method, target, form, false)

				got := errorResponse{status: rec.Code, redirect: rec.Header().Get("Location")}
				if len(app.flash.errors) > 0 {
					got.flash = app.flash.errors[0]
				}
				testhelpers.Equals(t, tc.want, got)
				// Creating a movie gives the same response when the query or TMDB fails, so only the log tells them apart.
				testhelpers.Assert(t, !strings.Contains(app.errorLog.String(), "failed to"), "expected the ID to be rejected before it is used, got: %s", app.errorLog)
				logs := app.infoLog.String()
				if tc.wantLog != "" {
					testhelpers.Assert(t, strings.Contains(logs, tc.wantLog) && strings.Contains(logs, "ID is not"), "expected %q and the reason in log %s", tc.wantLog, logs)
				}
				testhelpers.Assert(t, !strings.Contains(logs, "7777777777"), "expected no long ID in log of %d bytes", len(logs))
				testhelpers.Equals(t, before, databaseState(ctx, t, connPool))
			})
		}
	}
}

func TestLargestIDIsValid(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_largest_id_schema")
	t.Cleanup(connPool.Close)
	f := seedPartyFixture(ctx, t, connPool)

	app := newPartyApp(t, connPool)
	rec := app.send(f.idMember, http.MethodGet, "/movies/2147483647", nil, false)

	testhelpers.Equals(t, http.StatusSeeOther, rec.Code)
	testhelpers.Equals(t, "/movies", rec.Header().Get("Location"))
	testhelpers.Equals(t, []string{"Could not find the requested movie in the database, try again"}, app.flash.errors)
}
