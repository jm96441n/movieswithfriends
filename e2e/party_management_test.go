package e2e_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/e2e/internal/helpers"
	"github.com/mxschmitt/playwright-go"
)

var partyPathRegex = regexp.MustCompile(`localhost:\d+/parties/\d+`)

func TestCreateParty(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool, page, port := helpers.SetupSuite(ctx, t)

	tests := map[string]func(t *testing.T){
		"testCreatePartyIsSuccessful": testCreatePartyIsSuccessful(ctx, connPool, page, port),
		"testPartyPageShowsActivity":  testPartyPageShowsActivity(ctx, connPool, page, port),
	}

	for name, testFn := range tests {
		t.Run(name, testFn)
	}
}

func testPartyShowPageNavigation(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		// accountInfo := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{})
	}
}

func testCreatePartyIsSuccessful(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		accountInfo := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		helpers.LoginAs(t, page, accountInfo)

		cases := map[string]struct {
			startPage        string
			createButtonText string
			partyName        string
		}{
			"profilePage": {
				startPage:        "profile",
				createButtonText: "Create Party",
				partyName:        "From Profile Page Party",
			},
			"partiesPage-CreatePartyButton": {
				startPage:        "parties",
				createButtonText: "Create Party",
				partyName:        "From Parties Page Create Party Button",
			},
			"partiesPage-CreateNewPartyButton": {
				startPage:        "parties",
				createButtonText: "Create New Party",
				partyName:        "From Parties Page Create New Party Button",
			},
		}

		for name, testCase := range cases {
			t.Run(name, func(t *testing.T) {
				_, err := page.Goto(fmt.Sprintf("http://localhost:%s/%s", appPort, testCase.startPage))
				helpers.Ok(t, err, "could not goto %s page", testCase.startPage)

				helpers.Assert(t, strings.Contains(page.URL(), fmt.Sprintf("/%s", testCase.startPage)), "expected to be on profile page, got %s", page.URL())

				helpers.Ok(t, page.GetByRole("link", playwright.PageGetByRoleOptions{Name: testCase.createButtonText}).Click(), "failed to click create party button on %s page", testCase.startPage)

				helpers.Assert(t, strings.Contains(page.URL(), "/parties/new"), "expected to be on /parties/new page, got %s", page.URL())

				helpers.FillInField(t, helpers.FormField{Label: "Party Name", Value: testCase.partyName}, page)

				helpers.Ok(t, page.Locator("button:has-text('Create Party')").Click(), "failed to click create party button on party create page")

				helpers.Assert(t, partyPathRegex.MatchString(page.URL()), "expected to be on party show page, got %s", page.URL())

				asserter := playwright.NewPlaywrightAssertions()
				helpers.Ok(t, asserter.Locator(page.GetByRole("heading", playwright.PageGetByRoleOptions{Name: testCase.partyName})).ToBeVisible(), "expected to see party name on party show page, could not find it")

				flashMsg := page.GetByText("Party successfully created!")
				helpers.Assert(t, flashMsg != nil, "expected success message, got nil")
			})
		}
	}
}

func testPartyPageShowsActivity(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		_, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{
			NumMembers: 1, NumMovies: 2, NumWatchedMovies: 1, CurrentAccount: account, CurrentUserOwns: true,
		})
		helpers.LoginAs(t, page, account)

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID))
		helpers.Ok(t, err, "could not goto party page")

		asserter := playwright.NewPlaywrightAssertions()
		helpers.Ok(t, asserter.Locator(page.Locator(".mwf-avatar-stack .mwf-avatar")).ToHaveText([]string{"RL", "BT"}), "expected the initials of both members")

		helpers.Ok(t, asserter.Locator(page.GetByText("1 watched")).ToBeVisible(), "expected the number of watched movies")

		activity := page.Locator("#recent-activity li")
		helpers.Ok(t, asserter.Locator(activity).ToHaveCount(5), "expected 5 events")
		for _, text := range []string{
			"Buddy TheElf created the party",
			"Random LastName joined the party",
			"Random LastName added Movie 0",
			"Buddy TheElf added Movie 1",
			"The party watched Movie 0",
		} {
			helpers.Ok(t, asserter.Locator(activity.Filter(playwright.LocatorFilterOptions{HasText: text})).ToHaveCount(1), "expected event %q", text)
		}
	}
}
