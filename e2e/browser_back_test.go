package e2e_test

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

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

	// The browser shows its stored copy of the page, which still has the message.
	t.Run("to a failed login", func(t *testing.T) {
		page := newPage(t)
		_, err := page.Goto(baseURL + "/login")
		helpers.Ok(t, err, "could not go to the login page")
		helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "nobody@santa.com"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "WRONG"}, page)
		helpers.Ok(t, page.Locator("button:has-text('Sign In')").Click(), "could not click Sign In button")
		message := page.Locator(".alert-danger")
		helpers.Ok(t, asserter.Locator(message).ToBeFocused(), "expected the message to be focused")

		_, err = page.Goto(baseURL + "/signup")
		helpers.Ok(t, err, "could not leave the login page")
		_, err = page.GoBack(backOptions)
		helpers.Ok(t, err, "could not go back")
		helpers.Ok(t, asserter.Locator(message).ToBeVisible(), "expected the old message")
		helpers.ExpectNoFocus(t, page)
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
		expectSearchPage(t, page, "matrix")
		helpers.Ok(t, asserter.Locator(page.Locator("#search-results")).ToContainText("Matrix"), "expected the results of the first search")
		expectName(t, page)
	})

	t.Run("between searches that htmx has saved", func(t *testing.T) {
		page := newPage(t)
		logIn(t, page)
		// Going back uses the saved copies, so only typing sends a request
		requests := make(chan string, 10)
		helpers.Ok(t, page.Route("**/movies?search=*", func(route playwright.Route) {
			_, term, _ := strings.Cut(route.Request().URL(), "search=")
			requests <- term
			_ = route.Fulfill(playwright.RouteFulfillOptions{ContentType: playwright.String("text/html"), Body: "Results for " + term + "."})
		}), "could not answer the searches")
		results := asserter.Locator(page.Locator("#search-results"))
		box := page.GetByLabel("Search", playwright.PageGetByLabelOptions{Exact: playwright.Bool(true)})
		expectSearch := func(term string) {
			t.Helper()
			expectSearchPage(t, page, term)
			helpers.Ok(t, results.ToHaveText("Results for "+term+"."), "expected the results of the search")
		}
		goBack := func() {
			t.Helper()
			_, err := page.GoBack()
			helpers.Ok(t, err, "could not go back")
		}
		goForward := func() {
			t.Helper()
			_, err := page.GoForward()
			helpers.Ok(t, err, "could not go forward")
		}

		_, err := page.Goto(baseURL + "/movies")
		helpers.Ok(t, err, "could not go to the search page")
		search(t, page, "matrix")
		search(t, page, "heat")
		// The user has started to type the next search, which htmx has not sent
		_, err = box.Evaluate(`(input) => { input.value = 'unsent' }`, nil)
		helpers.Ok(t, err, "could not edit the search")

		goBack()
		expectSearch("matrix")
		goBack()
		helpers.Ok(t, asserter.Page(page).ToHaveURL(baseURL+"/movies"), "expected the page without a search")
		helpers.Ok(t, asserter.Locator(box).ToHaveValue(""), "expected an empty search box")
		helpers.Ok(t, results.Not().ToContainText("Results for"), "expected no results")
		goForward()
		expectSearch("matrix")
		goForward()
		expectSearch("heat")
		goBack()
		expectSearch("matrix")
		// Longer than the delay of the search box
		page.WaitForTimeout(1000)
		helpers.Equals(t, 2, len(requests))

		// htmx only searches when the text differs from the last one that it knows
		search(t, page, "heat")
		expectSearch("heat")
		goBack()
		expectSearch("matrix")
		search(t, page, "")
		expectSearch("")
		helpers.Equals(t, 4, len(requests))
	})

	// A search can be running, waiting for the one before it, or waiting for the delay of the search box.
	for name, saved := range map[string]bool{"that htmx has saved": true, "that htmx no longer remembers": false} {
		t.Run("during a search, to a page "+name, func(t *testing.T) {
			page := newPage(t)
			logIn(t, page)
			held := make(chan playwright.Route, 10)
			hold := func(route playwright.Route) { held <- route }
			next := func() playwright.Route {
				t.Helper()
				select {
				case route := <-held:
					return route
				case <-time.After(10 * time.Second):
					t.Fatal("expected a request")
					return nil
				}
			}
			helpers.Ok(t, page.Route("**/movies?search=*", func(route playwright.Route) {
				_, term, _ := strings.Cut(route.Request().URL(), "search=")
				if term != "matrix" && term != "heat" {
					hold(route)
					return
				}
				_ = route.Fulfill(playwright.RouteFulfillOptions{ContentType: playwright.String("text/html"), Body: "Results for " + term + "."})
			}), "could not answer the searches")
			results := asserter.Locator(page.Locator("#search-results"))
			box := page.GetByLabel("Search", playwright.PageGetByLabelOptions{Exact: playwright.Bool(true)})
			// Longer than the delay of the search box
			waitForDelay := func() { page.WaitForTimeout(1000) }
			expectFirstPage := func() {
				t.Helper()
				helpers.Ok(t, asserter.Page(page).ToHaveURL(baseURL+"/movies"), "expected the page without a search")
				helpers.Ok(t, asserter.Locator(box).ToHaveValue(""), "expected an empty search box")
				helpers.Ok(t, results.Not().ToContainText("Results for"), "expected no results")
				helpers.Ok(t, asserter.Locator(page.Locator("#htmx-error, .htmx-request")).ToHaveCount(0), "expected no error and no running request")
			}
			// goBack goes back to the first page. With saved false, beforeRestore runs before htmx gets that page.
			goBack := func(back func() error, beforeRestore func()) {
				t.Helper()
				if saved {
					helpers.Ok(t, back(), "could not go back")
					expectFirstPage()
					beforeRestore()
					return
				}
				_, err := page.Evaluate(`() => localStorage.removeItem("htmx-history-cache")`)
				helpers.Ok(t, err, "could not clear the history of htmx")
				helpers.Ok(t, page.Route("**/movies", hold), "could not hold the page")
				helpers.Ok(t, back(), "could not go back")
				restore := next()
				helpers.Equals(t, baseURL+"/movies", restore.Request().URL())
				beforeRestore()
				helpers.Ok(t, asserter.Page(page).ToHaveURL(baseURL+"/movies"), "expected the URL to stay the same")
				helpers.Ok(t, restore.Continue(), "could not load the page")
				helpers.Ok(t, page.Unroute("**/movies"), "could not stop holding the page")
			}
			goForward := func() {
				t.Helper()
				_, err := page.GoForward()
				helpers.Ok(t, err, "could not go forward")
				expectSearchPage(t, page, "matrix")
				helpers.Ok(t, results.ToHaveText("Results for matrix."), "expected the results of the search")
			}

			_, err := page.Goto(baseURL + "/movies")
			helpers.Ok(t, err, "could not go to the search page")
			search(t, page, "matrix")

			helpers.Ok(t, box.Fill("running"), "could not type a search")
			running := next()
			helpers.Ok(t, box.Fill("queued"), "could not type another search")
			waitForDelay()
			goBack(func() error { _, err := page.GoBack(); return err }, func() {
				// Fails if the browser has given up the request
				_ = running.Fulfill(playwright.RouteFulfillOptions{ContentType: playwright.String("text/html"), Body: "Results for running."})
				waitForDelay()
			})
			expectFirstPage()
			goForward()

			goBack(func() error {
				_, err := box.Evaluate(`(input) => {
					input.value = 'delayed'
					input.dispatchEvent(new Event('input', { bubbles: true }))
					history.back()
				}`, nil)
				return err
			}, waitForDelay)
			expectFirstPage()
			goForward()
			helpers.Equals(t, 0, len(held))

			search(t, page, "heat")
			helpers.Ok(t, results.ToHaveText("Results for heat."), "expected the results of the new search")
		})
	}

	// The page that was requested first must not replace the one that the user has moved on to.
	for name, saved := range map[string]bool{"that htmx has saved": true, "that htmx no longer remembers": false} {
		t.Run("while htmx requests another page, to a page "+name, func(t *testing.T) {
			page := newPage(t)
			logIn(t, page)
			held := make(chan playwright.Route, 10)
			nextRestore := func(path string) playwright.Route {
				t.Helper()
				select {
				case route := <-held:
					helpers.Equals(t, baseURL+path, route.Request().URL())
					return route
				case <-time.After(10 * time.Second):
					t.Fatalf("expected htmx to request %s", path)
					return nil
				}
			}
			fulfill := func(route playwright.Route) error {
				_, term, _ := strings.Cut(route.Request().URL(), "search=")
				return route.Fulfill(playwright.RouteFulfillOptions{ContentType: playwright.String("text/html"), Body: "Results for " + term + "."})
			}
			helpers.Ok(t, page.Route(regexp.MustCompile(`/movies(\?search=.*)?$`), func(route playwright.Route) {
				switch {
				case route.Request().Headers()["hx-history-restore-request"] == "true":
					held <- route
				case strings.Contains(route.Request().URL(), "search="):
					_ = fulfill(route)
				default:
					_ = route.Continue()
				}
			}), "could not hold the pages")
			// waitForEnd waits until htmx has shown the requested page, or the request was cancelled.
			waitForEnd := func(path string) {
				t.Helper()
				_, err := page.WaitForFunction(`(path) => window.endedRestores.includes(path)`, path)
				helpers.Ok(t, err, "expected the request of %s to end", path)
			}
			results := asserter.Locator(page.Locator("#search-results"))

			_, err := page.Goto(baseURL + "/movies")
			helpers.Ok(t, err, "could not go to the search page")
			_, err = page.Evaluate(`() => {
				window.endedRestores = []
				document.body.addEventListener('htmx:historyCacheMiss', ({ detail: { path, xhr } }) =>
					xhr.addEventListener('loadend', () => window.endedRestores.push(path)))
			}`)
			helpers.Ok(t, err, "could not watch the requests")
			search(t, page, "matrix")
			search(t, page, "heat")
			_, err = page.Evaluate(`() => localStorage.removeItem("htmx-history-cache")`)
			helpers.Ok(t, err, "could not clear the history of htmx")

			_, err = page.GoBack()
			helpers.Ok(t, err, "could not go back")
			first := nextRestore("/movies?search=matrix")
			if saved {
				// htmx has saved this page when the user left it
				_, err = page.GoForward()
				helpers.Ok(t, err, "could not go forward")
			} else {
				_, err = page.GoBack()
				helpers.Ok(t, err, "could not go back again")
				second := nextRestore("/movies")
				// The end of the first request must not allow searches while the second is running
				helpers.FillInField(t, helpers.FormField{Label: "Search", Value: "blocked"}, page)
				// Longer than the delay of the search box
				page.WaitForTimeout(1000)
				helpers.Ok(t, second.Continue(), "could not load the second page")
				waitForEnd("/movies")
			}
			// Fails if the browser has given up the request
			_ = fulfill(first)
			waitForEnd("/movies?search=matrix")

			if saved {
				expectSearchPage(t, page, "heat")
				helpers.Ok(t, results.ToHaveText("Results for heat."), "expected the results of the search")
			} else {
				helpers.Ok(t, asserter.Page(page).ToHaveURL(baseURL+"/movies"), "expected the page without a search")
				helpers.Ok(t, asserter.Locator(page.GetByLabel("Search", playwright.PageGetByLabelOptions{Exact: playwright.Bool(true)})).ToHaveValue(""), "expected an empty search box")
				helpers.Ok(t, results.Not().ToContainText("Results for"), "expected no results")
			}
			helpers.Ok(t, asserter.Locator(page.Locator("#htmx-error")).ToHaveCount(0), "expected no error")
			helpers.Equals(t, 0, len(held))

			search(t, page, "alien")
			helpers.Ok(t, results.ToHaveText("Results for alien."), "expected the results of the new search")
		})
	}

	// htmx keeps the old page when it cannot get the requested one, so the browser has to load the page.
	for name, fail := range map[string]func(playwright.Route) error{
		"answered with an error": func(route playwright.Route) error {
			return route.Fulfill(playwright.RouteFulfillOptions{Status: playwright.Int(500), Body: "Internal Server Error"})
		},
		"without a connection": func(route playwright.Route) error { return route.Abort() },
	} {
		for next, leave := range map[string]bool{"stays": false, "opens another page": true} {
			t.Run("to a page that htmx requests, "+name+", while the user "+next, func(t *testing.T) {
				page := newPage(t)
				restores := make(chan playwright.Route, 10)
				loads := make(chan string, 10)
				helpers.Ok(t, page.Route(regexp.MustCompile(`/movies(\?search=.*)?$`), func(route playwright.Route) {
					_, term, isSearch := strings.Cut(route.Request().URL(), "search=")
					switch {
					case route.Request().Headers()["hx-history-restore-request"] == "true":
						restores <- route
					case isSearch && term == "broken":
						_ = route.Abort()
					case isSearch:
						_ = route.Fulfill(playwright.RouteFulfillOptions{ContentType: playwright.String("text/html"), Body: "Results for " + term + "."})
					default:
						loads <- route.Request().URL()
						_ = route.Continue()
					}
				}), "could not answer the requests")
				logins := make(chan playwright.Route, 10)
				helpers.Ok(t, page.Route("**/login", func(route playwright.Route) { logins <- route }), "could not hold the login page")
				receive := func(routes <-chan playwright.Route) playwright.Route {
					t.Helper()
					select {
					case route := <-routes:
						return route
					case <-time.After(10 * time.Second):
						t.Fatal("expected a request")
						return nil
					}
				}

				_, err := page.Goto(baseURL + "/movies")
				helpers.Ok(t, err, "could not go to the search page")
				<-loads
				search(t, page, "matrix")
				helpers.FillInField(t, helpers.FormField{Label: "Search", Value: "broken"}, page)
				oldError := asserter.Locator(page.Locator("#htmx-error"))
				helpers.Ok(t, oldError.ToHaveCount(1), "expected an error for the search")
				_, err = page.Evaluate(`() => localStorage.removeItem("htmx-history-cache")`)
				helpers.Ok(t, err, "could not clear the history of htmx")
				_, err = page.GoBack()
				helpers.Ok(t, err, "could not go back")
				restore := receive(restores)

				if leave {
					_, err = page.Evaluate(`() => { location.href = '/login' }`)
					helpers.Ok(t, err, "could not leave the page")
					login := receive(logins)
					// Fails if the browser has given up the request
					_ = fail(restore)
					// A reload would cancel the login page
					page.WaitForTimeout(500)
					helpers.Ok(t, login.Continue(), "could not load the login page")
					helpers.Ok(t, asserter.Page(page).ToHaveURL(baseURL+"/login"), "expected the page that the user has opened")
					helpers.Equals(t, 0, len(loads))
					return
				}

				helpers.Ok(t, fail(restore), "could not fail the request")
				helpers.Ok(t, oldError.ToHaveCount(0), "expected a new page without the old error")
				helpers.Ok(t, page.WaitForLoadState(playwright.PageWaitForLoadStateOptions{State: playwright.LoadStateDomcontentloaded}), "could not wait for the scripts")
				helpers.Ok(t, asserter.Page(page).ToHaveURL(baseURL+"/movies"), "expected the page without a search")
				helpers.Ok(t, asserter.Locator(page.GetByLabel("Search", playwright.PageGetByLabelOptions{Exact: playwright.Bool(true)})).ToHaveValue(""), "expected an empty search box")
				results := asserter.Locator(page.Locator("#search-results"))
				helpers.Ok(t, results.Not().ToContainText("Results for"), "expected no results")

				search(t, page, "alien")
				helpers.Ok(t, results.ToHaveText("Results for alien."), "expected the results of the new search")
				helpers.Equals(t, 1, len(loads))
				helpers.Equals(t, 0, len(restores))
			})
		}
	}

	// The browser may keep the page that the user leaves in memory, still with the old content under the new URL.
	t.Run("to a page that the user left while htmx was requesting it", func(t *testing.T) {
		page := newPage(t)
		_, err := page.Goto(baseURL + "/movies")
		helpers.Ok(t, err, "could not go to the search page")
		search(t, page, "matrix")
		_, err = page.Evaluate(`() => localStorage.removeItem("htmx-history-cache")`)
		helpers.Ok(t, err, "could not clear the history of htmx")
		held := func(playwright.Route) {}
		helpers.Ok(t, page.Route(baseURL+"/movies", held), "could not hold the search page")
		helpers.Ok(t, page.Route("**/login", held), "could not hold the login page")
		_, err = page.ExpectRequest(baseURL+"/movies", func() error {
			_, err := page.GoBack()
			return err
		})
		helpers.Ok(t, err, "expected htmx to request the page")

		// The event stands in for coming back, because playwright turns off the cache that keeps whole pages in memory.
		reload, err := page.ExpectRequest(baseURL+"/movies", func() error {
			_, err := page.Evaluate(`() => {
				addEventListener('beforeunload', () => setTimeout(() => {
					dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }))
				}), { once: true })
				location.href = '/login'
			}`)
			return err
		})
		helpers.Ok(t, err, "expected the browser to load the page")
		helpers.Assert(t, reload.IsNavigationRequest(), "expected a page load")
	})

	// The copies that htmx saves can have open menus and dialogs, but Bootstrap does not know the restored elements.
	openSearches := func(t *testing.T) playwright.Page {
		t.Helper()
		page := newPage(t)
		logIn(t, page)
		// The results do not matter here, so do not ask TMDB
		for pattern, body := range map[string]string{
			"**/movies?search=*": `<button hx-get="/movies/1/modal" hx-target="#addToPartyModalContainer">Add to Party</button>`,
			"**/movies/1/modal":  `<form class="modal-body" hx-post="/party_movies" hx-swap="none"><button>Done</button></form>`,
		} {
			helpers.Ok(t, page.Route(pattern, func(route playwright.Route) {
				_ = route.Fulfill(playwright.RouteFulfillOptions{ContentType: playwright.String("text/html"), Body: body})
			}), "could not answer %s", pattern)
		}
		_, err := page.Goto(baseURL + "/movies")
		helpers.Ok(t, err, "could not go to the search page")
		search(t, page, "matrix")
		search(t, page, "heat")
		helpers.ExpectHtmxSettled(t, page)
		return page
	}
	goBack := func(t *testing.T, page playwright.Page) {
		t.Helper()
		_, err := page.GoBack()
		helpers.Ok(t, err, "could not go back")
		helpers.Ok(t, asserter.Page(page).ToHaveURL(regexp.MustCompile(`search=matrix$`)), "expected the first search")
	}
	goForward := func(t *testing.T, page playwright.Page) {
		t.Helper()
		_, err := page.GoForward()
		helpers.Ok(t, err, "could not go forward")
		helpers.Ok(t, asserter.Page(page).ToHaveURL(regexp.MustCompile(`search=heat$`)), "expected the second search")
	}

	for name, toggleSelector := range map[string]string{
		"notification": "#notification-bell-btn",
		"user":         "#user-nav-dropdown-btn",
		"parties":      "#navbarContent .dropdown-toggle",
	} {
		t.Run("with the "+name+" menu open", func(t *testing.T) {
			page := openSearches(t)
			toggle := page.Locator(toggleSelector)
			menu := page.Locator(toggleSelector + " + .dropdown-menu")
			expectOpen := func(open bool) {
				t.Helper()
				helpers.Ok(t, asserter.Locator(menu).ToBeVisible(playwright.LocatorAssertionsToBeVisibleOptions{Visible: playwright.Bool(open)}), "expected the menu to be open: %t", open)
				expanded := asserter.Locator(toggle)
				if !open {
					// The parties menu has no such attribute until it is opened
					expanded = expanded.Not()
				}
				helpers.Ok(t, expanded.ToHaveAttribute("aria-expanded", "true"), "expected the button to say that the menu is open: %t", open)
			}
			expectUsable := func() {
				t.Helper()
				expectOpen(false)
				for _, closeMenu := range []func() error{
					func() error { return page.Locator("h1").Click() },
					func() error { return page.Keyboard().Press("Escape") },
				} {
					helpers.Ok(t, toggle.Click(), "could not open the menu")
					expectOpen(true)
					if name == "notification" {
						helpers.Ok(t, asserter.Locator(menu).ToContainText("No notifications"), "expected the list to be loaded")
					}
					helpers.Ok(t, closeMenu(), "could not close the menu")
					expectOpen(false)
				}
			}

			if name == "notification" {
				nextRequest := holdNotifications(t, page)
				helpers.Ok(t, toggle.Click(), "could not open the menu")
				nextRequest()
				helpers.Ok(t, asserter.Locator(menu).ToHaveText("Loading..."), "expected the loading text")
				helpers.Ok(t, page.Unroute("**/notifications"), "could not stop holding requests")
			} else {
				helpers.Ok(t, toggle.Click(), "could not open the menu")
			}
			expectOpen(true)
			goBack(t, page)
			expectOpen(false)
			goForward(t, page)
			expectUsable()

			// htmx also saves the page when a search changes the URL, which must not disturb the user
			goBack(t, page)
			helpers.Ok(t, toggle.Click(), "could not open the menu")
			search(t, page, "heat")
			expectOpen(true)
			helpers.Ok(t, asserter.Locator(page.GetByLabel("Search", playwright.PageGetByLabelOptions{Exact: playwright.Bool(true)})).ToBeFocused(), "expected the search box to keep the focus")
			goBack(t, page)
			expectUsable()
		})
	}

	// htmx saves the page while <main> has the focus, and with it the attribute that makes this possible.
	t.Run("after closing an error", func(t *testing.T) {
		page := openSearches(t)
		helpers.Ok(t, page.Route("**/movies?search=*", func(route playwright.Route) { _ = route.Abort() }), "could not block the searches")
		helpers.FillInField(t, helpers.FormField{Label: "Search", Value: "alien"}, page)
		helpers.Ok(t, page.Locator("#htmx-error").GetByRole("button").Click(), "could not close the error")
		helpers.Ok(t, asserter.Locator(page.Locator("main")).ToBeFocused(), "expected the focus on the page")

		goBack(t, page)
		goForward(t, page)
		helpers.Ok(t, asserter.Locator(page.Locator("main[tabindex]")).ToHaveCount(0), "expected clicks not to focus the restored page")
	})

	t.Run("with the add-to-party dialog open", func(t *testing.T) {
		page := openSearches(t)
		dialog := page.Locator("#addToPartiesModal")
		open := func() {
			t.Helper()
			helpers.Ok(t, page.Locator("#search-results button").Click(), "could not click Add to Party")
			helpers.Ok(t, asserter.Locator(dialog).ToBeVisible(), "expected the dialog")
			// Bootstrap ignores the close button until the dialog has finished opening
			_, err := page.WaitForFunction(`() => getComputedStyle(document.getElementById('addToPartiesModal')).opacity === '1' &&
				document.getAnimations().length === 0`, nil)
			helpers.Ok(t, err, "expected the dialog to finish opening")
		}
		expectClosed := func() {
			t.Helper()
			helpers.Ok(t, asserter.Locator(dialog).ToBeHidden(), "expected the dialog to be closed")
			helpers.Ok(t, asserter.Locator(page.Locator(".modal-backdrop")).ToHaveCount(0), "expected no backdrop")
			got, err := page.Evaluate(`() => {
				const { classList, style } = document.body
				const moved = [...document.querySelectorAll('body, .sticky-top, .fixed-bottom')].filter((e) => e.style.paddingRight || e.style.marginRight)
				return [classList.contains('modal-open'), style.overflow, moved.length].join()
			}`)
			helpers.Ok(t, err, "could not read the state of the page")
			helpers.Equals(t, "false,,0", got)
		}
		expectUsable := func() {
			t.Helper()
			expectClosed()
			open()
			helpers.Ok(t, dialog.GetByLabel("Close").Click(), "could not close the dialog")
			expectClosed()
		}

		open()
		goBack(t, page)
		expectClosed()
		goForward(t, page)
		expectUsable()

		// A late answer to a search changes the URL while the dialog is open
		goBack(t, page)
		open()
		_, err := page.Evaluate(`() => {
			const input = document.querySelector('input[name=search]')
			input.value = 'heat'
			input.dispatchEvent(new Event('search'))
		}`)
		helpers.Ok(t, err, "could not search")
		helpers.Ok(t, asserter.Page(page).ToHaveURL(regexp.MustCompile(`search=heat$`)), "expected the second search")
		helpers.Ok(t, asserter.Locator(dialog).ToBeVisible(), "expected the dialog to stay open")
		helpers.Ok(t, dialog.GetByLabel("Close").Click(), "could not close the dialog")
		expectClosed()
		goBack(t, page)
		expectUsable()

		// Bootstrap shows the dialog when the backdrop has faded in. Going back before that must not show it on the restored page
		goForward(t, page)
		_, err = page.Evaluate(`() => {
			document.head.insertAdjacentHTML('beforeend', '<style id="slow">.modal-backdrop { transition-duration: 1s !important }</style>')
			window.dialogEvents = []
			for (const name of ['htmx:historyRestore', 'shown.bs.modal']) {
				document.body.addEventListener(name, () => window.dialogEvents.push(name), { once: true })
			}
			document.body.addEventListener('show.bs.modal', () => history.back(), { once: true })
		}`)
		helpers.Ok(t, err, "could not prepare going back")
		helpers.Ok(t, page.Locator("#search-results button").Click(), "could not click Add to Party")
		_, err = page.WaitForFunction(`() => window.dialogEvents.join() === 'htmx:historyRestore,shown.bs.modal'`, nil)
		helpers.Ok(t, err, "expected the page to be restored before Bootstrap has opened the dialog")
		helpers.Ok(t, asserter.Page(page).ToHaveURL(regexp.MustCompile(`search=matrix$`)), "expected the first search")
		_, err = page.Evaluate(`() => document.getElementById('slow').remove()`)
		helpers.Ok(t, err, "could not restore the speed of the backdrop")
		helpers.Ok(t, asserter.Locator(dialog).ToHaveCount(1), "expected only the dialog of the restored page")
		expectUsable()

		open()
		helpers.Ok(t, page.Route("**/party_movies", func(route playwright.Route) {
			_ = route.Fulfill(playwright.RouteFulfillOptions{Headers: map[string]string{"HX-Trigger": "MovieAddedToParties"}})
		}), "could not answer Done")
		_, err = page.ExpectRequest("**/party_movies", func() error {
			return dialog.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Done"}).Click()
		})
		helpers.Ok(t, err, "expected Done to send the form")
		expectClosed()
	})
}
