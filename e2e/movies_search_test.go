package e2e_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/e2e/internal/helpers"
	"github.com/mxschmitt/playwright-go"
)

func TestMovieSearch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	connPool, page, port := helpers.SetupSuite(ctx, t)

	tests := map[string]func(*testing.T){
		"testSearchSuccessfulSearchFromSearchPage":                 testSearchSuccessfulSearchFromSearchPage(ctx, connPool, page, port),
		"testSearchSuccessfulSearchAndAddMovieToPartyWhenLoggedIn": testSearchSuccessfulSearchAndAddMovieToPartyWhenLoggedIn(ctx, connPool, page, port),
		"testSearchErrorGoesAwayWithNextSearch":                    testSearchErrorGoesAwayWithNextSearch(ctx, connPool, page, port),
		"testAddMovieToPartiesShowsErrors":                         testAddMovieToPartiesShowsErrors(ctx, connPool, page, port),
	}

	for name, testFn := range tests {
		t.Run(name, testFn)
	}
}

func testSearchSuccessfulSearchFromSearchPage(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s", appPort))
		helpers.Ok(t, err, "could not go to the index page")

		err = page.Locator("#nav-search").Click()
		helpers.Ok(t, err, "could not click search button")

		curURL := page.URL()
		helpers.Assert(t, strings.Contains(curURL, "/movies"), "expected to be on movie search page, got %s", curURL)

		helpers.FillInField(t, helpers.FormField{Label: "Search", Value: "The Matrix"}, page)
		page.Keyboard().Press("Enter")
		asserter := playwright.NewPlaywrightAssertions()

		matrixOne := page.Locator("#the-matrix").First()
		matrixTwo := page.Locator("#the-matrix-reloaded").First()
		matrixThree := page.Locator("#the-matrix-revolutions").First()

		helpers.Ok(t, asserter.Locator(matrixOne).ToBeVisible(), "Matrix One Card is not visible")
		helpers.Ok(t, asserter.Locator(matrixTwo).ToBeVisible(), "Matrix Reloaded Card is not visible")
		helpers.Ok(t, asserter.Locator(matrixThree).ToBeVisible(), "Matrix Revolutions Card is not visible")

		cases := map[string]playwright.Locator{
			"The Matrix":             matrixOne,
			"The Matrix Reloaded":    matrixTwo,
			"The Matrix Revolutions": matrixThree,
		}
		for title, locator := range cases {
			err = locator.Locator("text='Details'").Click()
			helpers.Ok(t, err, "could not click Details button for '%s'", title)

			curURL = page.URL()
			helpers.Assert(t, strings.Contains(curURL, "/movies/"), "expected to be on movie detail page, got %s", curURL)

			helpers.Ok(t, asserter.Locator(page.Locator("#title")).ToHaveText(title), "'%s' title is not on page", title)

			page.GoBack()

			helpers.Ok(t, asserter.Locator(matrixOne).ToBeVisible(), "Matrix One Card is not visible")
			helpers.Ok(t, asserter.Locator(matrixTwo).ToBeVisible(), "Matrix Reloaded Card is not visible")
			helpers.Ok(t, asserter.Locator(matrixThree).ToBeVisible(), "Matrix Revolutions Card is not visible")

			curURL = page.URL()
			helpers.Assert(t, strings.Contains(curURL, "/movies"), "expected to be on movie search page, got %s", curURL)
		}
	}
}

// The next search is sent some time after typing, so the last one can fail in between.
func testSearchErrorGoesAwayWithNextSearch(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/movies", appPort))
		helpers.Ok(t, err, "could not go to the search page")

		search := page.GetByLabel("Search", playwright.PageGetByLabelOptions{Exact: playwright.Bool(true)})
		// The usual delay can end before a slow machine has shown the error message.
		_, err = search.Evaluate(`(input) => {
			input.setAttribute('hx-trigger', 'input changed delay:3s')
			htmx.process(input)
		}`, nil)
		helpers.Ok(t, err, "could not lengthen the delay")

		requests := make(chan playwright.Route, 10)
		helpers.Ok(t, page.Route("**/movies?**", func(route playwright.Route) { requests <- route }), "could not hold requests")
		t.Cleanup(func() { _ = page.Unroute("**/movies?**") })
		typeLetter := func() {
			t.Helper()
			helpers.Ok(t, search.PressSequentially("a"), "could not type")
		}
		nextRequest := func() playwright.Route {
			t.Helper()
			select {
			case route := <-requests:
				return route
			case <-time.After(10 * time.Second):
				t.Fatal("expected a search request")
				return nil
			}
		}

		asserter := playwright.NewPlaywrightAssertions()
		typeLetter()
		first := nextRequest()
		typeLetter()
		helpers.Ok(t, first.Fulfill(playwright.RouteFulfillOptions{Status: playwright.Int(500)}), "could not fail the first search")
		helpers.Ok(t, asserter.Locator(page.GetByRole("alert")).ToHaveCount(1), "expected an error message")
		helpers.Ok(t, nextRequest().Fulfill(playwright.RouteFulfillOptions{Body: "Results"}), "could not answer the second search")
		helpers.Ok(t, asserter.Locator(page.Locator("#search-results")).ToHaveText("Results"), "expected the results of the second search")
		helpers.Ok(t, asserter.Locator(page.GetByRole("alert")).ToHaveCount(0), "expected no error message")
	}
}

