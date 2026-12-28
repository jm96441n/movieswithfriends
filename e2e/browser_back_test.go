package e2e_test

import (
	"context"
	"regexp"
	"strings"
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

	logIn := func(t *testing.T, page playwright.Page) {
		t.Helper()
		helpers.Setup(ctx, t, connPool, page)
		account := helpers.SeedAccountWithProfile(ctx, t, connPool, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		helpers.LoginAs(t, page, account)
	}
	logOut := func(t *testing.T, page playwright.Page) {
		t.Helper()
		helpers.Ok(t, page.Locator("#user-nav-dropdown-btn").Click(), "could not open the user menu")
		helpers.Ok(t, page.Locator("button:has-text('Sign Out')").Click(), "could not sign out")
		helpers.Ok(t, asserter.Page(page).ToHaveURL(regexp.MustCompile(`/login$`)), "expected the login page")
	}
	expectName := func(t *testing.T, page playwright.Page) {
		t.Helper()
		helpers.Ok(t, asserter.Locator(page.Locator("body")).ToContainText("Buddy"), "expected the name of the user")
	}
	expectNoName := func(t *testing.T, page playwright.Page) {
		t.Helper()
		helpers.Ok(t, asserter.Locator(page.Locator("body")).Not().ToContainText("Buddy"), "expected no name of the user")
	}

	// savedPages returns the copies of pages that htmx keeps, or nothing if it has none.
	savedPages := func(t *testing.T, page playwright.Page) string {
		t.Helper()
		saved, err := page.Evaluate(`() => localStorage.getItem("htmx-history-cache") ?? ""`)
		helpers.Ok(t, err, "could not read the history of htmx")
		return saved.(string)
	}

	// These cover the HTTP cache only, because playwright turns off the cache that keeps whole pages in memory (bfcache).
	// The search page works without a login, but shows the name of a logged in user.
	for path, wantPath := range map[string]string{"/profile": "/login", "/parties/": "/login", "/movies": "/movies"} {
		t.Run("to "+path+" after logging out", func(t *testing.T) {
			page := newPage(t)
			logIn(t, page)
			_, err := page.Goto(baseURL + path)
			helpers.Ok(t, err, "could not go to %s", path)
			expectName(t, page)
			logOut(t, page)

			_, err = page.GoBack(backOptions)
			helpers.Ok(t, err, "could not go back")
			helpers.Ok(t, asserter.Page(page).ToHaveURL(baseURL+wantPath), "expected to be on %s", wantPath)
			expectNoName(t, page)
		})
	}

	// Going back between searches does not load the page again: htmx restores the copy that it saved, if it still has one.
	t.Run("to an earlier search after logging out", func(t *testing.T) {
		page := newPage(t)
		logIn(t, page)
		_, err := page.Goto(baseURL + "/movies")
		helpers.Ok(t, err, "could not go to the search page")
		search(t, page, "matrix")
		search(t, page, "heat")
		logOut(t, page)

		_, err = page.GoBack(backOptions)
		helpers.Ok(t, err, "could not go back to the last search")
		expectSearchPage(t, page, "heat")
		expectNoName(t, page)

		_, err = page.GoBack()
		helpers.Ok(t, err, "could not go back to the first search")
		expectSearchPage(t, page, "matrix")
		expectNoName(t, page)
	})

	// The other tab still shows a page of the user, which htmx saves when it goes back.
	t.Run("to an earlier search after logging out in another tab", func(t *testing.T) {
		page := newPage(t)
		logIn(t, page)
		_, err := page.Goto(baseURL + "/movies")
		helpers.Ok(t, err, "could not go to the search page")
		search(t, page, "matrix")
		search(t, page, "heat")

		otherTab, err := page.Context().NewPage()
		helpers.Ok(t, err, "could not open another tab")
		_, err = otherTab.Goto(baseURL + "/profile")
		helpers.Ok(t, err, "could not go to the profile")
		logOut(t, otherTab)

		_, err = page.GoBack()
		helpers.Ok(t, err, "could not go back")
		expectSearchPage(t, page, "matrix")
		expectNoName(t, page)
		helpers.Equals(t, "", savedPages(t, page))

		_, err = page.GoForward()
		helpers.Ok(t, err, "could not go forward")
		expectSearchPage(t, page, "heat")
		expectNoName(t, page)
	})

	t.Run("to a rejected form while logged in", func(t *testing.T) {
		page := newPage(t)
		logIn(t, page)
		_, err := page.Goto(baseURL + "/parties/new")
		helpers.Ok(t, err, "could not go to the new party form")
		helpers.FillInField(t, helpers.FormField{Label: "Party Name", Value: "Elves"}, page)
		helpers.Ok(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Create Party"}).Click(), "could not create the party")
		helpers.Ok(t, asserter.Page(page).ToHaveURL(regexp.MustCompile(`/parties/\d+$`)), "expected the party page")
		partyPath := strings.TrimPrefix(page.URL(), baseURL)

		for _, form := range []struct{ path, field, button string }{
			{"/parties/new", "Party Name", "Create Party"},
			{partyPath + "/edit", "Party Name", "Save Changes"},
			{"/profile/edit", "First Name", "Save Changes"},
		} {
			_, err := page.Goto(baseURL + form.path)
			helpers.Ok(t, err, "could not go to %s", form.path)
			helpers.FillInField(t, helpers.FormField{Label: form.field, Value: ""}, page)
			helpers.Ok(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: form.button}).Click(), "could not submit the form")
			helpers.Ok(t, asserter.Locator(page.Locator("main .is-invalid").First()).ToBeVisible(), "expected the form with an error")
			helpers.Ok(t, asserter.Page(page).ToHaveURL(baseURL+form.path), "expected the address of the form")

			_, err = page.Goto(baseURL + "/movies")
			helpers.Ok(t, err, "could not leave the form")
			_, err = page.GoBack(backOptions)
			helpers.Ok(t, err, "could not go back to the form")
			helpers.Ok(t, asserter.Page(page).ToHaveURL(baseURL+form.path), "expected to be back on the form")
			helpers.Ok(t, asserter.Locator(page.GetByRole("button", playwright.PageGetByRoleOptions{Name: form.button})).ToBeVisible(), "expected the form")
		}
	})

	t.Run("to a search while logged in", func(t *testing.T) {
		page := newPage(t)
		logIn(t, page)
		_, err := page.Goto(baseURL + "/movies")
		helpers.Ok(t, err, "could not go to the search page")
		search(t, page, "matrix")
		search(t, page, "heat")

		_, err = page.Goto(baseURL + "/profile")
		helpers.Ok(t, err, "could not leave the search page")
		helpers.Assert(t, strings.Contains(savedPages(t, page), "search=matrix"), "expected htmx to keep its copies while logged in")
		_, err = page.GoBack(backOptions)
		helpers.Ok(t, err, "could not go back to the last search")
		expectSearchPage(t, page, "heat")
		expectName(t, page)

		_, err = page.GoBack()
		helpers.Ok(t, err, "could not go back to the first search")
		// Not expectSearchPage: the copy that htmx saved does not have the term in the search box.
		helpers.Ok(t, asserter.Page(page).ToHaveURL(regexp.MustCompile(`/movies\?search=matrix$`)), "expected to be back on the first search")
		helpers.Ok(t, asserter.Locator(page.Locator("#search-results")).ToContainText("Matrix"), "expected the results of the first search")
		expectName(t, page)
	})
}
