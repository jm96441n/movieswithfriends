package e2e_test

import (
	"context"
	"fmt"
	"html/template"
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
		"testAddToPartyDialogOpensAgain":                           testAddToPartyDialogOpensAgain(ctx, connPool, page, port),
		"testLongWordsFitOnPhonesInMovieSearch":                    testLongWordsFitOnPhonesInMovieSearch(ctx, connPool, page, port),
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

		// Each click on Add to Party loads the dialog's form again.
		dialog := page.GetByRole("dialog", playwright.PageGetByRoleOptions{Name: "Add to Party", Exact: playwright.Bool(true)})
		for _, movie := range []playwright.Locator{matrixOne, matrixOne, matrixTwo} {
			helpers.Ok(t, movie.Locator("button:has-text('Add to Party')").Click(), "could not open the dialog")
			// Bootstrap ignores the close button until the dialog has finished opening, which is when it has the focus.
			helpers.Ok(t, asserter.Locator(dialog).ToBeFocused(), "expected the focus in a dialog with a name")
			helpers.Ok(t, asserter.Locator(page.Locator("[id=addToPartiesModalTitle]")).ToHaveCount(1), "expected a single dialog title")
			helpers.Ok(t, dialog.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Close", Exact: playwright.Bool(true)}).Click(), "could not close the dialog")
			helpers.Ok(t, asserter.Locator(page.Locator("#addToPartiesModal")).ToBeHidden(), "expected the dialog to close")
		}

		// The dialog is for the movie that was clicked last, because the click cancels the earlier request.
		firstRequests := make(chan playwright.Route, 1)
		helpers.Ok(t, page.Route("**/modal?*", func(route playwright.Route) {
			select {
			case firstRequests <- route: // never answered
			default:
				_ = route.Continue()
			}
		}), "could not hold back the first request")
		_, err = page.Evaluate(`() => document.body.addEventListener('htmx:sendAbort', () => document.body.setAttribute('data-canceled', ''), { once: true })`)
		helpers.Ok(t, err, "could not listen for the canceled request")
		_, err = page.ExpectRequest("**/modal?*", func() error { return matrixOne.Locator("button:has-text('Add to Party')").Click() })
		helpers.Ok(t, err, "could not click Add to Party for the first movie")
		helpers.Ok(t, matrixTwo.Locator("button:has-text('Add to Party')").Click(), "could not click Add to Party for the second movie")
		helpers.Ok(t, asserter.Locator(page.Locator("body[data-canceled]")).ToHaveCount(1), "expected the second click to cancel the first request")
		helpers.Ok(t, asserter.Locator(dialog).ToBeFocused(), "expected the dialog to open")
		idMatrixTwo, err := matrixTwo.Locator("input[name=tmdb_id]").InputValue()
		helpers.Ok(t, err, "could not get the movie's ID")
		helpers.Ok(t, asserter.Locator(dialog.Locator("input[name=tmdb_id]")).ToHaveValue(idMatrixTwo), "expected the dialog of the second movie")
		helpers.Ok(t, asserter.Locator(page.Locator("#htmx-error")).ToHaveCount(0), "expected no error for the canceled request")
		helpers.Ok(t, page.Unroute("**/modal?*"), "could not unblock requests")
		helpers.Ok(t, dialog.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Close", Exact: playwright.Bool(true)}).Click(), "could not close the dialog")
		helpers.Ok(t, asserter.Locator(page.Locator("#addToPartiesModal")).ToBeHidden(), "expected the dialog to close")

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

		// The user still sees the button while the dialog fades out. htmx sends this event right after it has handled the
		// response, so the label is read then, however long the fade takes.
		_, err = done.Evaluate(`(button) => document.body.addEventListener('htmx:afterRequest', () => {
			document.body.setAttribute('data-label-after-response', button.textContent.trim())
		}, { once: true })`, nil)
		helpers.Ok(t, err, "could not listen for the response")
		// Enter in the form does the same as a click on Done.
		helpers.Ok(t, party(secondName).Press("Enter"), "could not press Enter")
		helpers.Ok(t, asserter.Locator(modal).ToBeHidden(), "expected the dialog to close")
		helpers.Ok(t, asserter.Locator(page.Locator("body")).ToHaveAttribute("data-label-after-response", "Done"), "expected the button to keep its label")
		helpers.Ok(t, asserter.Locator(failure).ToHaveCount(0), "expected the error to be gone")
		var idParties []int
		err = testConn.QueryRow(ctx, `SELECT array_agg(id_party ORDER BY id_party) FROM party_movies WHERE id_movie = $1`, movieID).Scan(&idParties)
		helpers.Ok(t, err, "failed to get the parties with the movie")
		helpers.Equals(t, []int{firstID, secondID}, idParties)

		// An error does not come back when the dialog is opened again.
		closeButton := modal.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Close", Exact: playwright.Bool(true)}).First()
		openDialog := func() {
			t.Helper()
			helpers.Ok(t, addToParty.Click(), "could not open the dialog")
			// Bootstrap ignores the close button until the dialog has finished opening, which is when it has the focus.
			helpers.Ok(t, asserter.Locator(modal).ToBeFocused(), "expected the dialog to open")
		}
		openDialog()
		helpers.Ok(t, page.Route("**/party_movies", func(route playwright.Route) { _ = route.Abort() }), "could not block requests")
		helpers.Ok(t, done.Click(), "could not click Done")
		helpers.Ok(t, asserter.Locator(modal.GetByRole("alert")).ToBeVisible(), "expected an error in the dialog")
		helpers.Ok(t, page.Unroute("**/party_movies"), "could not unblock requests")
		helpers.Ok(t, closeButton.Click(), "could not close the dialog")
		helpers.Ok(t, asserter.Locator(modal).ToBeHidden(), "expected the dialog to close")
		openDialog()
		helpers.Ok(t, asserter.Locator(failure).ToHaveCount(0), "expected no error in the reopened dialog")

		// A late error of an earlier form is shown on the page, not in the dialog that has been opened since.
		lateRequests := make(chan playwright.Route, 1)
		helpers.Ok(t, page.Route("**/party_movies", func(route playwright.Route) { lateRequests <- route }), "could not hold back the request")
		_, err = page.ExpectRequest("**/party_movies", func() error { return done.Click() })
		helpers.Ok(t, err, "could not click Done")
		helpers.Ok(t, closeButton.Click(), "could not close the dialog")
		helpers.Ok(t, asserter.Locator(modal).ToBeHidden(), "expected the dialog to close")
		openDialog()
		helpers.Ok(t, (<-lateRequests).Abort(), "could not fail the late request")
		helpers.Ok(t, asserter.Locator(failure).ToBeInViewport(), "expected an error on the page")
		helpers.Ok(t, asserter.Locator(modal.GetByRole("alert")).ToHaveCount(0), "expected no error in the reopened dialog")

		// Closing it leaves the focus in the open dialog.
		helpers.Ok(t, page.Locator("#htmx-error").GetByRole("button").Click(), "could not close the error")
		helpers.Ok(t, asserter.Locator(failure).ToHaveCount(0), "expected the error to be closed")
		helpers.Ok(t, asserter.Locator(modal).ToBeFocused(), "expected the focus on the dialog")
		helpers.Ok(t, page.Unroute("**/party_movies"), "could not unblock requests")
		helpers.Ok(t, closeButton.Click(), "could not close the dialog")
		helpers.Ok(t, asserter.Locator(modal).ToBeHidden(), "expected the dialog to close")

		// A failure to open the dialog again is shown on the page, not in the closed dialog.
		helpers.Ok(t, page.Route("**/modal?*", func(route playwright.Route) { _ = route.Abort() }), "could not block requests")
		helpers.Ok(t, addToParty.Click(), "could not click Add to Party")
		helpers.Ok(t, asserter.Locator(failure).ToBeInViewport(), "expected an error on the page")
		helpers.Ok(t, page.Unroute("**/modal?*"), "could not unblock requests")
	}
}

func testAddToPartyDialogOpensAgain(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		partyName, _ := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{CurrentAccount: account, CurrentUserOwns: true})
		movieID := helpers.SeedMovie(ctx, t, testConn, "Heat", 170)
		_, err := testConn.Exec(ctx, `UPDATE movies SET release_date = '1995-12-15', trailer_url = '', genres = '{}'`)
		helpers.Ok(t, err, "failed to complete the movie")
		helpers.LoginAs(t, page, account)
		t.Cleanup(func() {
			helpers.Ok(t, page.EmulateMedia(playwright.PageEmulateMediaOptions{ReducedMotion: playwright.ReducedMotionNoPreference}), "could not restore the motion setting")
		})

		asserter := playwright.NewPlaywrightAssertions()
		addToParty := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Add to Party", Exact: playwright.Bool(true)})
		dialog := page.GetByRole("dialog", playwright.PageGetByRoleOptions{Name: "Add to Party", Exact: playwright.Bool(true)})
		closeButton := dialog.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Close", Exact: playwright.Bool(true)})
		expectOpen := func(t *testing.T) {
			t.Helper()
			// Bootstrap moves the focus when the dialog has finished opening, and removes the class when it starts to close.
			helpers.Ok(t, asserter.Locator(page.Locator("#addToPartiesModal.show")).ToBeFocused(), "expected the dialog to open")
			helpers.Ok(t, asserter.Locator(dialog.GetByText(partyName)).ToBeVisible(), "expected the party in the dialog")
			helpers.Ok(t, asserter.Locator(page.Locator(".modal-backdrop")).ToHaveCount(1), "expected a single backdrop")
			helpers.Ok(t, asserter.Locator(page.Locator("body.modal-open")).ToHaveCount(1), "expected the page behind the dialog not to scroll")
		}
		closeDialog := func(t *testing.T) {
			t.Helper()
			helpers.Ok(t, closeButton.Click(), "could not close the dialog")
			helpers.Ok(t, asserter.Locator(addToParty).ToBeFocused(), "expected the focus on the button that opened the dialog")
			helpers.Ok(t, asserter.Locator(dialog).ToHaveCount(0), "expected the dialog to close")
			helpers.Ok(t, asserter.Locator(page.Locator(".modal-backdrop, body.modal-open, body[style*=overflow], body[style*=padding]")).ToHaveCount(0), "expected the page to be usable again")
		}
		// clickAfterResponse runs the script, which clicks Add to Party, and waits until the response is on the page.
		clickAfterResponse := func(t *testing.T, script string) {
			t.Helper()
			_, err := addToParty.Evaluate(`(button, script) => new Promise((resolve) => {
				document.body.addEventListener('htmx:afterSettle', resolve, { once: true })
				new Function('button', script)(button)
			})`, script)
			helpers.Ok(t, err, "could not click Add to Party")
		}

		for _, motion := range []*playwright.ReducedMotion{playwright.ReducedMotionNoPreference, playwright.ReducedMotionReduce} {
			t.Run(string(*motion), func(t *testing.T) {
				helpers.Ok(t, page.EmulateMedia(playwright.PageEmulateMediaOptions{ReducedMotion: motion}), "could not set the motion setting")
				_, err := page.Goto(fmt.Sprintf("http://localhost:%s/movies/%d", appPort, movieID))
				helpers.Ok(t, err, "could not goto movie page")

				for range 3 {
					helpers.Ok(t, addToParty.Click(), "could not click Add to Party")
					expectOpen(t)
					closeDialog(t)
				}

				// The second response arrives while the dialog is opening.
				clickAfterResponse(t, "button.click()")
				clickAfterResponse(t, "button.click()")
				expectOpen(t)

				// It arrives while the dialog is open.
				clickAfterResponse(t, "button.click()")
				expectOpen(t)

				// It arrives while the dialog is closing.
				clickAfterResponse(t, "document.querySelector('#addToPartiesModal .btn-close').click(); button.click()")
				expectOpen(t)
				closeDialog(t)
			})
		}
	}
}