func testSearchSuccessfulSearchAndAddMovieToPartyWhenLoggedIn(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		currentAccount := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		partyCfg := helpers.PartyConfig{
			NumMembers:       2,
			NumMovies:        8,
			NumWatchedMovies: 7,
			MovieRuntime:     125,
			CurrentAccount:   currentAccount,
		}
		partyName, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, partyCfg)
		currentAccount.CurrentPartyID = partyID

		helpers.LoginAs(t, page, currentAccount)

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s", appPort))
		helpers.Ok(t, err, "could not go to the index page")

		err = page.Locator("#nav-search").Click()
		helpers.Ok(t, err, "could not click search button")

		curURL := page.URL()
		helpers.Assert(t, strings.Contains(curURL, "/movies"), "expected to be on movie search page, got %s", curURL)

		helpers.FillInField(t, helpers.FormField{Label: "Search", Value: "The Matrix"}, page)
		page.Keyboard().Press("Enter")
		asserter := playwright.NewPlaywrightAssertions()

		matrixOne := page.Locator("#the-matrix").First()
		matrixTwo := page.Locator("#the-matrix-reloaded").First()
		matrixThree := page.Locator("#the-matrix-revolutions").First()

		helpers.Ok(t, asserter.Locator(matrixOne).ToBeVisible(), "Matrix One Card is not visible")
		helpers.Ok(t, asserter.Locator(matrixTwo).ToBeVisible(), "Matrix Reloaded Card is not visible")
		helpers.Ok(t, asserter.Locator(matrixThree).ToBeVisible(), "Matrix Revolutions Card is not visible")

		cases := map[string]playwright.Locator{
			"The Matrix":             matrixOne,
			"The Matrix Reloaded":    matrixTwo,
			"The Matrix Revolutions": matrixThree,
		}

		// Each click on Add to Party replaces the dialog, which keeps its name.
		dialog := page.GetByRole("dialog", playwright.PageGetByRoleOptions{Name: "Add to Party", Exact: playwright.Bool(true)})
		for _, movie := range []playwright.Locator{matrixOne, matrixOne, matrixTwo} {
			helpers.Ok(t, movie.Locator("button:has-text('Add to Party')").Click(), "could not open the dialog")
			// Bootstrap ignores the close button until the dialog has finished opening, which is when it has the focus.
			helpers.Ok(t, asserter.Locator(dialog).ToBeFocused(), "expected the focus in a dialog with a name")
			helpers.Ok(t, asserter.Locator(page.Locator("[id=addToPartiesModalTitle]")).ToHaveCount(1), "expected a single dialog title")
			helpers.Ok(t, dialog.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Close", Exact: playwright.Bool(true)}).Click(), "could not close the dialog")
			helpers.Ok(t, asserter.Locator(page.Locator("#addToPartiesModal")).ToBeHidden(), "expected the dialog to close")
		}

		unwatchedCount := partyCfg.NumMovies - partyCfg.NumWatchedMovies
		for title, locator := range cases {
			err = locator.Locator("button:has-text('Add to Party')").Click()
			helpers.Ok(t, err, "could not click Add to Party button for '%s'", title)

			modal := page.Locator("#addToPartiesModal")
			err = modal.Locator(fmt.Sprintf("label:has-text('%s') input[type=checkbox]", partyName)).Check()
			helpers.Ok(t, err, "could not select '%s' in the add to party modal", partyName)

			helpers.Ok(t, modal.Locator("button:has-text('Done')").Click(), "could not submit the add to party modal")
			helpers.Ok(t, asserter.Locator(modal).ToBeHidden(), "add to party modal did not close after adding '%s'", title)
			unwatchedCount += 1

			page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID))

			unwatchedMovies := page.Locator(".unwatched-movie")
			helpers.Ok(t, asserter.Locator(unwatchedMovies).ToHaveCount(unwatchedCount), "expected %d unwatched movies", unwatchedCount)

			page.GoBack()

			helpers.Ok(t, asserter.Locator(matrixOne).ToBeVisible(), "Matrix One Card is not visible")
			helpers.Ok(t, asserter.Locator(matrixTwo).ToBeVisible(), "Matrix Reloaded Card is not visible")
			helpers.Ok(t, asserter.Locator(matrixThree).ToBeVisible(), "Matrix Revolutions Card is not visible")

			curURL = page.URL()
			helpers.Assert(t, strings.Contains(curURL, "/movies"), "expected to be on movie search page, got %s", curURL)
		}
	}
}

