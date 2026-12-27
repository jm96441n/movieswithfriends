package http_test

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

var countRegex = regexp.MustCompile(`\d+ (members?|movies?)\b`)

// TestMemberAndMovieCounts checks every place that counts the members or movies of a party.
func TestMemberAndMovieCounts(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_counts_schema")
	t.Cleanup(connPool.Close)
	app := newPartyApp(t, connPool)

	// The first party has two members and two movies, the second has one of each.
	f := seedPartyFixture(ctx, t, connPool)
	repo := store.NewPartyRepository(connPool)
	idSmall, err := repo.CreateParty(ctx, f.idOwner, "Small Club", "small1")
	testhelpers.Ok(t, err, "failed to create party")
	testhelpers.Ok(t, repo.AddMovieToParties(ctx, []int{idSmall}, f.idSelected, f.idOwner), "failed to add movie")
	err = store.NewInvitationsRepository(connPool).CreateInviteForWatcher(ctx, idSmall, f.idInvited, "small@example.com")
	testhelpers.Ok(t, err, "failed to create invitation")

	all := []string{"1 member", "1 movie", "2 members", "2 movies"}
	tests := map[string]struct {
		idWatcher int
		path      string
		want      []string
	}{
		"party page, one of each":  {f.idOwner, fmt.Sprintf("/parties/%d", idSmall), []string{"1 member", "1 movie"}},
		"party page, two of each":  {f.idOwner, fmt.Sprintf("/parties/%d", f.idParty), []string{"2 members", "2 movies"}},
		"party list":               {f.idOwner, "/parties/", all},
		"party list, invitations":  {f.idInvited, "/parties/", all},
		"dialog to add to a party": {f.idOwner, fmt.Sprintf("/movies/%d/modal?type=id", f.idOtherMovie), []string{"1 movie", "2 movies"}},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			rec := app.send(tc.idWatcher, http.MethodGet, tc.path, nil, strings.Contains(tc.path, "modal"))
			testhelpers.Equals(t, http.StatusOK, rec.Code)
			got := countRegex.FindAllString(rec.Body.String(), -1)
			slices.Sort(got)
			testhelpers.Equals(t, tc.want, got)
		})
	}
}