// A title, a tagline and a search term can be one long word, which has to break instead of making the page wider.
func testLongWordsFitOnPhonesInMovieSearch(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		helpers.LoginAs(t, page, account)

		size := *page.ViewportSize() // A copy, because resizing changes the original
		t.Cleanup(func() { _ = page.SetViewportSize(size.Width, size.Height) })

		longWord := strings.Repeat("Koyaanisqatsi", 8)
		movie := func(title, tagline string) map[string]any {
			return map[string]any{"Title": title, "Tagline": tagline, "Rating": 7.853, "ReleaseDate": "1983-04-27", "Genres": "Documentary", "PosterURL": "", "TMDBID": 1}
		}
		results := page.Locator("#search-results")
		asserter := playwright.NewPlaywrightAssertions()
		// search shows the app's own markup for the given movies, without asking TMDB.
		search := func(term string, movies ...map[string]any) {
			t.Helper()
			body := renderSearchResults(t, map[string]any{"IsAuthenticated": true, "SearchValue": term, "SearchFailed": false, "Movies": movies})
			helpers.Ok(t, page.Route("**/movies?search=*", func(route playwright.Route) {
				_ = route.Fulfill(playwright.RouteFulfillOptions{ContentType: playwright.String("text/html"), Body: body})
			}), "could not answer the search")
			defer func() { helpers.Ok(t, page.Unroute("**/movies?search=*"), "could not stop answering searches") }()

			_, err := page.Goto(fmt.Sprintf("http://localhost:%s/movies", appPort))
			helpers.Ok(t, err, "could not go to the search page")
			helpers.FillInField(t, helpers.FormField{Label: "Search", Value: term}, page)
			helpers.Ok(t, asserter.Locator(results).ToContainText(longWord), "expected the results")
		}

		search("koyaanisqatsi", movie(longWord, "Life out of balance"), movie("Koyaanisqatsi", longWord))
		for _, width := range []int{320, 390} {
			helpers.Ok(t, page.SetViewportSize(width, 844), "could not resize page")
			expectContentInside(t, page, "#search-results .card", 2)

			long, err := results.Locator(".badge").First().BoundingBox()
			helpers.Ok(t, err, "could not measure the rating beside the long title")
			short, err := results.Locator(".badge").Last().BoundingBox()
			helpers.Ok(t, err, "could not measure the rating beside the short title")
			helpers.Assert(t, long.Width == short.Width && long.Height == short.Height, "expected ratings of the same size at %dpx, got %+v and %+v", width, *long, *short)

			title, err := results.Locator(".card-title").Last().BoundingBox()
			helpers.Ok(t, err, "could not measure the short title")
			helpers.Assert(t, title.Height < 30, "expected a word that fits to stay on one line at %dpx, the title is %vpx tall", width, title.Height)
		}

		search(longWord)
		for _, width := range []int{320, 390} {
			helpers.Ok(t, page.SetViewportSize(width, 844), "could not resize page")
			expectContentInside(t, page, "#search-results .mwf-empty", 1)
		}

		movieID := helpers.SeedMovie(ctx, t, testConn, longWord, 86)
		_, err := testConn.Exec(ctx, `UPDATE movies SET release_date = '1983-04-27', trailer_url = '', genres = '{}', tagline = $1, overview = $1`, longWord)
		helpers.Ok(t, err, "failed to complete the movie")
		_, err = page.Goto(fmt.Sprintf("http://localhost:%s/movies/%d", appPort, movieID))
		helpers.Ok(t, err, "could not go to the movie page")
		for _, width := range []int{320, 390} {
			helpers.Ok(t, page.SetViewportSize(width, 844), "could not resize page")
			expectContentInside(t, page, "#movie-header .container, .card", 3)
		}
	}
}

// renderSearchResults renders the app's template for search results. The functions only have to return plausible text.
func renderSearchResults(t *testing.T, data map[string]any) string {
	t.Helper()
	text := func(s string) string { return s }
	results, err := template.New("search_results.gohtml").Funcs(template.FuncMap{
		"sanitizeToID": strings.ToLower, "formatStringDate": text, "joinGenres": text,
	}).ParseFiles("../ui/html/pages/movies/partials/search_results.gohtml")
	helpers.Ok(t, err, "could not parse the search results template")
	var body strings.Builder
	helpers.Ok(t, results.ExecuteTemplate(&body, "search_results", data), "could not render the search results")
	return body.String()
}