func testAddMovieToPartiesShowsErrors(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		cfg := helpers.PartyConfig{CurrentAccount: account, CurrentUserOwns: true}
		firstName, firstID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, cfg)
		secondName, secondID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, cfg)
		otherName, _ := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, cfg)
		movieID := helpers.SeedMovie(ctx, t, testConn, "Heat", 170)
		_, err := testConn.Exec(ctx, `UPDATE movies SET release_date = '1995-12-15', trailer_url = '', genres = '{}'`)
		helpers.Ok(t, err, "failed to complete the movie")
		helpers.LoginAs(t, page, account)
		_, err = page.Goto(fmt.Sprintf("http://localhost:%s/movies/%d", appPort, movieID))
		helpers.Ok(t, err, "could not goto movie page")

		asserter := playwright.NewPlaywrightAssertions()
		addToParty := page.Locator("button:has-text('Add to Party')")
		modal := page.Locator("#addToPartiesModal")
		done := modal.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Done"})
		party := func(name string) playwright.Locator {
			return modal.Locator(fmt.Sprintf("label:has-text('%s') input[type=checkbox]", name))
		}
		failure := page.GetByText("Something went wrong, please try again.")
		expectOneErrorInDialog := func() {
			t.Helper()
			helpers.Ok(t, asserter.Locator(modal.GetByRole("alert")).ToHaveText("Something went wrong, please try again."), "expected an error in the dialog")
			helpers.Ok(t, asserter.Locator(failure).ToHaveCount(1), "expected a single error")
			helpers.Ok(t, asserter.Locator(failure).ToBeInViewport(), "expected the error to be in view")
			helpers.Ok(t, asserter.Locator(modal).ToBeVisible(), "expected the dialog to stay open")
			helpers.Ok(t, asserter.Locator(party(firstName)).ToBeChecked(), "expected the first party to stay ticked")
			helpers.Ok(t, asserter.Locator(party(secondName)).ToBeChecked(), "expected the second party to stay ticked")
			helpers.Ok(t, asserter.Locator(party(otherName)).Not().ToBeChecked(), "expected the other party to stay unticked")
		}

		helpers.Ok(t, addToParty.Click(), "could not open the dialog")
		helpers.Ok(t, party(firstName).Check(), "could not tick the first party")
		helpers.Ok(t, party(secondName).Check(), "could not tick the second party")

		// The server cannot save the movie.
		_, err = testConn.Exec(ctx, `ALTER TABLE party_movies RENAME TO party_movies_gone`)
		helpers.Ok(t, err, "failed to break the database")
		clickErr := done.Click()
		failureErr := asserter.Locator(failure).ToBeVisible()
		_, err = testConn.Exec(ctx, `ALTER TABLE party_movies_gone RENAME TO party_movies`)
		helpers.Ok(t, err, "failed to repair the database")
		helpers.Ok(t, clickErr, "could not click Done")
		helpers.Ok(t, failureErr, "expected an error message")
		expectOneErrorInDialog()

		// No response arrives, after the earlier error was closed.
		helpers.Ok(t, modal.GetByRole("alert").GetByRole("button").Click(), "could not close the error")
		helpers.Ok(t, asserter.Locator(failure).ToHaveCount(0), "expected the error to be closed")
		helpers.Ok(t, page.Route("**/party_movies", func(route playwright.Route) { _ = route.Abort() }), "could not block requests")
		helpers.Ok(t, done.Click(), "could not click Done")
		expectOneErrorInDialog()
		helpers.Ok(t, page.Unroute("**/party_movies"), "could not unblock requests")

		helpers.Ok(t, done.Click(), "could not click Done")
		helpers.Ok(t, asserter.Locator(modal).ToBeHidden(), "expected the dialog to close")
		helpers.Ok(t, asserter.Locator(failure).ToHaveCount(0), "expected the error to be gone")
		var idParties []int
		err = testConn.QueryRow(ctx, `SELECT array_agg(id_party ORDER BY id_party) FROM party_movies WHERE id_movie = $1`, movieID).Scan(&idParties)
		helpers.Ok(t, err, "failed to get the parties with the movie")
		helpers.Equals(t, []int{firstID, secondID}, idParties)

		// A failure to open the dialog again is shown on the page, not in the closed dialog.
		helpers.Ok(t, page.Route("**/modal?*", func(route playwright.Route) { _ = route.Abort() }), "could not block requests")
		helpers.Ok(t, addToParty.Click(), "could not click Add to Party")
		helpers.Ok(t, asserter.Locator(failure).ToBeInViewport(), "expected an error on the page")
		helpers.Ok(t, page.Unroute("**/modal?*"), "could not unblock requests")
	}
}
