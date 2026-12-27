package e2e_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/e2e/internal/helpers"
	"github.com/mxschmitt/playwright-go"
)

func TestEmptyStates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	connPool, page, port := helpers.SetupSuite(ctx, t)

	account := helpers.SeedAccountWithProfile(ctx, t, connPool, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
	_, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, connPool, helpers.PartyConfig{NumMembers: 1})
	helpers.LoginAs(t, page, account)

	tests := []struct {
		name    string
		path    string
		message string
		action  string
		target  string
	}{
		{"parties", "/parties", "You're not in any parties yet", "Create Party", "/parties/new"},
		{"watch history", "/profile", "Nothing watched yet", "Go to My Parties", "/parties"},
		{"search results", "/movies?search=zzqxjvkwqpzzqx", "No movies found for", "Clear Search", "/movies"},
		{"movies to pick from", fmt.Sprintf("/parties/%d", partyID), "Nothing to Pick From", "Find Movies", "/movies"},
		{"movies to watch", fmt.Sprintf("/parties/%d", partyID), "No movies waiting to be watched", "Add Movies", "/movies"},
	}

	// The tests share one page, so they run in order.
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if strings.HasPrefix(tc.path, "/parties/") {
				// Only now, because the party list has to be empty at first.
				_, err := connPool.Exec(ctx, `INSERT INTO party_members (id_party, id_member) VALUES ($1, $2) ON CONFLICT DO NOTHING`, partyID, account.ProfileID)
				helpers.Ok(t, err, "failed to join party")
			}

			_, err := page.Goto(fmt.Sprintf("http://localhost:%s%s", port, tc.path))
			helpers.Ok(t, err, "could not goto %s", tc.path)

			asserter := playwright.NewPlaywrightAssertions()
			helpers.Ok(t, asserter.Locator(page.GetByText(tc.message)).ToBeVisible(), "expected message %q", tc.message)
			helpers.Ok(t, asserter.Locator(page.Locator(".pagination")).ToHaveCount(0), "expected no pagination")

			action := page.GetByRole("link", playwright.PageGetByRoleOptions{Name: tc.action, Exact: playwright.Bool(true)})
			helpers.Ok(t, asserter.Locator(action).ToHaveAttribute("href", tc.target), "expected %q to lead to %s", tc.action, tc.target)
		})
	}
}
