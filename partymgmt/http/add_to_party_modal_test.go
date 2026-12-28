package http_test

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

var modalPartyRegex = regexp.MustCompile(`text-break">([^<]*)</div>\s*<small class="text-muted"\s*>([^<]*)</small`)

// TestAddMovieToPartyModal checks that the dialog lists the same parties in the same order from the search results as from the
// movie page: first those that have the movie, then the others.
func TestAddMovieToPartyModal(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_add_to_party_modal_schema")
	app := newPartyApp(t, connPool)

	// The owner's Movie Club has two movies, and a second member. The fixture's movies do not have savedTMDBID.
	f := seedPartyFixture(ctx, t, connPool)
	const savedTMDBID, unsavedTMDBID = 100, 999
	idMovie, err := store.NewMoviesRepository(connPool).CreateMovie(ctx, store.CreateMovieParams{Title: "Ronin", TMDBID: savedTMDBID})
	testhelpers.Ok(t, err, "failed to create movie")

	repo := store.NewPartyRepository(connPool)
	for _, party := range []struct {
		idOwner       int
		name, shortID string
		movies        []int
	}{
		{f.idOwner, "Has Only It", "modal1", []int{idMovie}},
		{f.idOwner, "Has It And Others", "modal2", []int{idMovie, f.idSelected, f.idUnwatched}},
		{f.idOwner, "Empty", "modal3", nil},
		{f.idOutsider, "Not A Member", "modal4", []int{f.idSelected}},
	} {
		idParty, err := repo.CreateParty(ctx, party.idOwner, party.name, party.shortID)
		testhelpers.Ok(t, err, "failed to create party")
		for _, id := range party.movies {
			testhelpers.Ok(t, repo.AddMovieToParties(ctx, []int{idParty}, id, party.idOwner), "failed to add movie")
		}
	}

	saved := []string{"Has It And Others: Already added", "Has Only It: Already added", "Empty: 0 movies", "Movie Club: 2 movies"}
	tests := map[string]struct {
		idWatcher int
		path      string
		want      []string
	}{
		"from the movie page":                {f.idOwner, fmt.Sprintf("/movies/%d/modal?type=id", idMovie), saved},
		"from search":                        {f.idOwner, fmt.Sprintf("/movies/%d/modal?type=tmdb", savedTMDBID), saved},
		"from search, movie is not saved":    {f.idOwner, fmt.Sprintf("/movies/%d/modal?type=tmdb", unsavedTMDBID), []string{"Empty: 0 movies", "Has It And Others: 3 movies", "Has Only It: 1 movie", "Movie Club: 2 movies"}},
		"from search, user is only invited":  {f.idInvited, fmt.Sprintf("/movies/%d/modal?type=tmdb", savedTMDBID), nil},
		"from search, user is not the owner": {f.idMember, fmt.Sprintf("/movies/%d/modal?type=tmdb", savedTMDBID), []string{"Movie Club: 2 movies"}},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			rec := app.send(tc.idWatcher, http.MethodGet, tc.path, nil, true)
			testhelpers.Equals(t, http.StatusOK, rec.Code)
			var got []string
			for _, match := range modalPartyRegex.FindAllStringSubmatch(rec.Body.String(), -1) {
				got = append(got, match[1]+": "+match[2])
			}
			testhelpers.Equals(t, tc.want, got)
		})
	}
}
