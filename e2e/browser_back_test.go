package e2e_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/mxschmitt/playwright-go"

	"github.com/jm96441n/movieswithfriends/e2e/internal/helpers"
)

// TestBrowserBack is not parallel: it cannot use the asset proxy of the other tests, which protects them from containers
// starting and stopping at the same time, because routing requests through playwright turns off the browser's cache.
func TestBrowserBack(t *testing.T) {
	ctx := context.Background()
	connPool, routedPage, port := helpers.SetupSuite(ctx, t)
	baseURL := "http://localhost:" + port
	movieID := helpers.SeedMovie(ctx, t, connPool, "Heat", 170)
	_, err := connPool.Exec(ctx, `UPDATE movies SET release_date = '1995-12-15', trailer_url = '', genres = '{}'`)
	helpers.Ok(t, err, "failed to complete the movie")

	asserter := playwright.NewPlaywrightAssertions()
	newPage := func(t *testing.T) playwright.Page {
		t.Helper()
		browserCtx, err := routedPage.Context().Browser().NewContext()
		helpers.Ok(t, err, "could not create browser context")
		t.Cleanup(func() { helpers.Ok(t, browserCtx.Close(), "could not close browser context") })
		page, err := browserCtx.NewPage()
		helpers.Ok(t, err, "could not create page")
		return page
	}
	// Not the load event, because the restored search page waits for posters from another host.
	backOptions := playwright.PageGoBackOptions{WaitUntil: playwright.WaitUntilStateDomcontentloaded}
	// search types the term, which makes htmx load the results and push their URL.
	search := func(t *testing.T, page playwright.Page, term string) {
		t.Helper()
		helpers.FillInField(t, helpers.FormField{Label: "Search", Value: term}, page)
		helpers.Ok(t, asserter.Page(page).ToHaveURL(regexp.MustCompile(`/movies\?search=`+term+`$`)), "expected the search in the URL")
	}
	expectSearchPage := func(t *testing.T, page playwright.Page, term string) {
		t.Helper()
		helpers.Ok(t, asserter.Page(page).ToHaveURL(regexp.MustCompile(`/movies\?search=`+term+`$`)), "expected to be back on the search")
		helpers.Ok(t, asserter.Locator(page.Locator("#nav-search")).ToHaveCount(1), "expected the navigation")
		helpers.Ok(t, asserter.Locator(page.GetByLabel("Search", playwright.PageGetByLabelOptions{Exact: playwright.Bool(true)})).ToHaveValue(term), "expected the search box with the term")
		helpers.Ok(t, asserter.Locator(page.Locator("#search-results")).ToHaveCount(1), "expected the results once")
	}

	t.Run("to a search from another page", func(t *testing.T) {
		page := newPage(t)
		_, err := page.Goto(baseURL + "/movies")
		helpers.Ok(t, err, "could not go to the search page")
		search(t, page, "matrix")

		_, err = page.Goto(baseURL + "/login")
		helpers.Ok(t, err, "could not leave the search page")
		_, err = page.GoBack(backOptions)
		helpers.Ok(t, err, "could not go back")
		expectSearchPage(t, page, "matrix")
	})

	// Guards htmx upgrades: this version does not send HX-Request when it restores a page, but others do.
	t.Run("to a search that htmx no longer remembers", func(t *testing.T) {
		page := newPage(t)
		_, err := page.Goto(baseURL + "/movies")
		helpers.Ok(t, err, "could not go to the search page")
		search(t, page, "matrix")
		search(t, page, "heat")

		_, err = page.Evaluate(`() => localStorage.removeItem("htmx-history-cache")`)
		helpers.Ok(t, err, "could not clear the history of htmx")
		request, err := page.ExpectRequest(regexp.MustCompile(`search=matrix$`), func() error {
			_, err := page.GoBack()
			return err
		})
		helpers.Ok(t, err, "expected htmx to request the page")
		restore, err := request.HeaderValue("HX-History-Restore-Request")
		helpers.Ok(t, err, "could not read the request header")
		helpers.Equals(t, "true", restore)
		expectSearchPage(t, page, "matrix")
	})

	t.Run("to a movie that htmx refreshed", func(t *testing.T) {
		page := newPage(t)
		movieURL := fmt.Sprintf("%s/movies/%d", baseURL, movieID)
		_, err := page.Goto(movieURL)
		helpers.Ok(t, err, "could not go to the movie page")
		_, err = page.ExpectResponse(movieURL, func() error {
			_, err := page.Evaluate(`() => htmx.trigger(document.body, "changeCurrentParty")`)
			return err
		})
		helpers.Ok(t, err, "expected htmx to refresh the movie")

		_, err = page.Goto(baseURL + "/login")
		helpers.Ok(t, err, "could not leave the movie page")
		_, err = page.GoBack(backOptions)
		helpers.Ok(t, err, "could not go back")
		helpers.Ok(t, asserter.Locator(page.Locator("#nav-search")).ToHaveCount(1), "expected the navigation once")
		helpers.Ok(t, asserter.Locator(page.Locator("#title")).ToHaveText("Heat"), "expected the movie once")
	})

	// htmx does not save these pages, so the browser restores them.
	for _, path := range []string{"/login", "/signup"} {
		t.Run("to "+path+" after showing the password", func(t *testing.T) {
			page := newPage(t)
			_, err := page.Goto(baseURL + path)
			helpers.Ok(t, err, "could not go to %s", path)
			helpers.Ok(t, helpers.ShowPasswordButton(page).Click(), "could not show the password")
			helpers.ExpectPasswordShown(t, page, true)

			_, err = page.Goto(baseURL + "/movies")
			helpers.Ok(t, err, "could not leave %s", path)
			_, err = page.GoBack(backOptions)
			helpers.Ok(t, err, "could not go back")

			// Browsers may keep the page as it was or load it again, but its parts have to agree either way.
			inputType, err := page.Locator("#password").GetAttribute("type")
			helpers.Ok(t, err, "could not read the type of the password field")
			shown := inputType == "text"
			helpers.ExpectPasswordShown(t, page, shown)
			helpers.Ok(t, helpers.ShowPasswordButton(page).Click(), "could not use the button after going back")
			helpers.ExpectPasswordShown(t, page, !shown)
		})
	}
}
