package e2e_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/e2e/internal/helpers"
	"github.com/mxschmitt/playwright-go"
)

func TestNavOnPhones(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	connPool, page, port := helpers.SetupSuite(ctx, t)
	url := fmt.Sprintf("http://localhost:%s", port)

	tests := map[string]func(t *testing.T){
		"testNotificationsOpen":       testNotificationsOpenOnPhones(ctx, connPool, page, url),
		"testUserMenuAndSignOut":      testUserMenuAndSignOutOnPhones(ctx, connPool, page, url),
		"testLoggedOutUsersCanSignIn": testLoggedOutUsersCanSignInOnPhones(ctx, connPool, page, url),
		"testPageHeadersStack":        testPageHeadersStackOnPhones(ctx, connPool, page, url),
	}

	for name, testFn := range tests {
		t.Run(name, testFn)
	}
}

var phoneWidths = []int{320, 360, 390}

func testNotificationsOpenOnPhones(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, url string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := seedLongNamedAccount(ctx, t, testConn, "@santa.com")
		helpers.LoginAs(t, page, account)

		// Set from the playwright goroutine
		var countRequests atomic.Int32
		page.OnRequest(func(r playwright.Request) {
			if strings.HasSuffix(r.URL(), "/notifications/count") {
				countRequests.Add(1)
			}
		})

		asserter := playwright.NewPlaywrightAssertions()
		bell := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Notifications"})
		badge := page.Locator("#notification-badge")
		list := page.Locator("#notifications-list")

		for _, width := range phoneWidths {
			// More than fit on the screen, each with a word that is wider than the screen
			_, err := testConn.Exec(ctx, `INSERT INTO notifications (id_profile, message) SELECT $1, 'notification for ' || $2::int || ' ' || repeat('Unbreakable', 10) FROM generate_series(1, 10)`, account.ProfileID, width)
			helpers.Ok(t, err, "failed to seed notifications")

			helpers.Ok(t, page.SetViewportSize(width, 740), "could not resize page")
			countRequests.Store(0)
			_, err = page.Goto(url + "/parties")
			helpers.Ok(t, err, "could not goto parties page")

			helpers.Ok(t, asserter.Locator(badge).ToHaveText("10"), "expected the unread count on the bell")
			expectTopBarFits(t, page, 3)

			helpers.Ok(t, bell.Click(), "could not click the bell")
			helpers.Ok(t, asserter.Locator(list).ToContainText(fmt.Sprintf("notification for %d", width)), "expected the notifications to be listed")
			helpers.Ok(t, asserter.Locator(list).ToBeVisible(), "expected the notifications to be visible")
			expectMenuUsable(t, page)
			helpers.Ok(t, asserter.Locator(badge).ToBeEmpty(), "expected the unread count to be cleared")
			helpers.Assert(t, countRequests.Load() == 1, "expected the unread count to be requested once, got %d", countRequests.Load())

			// Other fonts are wider than the brand font, which may be blocked or slow to load
			_, err = page.AddStyleTag(playwright.PageAddStyleTagOptions{Content: playwright.String(".navbar-brand { font-family: monospace !important }")})
			helpers.Ok(t, err, "could not change the brand font")
			expectTopBarFits(t, page, 3)
			expectMenuUsable(t, page)
		}
	}
}

func TestNotificationMenu(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	connPool, page, port := helpers.SetupSuite(ctx, t)
	url := fmt.Sprintf("http://localhost:%s", port)

	tests := map[string]func(t *testing.T){
		"testLoadingAndErrorText":     testNotificationsLoadingAndErrorText(ctx, connPool, page, url),
		"testOneRequestPerOpening":    testNotificationsOneRequestPerOpening(ctx, connPool, page, url),
		"testReopenedWhileLoading":    testNotificationsReopenedWhileLoading(ctx, connPool, page, url),
		"testNoAnswer":                testNotificationsNoAnswer(ctx, connPool, page, url),
		"testAfterBrowserBack":        testNotificationsAfterBrowserBack(ctx, connPool, page, url),
		"testLongListScrollsWithKeys": testNotificationsScrollWithKeys(ctx, connPool, page, url),
		"testTopBarOnDesktop":         testTopBarOnDesktop(ctx, connPool, page, url),
		"testFocusRingInsideMenuRows": testFocusRingInsideMenuRows(ctx, connPool, page, url),
	}

	for name, testFn := range tests {
		t.Run(name, testFn)
	}
}

// openPageWithNotifications logs in as a user with the given number of unread notifications and opens a page.
func openPageWithNotifications(ctx context.Context, t *testing.T, testConn *pgxpool.Pool, page playwright.Page, url string, count int) {
	t.Helper()
	helpers.Setup(ctx, t, testConn, page)
	account := seedLongNamedAccount(ctx, t, testConn, "@santa.com")
	_, err := testConn.Exec(ctx, `INSERT INTO notifications (id_profile, message) SELECT $1, 'notification ' || n FROM generate_series(1, $2::int) n`, account.ProfileID, count)
	helpers.Ok(t, err, "failed to seed notifications")
	helpers.LoginAs(t, page, account)
	_, err = page.Goto(url + "/parties")
	helpers.Ok(t, err, "could not goto parties page")
	helpers.Ok(t, playwright.NewPlaywrightAssertions().Locator(page.Locator("#notification-badge")).ToHaveText(fmt.Sprint(count)), "expected the unread count on the bell")
}

// holdNotifications makes requests for the list wait until the test answers them.
func holdNotifications(t *testing.T, page playwright.Page) (next func() playwright.Route) {
	t.Helper()
	requests := make(chan playwright.Route, 10)
	helpers.Ok(t, page.Route("**/notifications", func(route playwright.Route) { requests <- route }), "could not hold requests")
	t.Cleanup(func() { _ = page.Unroute("**/notifications") })
	return func() playwright.Route {
		t.Helper()
		select {
		case route := <-requests:
			return route
		case <-time.After(10 * time.Second):
			t.Fatal("expected a request for the notifications")
			return nil
		}
	}
}

func testNotificationsLoadingAndErrorText(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, url string) func(*testing.T) {
	return func(t *testing.T) {
		openPageWithNotifications(ctx, t, testConn, page, url, 1)
		nextRequest := holdNotifications(t, page)

		asserter := playwright.NewPlaywrightAssertions()
		bell := page.Locator("#notification-bell-btn")
		list := page.Locator("#notifications-list")
		serverError := func(route playwright.Route) error {
			return route.Fulfill(playwright.RouteFulfillOptions{Status: playwright.Int(500)})
		}
		networkError := func(route playwright.Route) error { return route.Abort() }

		// Fails before and after a success, and works again after each failure
		for _, fail := range []func(playwright.Route) error{serverError, networkError} {
			helpers.Ok(t, bell.Click(), "could not open the menu")
			request := nextRequest()
			helpers.Ok(t, asserter.Locator(list).ToHaveText("Loading..."), "expected the loading text")
			helpers.Ok(t, fail(request), "could not fail the request")
			helpers.Ok(t, asserter.Locator(list.GetByRole("alert")).ToHaveText("Could not load notifications. Close this menu and open it to try again."), "expected the error text")
			helpers.Ok(t, asserter.Locator(page.Locator("#htmx-error")).ToHaveCount(0), "expected only one error message")
			helpers.Ok(t, bell.Click(), "could not close the menu")
			helpers.Ok(t, asserter.Locator(list).ToBeHidden(), "expected the menu to be closed")

			helpers.Ok(t, bell.Click(), "could not open the menu")
			request = nextRequest()
			helpers.Ok(t, asserter.Locator(list).ToHaveText("Loading..."), "expected the loading text")
			helpers.Ok(t, request.Continue(), "could not continue the request")
			helpers.Ok(t, asserter.Locator(list).ToContainText("notification 1"), "expected the notification")
			helpers.Ok(t, asserter.Locator(page.Locator("#notification-badge")).ToBeEmpty(), "expected the unread count to be cleared")
			helpers.Ok(t, bell.Click(), "could not close the menu")
		}
	}
}

func testNotificationsOneRequestPerOpening(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, url string) func(*testing.T) {
	return func(t *testing.T) {
		openPageWithNotifications(ctx, t, testConn, page, url, 1)

		// Set from the playwright goroutine
		var requests atomic.Int32
		page.OnRequest(func(r playwright.Request) {
			if strings.HasSuffix(r.URL(), "/notifications") {
				requests.Add(1)
			}
		})

		asserter := playwright.NewPlaywrightAssertions()
		bell := page.Locator("#notification-bell-btn")
		list := page.Locator("#notifications-list")
		press := func(key string) func() error {
			return func() error { return bell.Press(key) }
		}
		click := func() error { return bell.Click() }

		for i, way := range []struct{ open, close func() error }{
			{click, click},
			{press("Enter"), press("Enter")},
			{press("Space"), press("Space")},
			{press("ArrowDown"), press("Escape")},
			{click, func() error { return page.Locator("h1").Click() }},
		} {
			_, err := page.ExpectResponse("**/notifications", way.open)
			helpers.Ok(t, err, "expected a request when opening the menu, way %d", i)
			helpers.Ok(t, asserter.Locator(list).ToContainText("notification 1"), "expected the notification")
			helpers.Ok(t, asserter.Locator(list).ToBeVisible(), "expected the menu to be open")

			helpers.Ok(t, way.close(), "could not close the menu, way %d", i)
			helpers.Ok(t, asserter.Locator(list).ToBeHidden(), "expected the menu to be closed")
			// Long enough for a request that should not be sent
			page.WaitForTimeout(200)
			helpers.Assert(t, requests.Load() == int32(i+1), "expected %d requests after closing the menu, got %d", i+1, requests.Load())
		}
	}
}

func testNotificationsReopenedWhileLoading(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, url string) func(*testing.T) {
	return func(t *testing.T) {
		openPageWithNotifications(ctx, t, testConn, page, url, 1)
		nextRequest := holdNotifications(t, page)

		// Set from the playwright goroutine
		var requests atomic.Int32
		page.OnRequest(func(r playwright.Request) {
			if strings.HasSuffix(r.URL(), "/notifications") {
				requests.Add(1)
			}
		})

		asserter := playwright.NewPlaywrightAssertions()
		bell := page.Locator("#notification-bell-btn")
		list := page.Locator("#notifications-list")

		helpers.Ok(t, bell.Click(), "could not open the menu")
		first := nextRequest()
		helpers.Ok(t, bell.Click(), "could not close the menu")
		helpers.Ok(t, asserter.Locator(list).ToBeHidden(), "expected the menu to be closed")
		helpers.Ok(t, bell.Click(), "could not reopen the menu")
		helpers.Ok(t, asserter.Locator(list).ToHaveText("Loading..."), "expected the loading text")

		// The answer that is on its way is used, instead of asking again
		helpers.Ok(t, first.Continue(), "could not continue the request")
		helpers.Ok(t, asserter.Locator(list).ToContainText("notification 1"), "expected the notification")
		helpers.Ok(t, asserter.Locator(list).ToBeVisible(), "expected the menu to be open")
		// Long enough for a request that should not be sent
		page.WaitForTimeout(200)
		helpers.Assert(t, requests.Load() == 1, "expected one request, got %d", requests.Load())
	}
}

func testNotificationsNoAnswer(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, url string) func(*testing.T) {
	return func(t *testing.T) {
		openPageWithNotifications(ctx, t, testConn, page, url, 1)
		nextRequest := holdNotifications(t, page)

		asserter := playwright.NewPlaywrightAssertions()
		bell := page.Locator("#notification-bell-btn")
		list := page.Locator("#notifications-list")

		// The page's own time limit, but shorter
		limit, err := bell.GetAttribute("hx-request")
		helpers.Ok(t, err, "could not get the time limit")
		setLimit := `(bell, limit) => bell.setAttribute('hx-request', limit)`
		_, err = bell.Evaluate(setLimit, strings.Replace(limit, "15000", "500", 1))
		helpers.Ok(t, err, "could not shorten the time limit")

		helpers.Ok(t, bell.Click(), "could not open the menu")
		nextRequest()
		helpers.Ok(t, asserter.Locator(list.GetByRole("alert")).ToContainText("Could not load notifications."), "expected the error text")
		helpers.Ok(t, asserter.Locator(page.Locator("#htmx-error")).ToHaveCount(0), "expected only one error message")

		_, err = bell.Evaluate(setLimit, limit)
		helpers.Ok(t, err, "could not restore the time limit")
		helpers.Ok(t, bell.Click(), "could not close the menu")
		helpers.Ok(t, bell.Click(), "could not reopen the menu")
		helpers.Ok(t, nextRequest().Continue(), "could not continue the request")
		helpers.Ok(t, asserter.Locator(list).ToContainText("notification 1"), "expected the notification")
	}
}

// htmx replaces the whole page, including the menu, when it goes back to an earlier search.
func testNotificationsAfterBrowserBack(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, url string) func(*testing.T) {
	return func(t *testing.T) {
		openPageWithNotifications(ctx, t, testConn, page, url, 1)
		asserter := playwright.NewPlaywrightAssertions()
		_, err := page.Goto(url + "/movies")
		helpers.Ok(t, err, "could not goto the search page")
		_, err = page.Evaluate(`() => { document.querySelector('nav').original = true }`)
		helpers.Ok(t, err, "could not mark the menu")
		// The results do not matter here, so do not wait for TMDB
		helpers.Ok(t, page.Route("**/movies?search=*", func(route playwright.Route) {
			_ = route.Fulfill(playwright.RouteFulfillOptions{ContentType: playwright.String("text/html"), Body: "<p>No results</p>"})
		}), "could not answer searches")
		t.Cleanup(func() { _ = page.Unroute("**/movies?search=*") })
		for _, term := range []string{"matrix", "heat"} {
			helpers.FillInField(t, helpers.FormField{Label: "Search", Value: term}, page)
			helpers.Ok(t, asserter.Page(page).ToHaveURL(regexp.MustCompile(`/movies\?search=`+term+`$`)), "expected the search in the URL")
		}
		_, err = page.GoBack()
		helpers.Ok(t, err, "could not go back")
		_, err = page.WaitForFunction(`() => document.querySelector('nav') && !document.querySelector('nav').original`, nil)
		helpers.Ok(t, err, "expected htmx to replace the menu")

		nextRequest := holdNotifications(t, page)
		list := page.Locator("#notifications-list")
		helpers.Ok(t, page.Locator("#notification-bell-btn").Click(), "could not open the menu")
		request := nextRequest()
		helpers.Ok(t, asserter.Locator(list).ToHaveText("Loading..."), "expected the loading text")
		helpers.Ok(t, request.Fulfill(playwright.RouteFulfillOptions{Status: playwright.Int(500)}), "could not fail the request")
		helpers.Ok(t, asserter.Locator(list.GetByRole("alert")).ToContainText("Could not load notifications."), "expected the error text")
	}
}

func testNotificationsScrollWithKeys(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, url string) func(*testing.T) {
	return func(t *testing.T) {
		openPageWithNotifications(ctx, t, testConn, page, url, 10)
		size := *page.ViewportSize() // A copy, because resizing changes the original
		helpers.Ok(t, page.SetViewportSize(1280, 400), "could not resize page")
		t.Cleanup(func() { _ = page.SetViewportSize(size.Width, size.Height) })

		asserter := playwright.NewPlaywrightAssertions()
		bell := page.Locator("#notification-bell-btn")
		list := page.GetByRole("list", playwright.PageGetByRoleOptions{Name: "Notifications"})
		press := func(key string) {
			t.Helper()
			helpers.Ok(t, page.Keyboard().Press(key), "could not press %s", key)
		}
		// Also waits for the scrolling to stop, because a key pressed while it is still moving can be lost
		waitForScroll := func(condition string) {
			t.Helper()
			_, err := page.WaitForFunction(`() => {
				const list = document.getElementById('notifications-list')
				if (list.lastTop !== list.scrollTop) {
					list.lastTop = list.scrollTop
					list.stoppedAt = performance.now()
				}
				return performance.now() - list.stoppedAt > 200 && `+condition+`
			}`, nil, playwright.PageWaitForFunctionOptions{Timeout: playwright.Float(5000)})
			helpers.Ok(t, err, "expected %s", condition)
		}

		helpers.Ok(t, bell.Press("Enter"), "could not open the menu")
		helpers.Ok(t, asserter.Locator(page.Locator("#notifications-list")).ToContainText("notification 10"), "expected the notifications")
		press("Tab")
		helpers.Ok(t, asserter.Locator(page.Locator("#notifications-list")).ToBeFocused(), "expected the list to be focused")
		press("ArrowDown")
		waitForScroll("list.scrollTop > 0")
		press("ArrowUp")
		waitForScroll("list.scrollTop === 0")
		press("End")
		waitForScroll("list.scrollTop + list.clientHeight >= list.scrollHeight - 1")
		helpers.Ok(t, asserter.Locator(list).ToBeFocused(), "expected the list to have a name and tabindex")
		helpers.Ok(t, asserter.Locator(list).ToHaveAttribute("tabindex", "0"), "expected the list to be focusable in every browser")

		press("Escape")
		helpers.Ok(t, asserter.Locator(page.Locator("#notifications-list")).ToBeHidden(), "expected the menu to be closed")
		helpers.Ok(t, asserter.Locator(bell).ToBeFocused(), "expected the bell to be focused")
	}
}

func testTopBarOnDesktop(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, url string) func(*testing.T) {
	return func(t *testing.T) {
		openPageWithNotifications(ctx, t, testConn, page, url, 10)
		size := *page.ViewportSize() // A copy, because resizing changes the original
		t.Cleanup(func() { _ = page.SetViewportSize(size.Width, size.Height) })

		// The first is the narrowest width with the desktop layout
		for _, width := range []int{992, 1280} {
			helpers.Ok(t, page.SetViewportSize(width, 740), "could not resize page")
			expectDesktopTopBar(t, page, width)
		}
	}
}

// The menus clip what is outside them, so a focus ring around a row would be cut off.
func testFocusRingInsideMenuRows(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, url string) func(*testing.T) {
	return func(t *testing.T) {
		openPageWithNotifications(ctx, t, testConn, page, url, 1)
		asserter := playwright.NewPlaywrightAssertions()
		menu := page.Locator("#user-dropdown .dropdown-menu")

		helpers.Ok(t, page.Locator("#user-nav-dropdown-btn").Press("Enter"), "could not open the user menu")
		helpers.Ok(t, asserter.Locator(menu).ToBeVisible(), "expected the user menu to be open")
		for _, name := range []string{"Profile", "Sign Out"} {
			helpers.Ok(t, page.Keyboard().Press("ArrowDown"), "could not press ArrowDown")
			row := menu.Locator(".dropdown-item", playwright.LocatorLocatorOptions{HasText: name})
			helpers.Ok(t, asserter.Locator(row).ToBeFocused(), "expected %q to be focused", name)
			for property, value := range map[string]string{"outline-style": "solid", "outline-width": "2px", "outline-offset": "-2px"} {
				helpers.Ok(t, asserter.Locator(row).ToHaveCSS(property, value), "expected the focus ring of %q to have %s %s", name, property, value)
			}
		}
	}
}

func testPageHeadersStackOnPhones(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, url string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		helpers.LoginAs(t, page, seedLongNamedAccount(ctx, t, testConn, "@santa.com"))

		for path, action := range map[string]string{"/parties": "Create New Party", "/profile": "Edit Profile"} {
			_, err := page.Goto(url + path)
			helpers.Ok(t, err, "could not goto %s", path)

			for _, width := range phoneWidths {
				helpers.Ok(t, page.SetViewportSize(width, 740), "could not resize page")

				title, err := page.Locator("h1").BoundingBox()
				helpers.Ok(t, err, "could not measure the title of %s", path)
				subtitle, err := page.Locator("h1 + p").BoundingBox()
				helpers.Ok(t, err, "could not measure the subtitle of %s", path)
				button, err := page.GetByRole("link", playwright.PageGetByRoleOptions{Name: action}).BoundingBox()
				helpers.Ok(t, err, "could not measure %q", action)

				helpers.Assert(t, button.Y >= subtitle.Y+subtitle.Height, "expected %q below the title and subtitle at %dpx", action, width)
				helpers.Assert(t, title.X+title.Width <= float64(width), "expected the title of %s to fit at %dpx", path, width)
			}
		}
	}
}

func testUserMenuAndSignOutOnPhones(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, url string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		asserter := playwright.NewPlaywrightAssertions()

		for _, width := range phoneWidths {
			account := seedLongNamedAccount(ctx, t, testConn, fmt.Sprintf("%d@santa.com", width))
			helpers.LoginAs(t, page, account)
			helpers.Ok(t, page.SetViewportSize(width, 740), "could not resize page")
			_, err := page.Goto(url + "/parties")
			helpers.Ok(t, err, "could not goto parties page")

			helpers.Ok(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "User menu"}).Click(), "could not open the user menu")
			helpers.Ok(t, asserter.Locator(page.Locator("#user-dropdown")).ToContainText(account.Email), "expected the email in the user menu")
			expectMenuUsable(t, page)

			helpers.Ok(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Sign Out"}).Click(), "could not click Sign Out")
			helpers.Ok(t, asserter.Page(page).ToHaveURL(regexp.MustCompile(`/login$`)), "expected to be on login page")
			helpers.InfoFlashMessageShouldBe(t, page, asserter, "Successfully logged out.")
		}
	}
}

func testLoggedOutUsersCanSignInOnPhones(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, url string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		asserter := playwright.NewPlaywrightAssertions()

		for _, width := range phoneWidths {
			helpers.Ok(t, page.SetViewportSize(width, 740), "could not resize page")

			for link, path := range map[string]string{"Sign In": "/login", "Sign Up": "/signup"} {
				_, err := page.Goto(url)
				helpers.Ok(t, err, "could not goto index page")
				expectTopBarFits(t, page, 2)

				helpers.Ok(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "User menu"}).Click(), "could not open the user menu")
				expectMenuUsable(t, page)
				helpers.Ok(t, page.Locator("#user-dropdown").GetByText(link).Click(), "could not click %s", link)
				helpers.Ok(t, asserter.Page(page).ToHaveURL(regexp.MustCompile(path+"$")), "expected to be on %s", path)
			}
		}
	}
}

func seedLongNamedAccount(ctx context.Context, t *testing.T, testConn *pgxpool.Pool, emailSuffix string) helpers.TestAccountInfo {
	t.Helper()
	return helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{
		Email:     strings.Repeat("buddy", 16) + emailSuffix,
		Password:  "anotherpassword",
		FirstName: strings.Repeat("Buddy", 12),
		LastName:  strings.Repeat("Elf", 20),
	})
}

// expectTopBarFits checks that the page does not scroll sideways, and that the top bar has the given number of
// buttons, all on one line and large enough to tap.
func expectTopBarFits(t *testing.T, page playwright.Page, buttons int) {
	t.Helper()
	got, err := page.Evaluate(`(buttons) => {
		const problems = []
		if (document.documentElement.scrollWidth > window.innerWidth) problems.push('page scrolls sideways')
		const brand = document.querySelector('.navbar-brand').getBoundingClientRect()
		const found = [...document.querySelectorAll('nav.sticky-top button[id]')].filter((b) => b.checkVisibility())
		if (found.length !== buttons) problems.push('found ' + found.length + ' buttons')
		for (const button of found) {
			const box = button.getBoundingClientRect()
			if (box.width < 44 || box.height < 44) problems.push(button.id + ' is ' + box.width + 'x' + box.height)
			if (box.left < brand.right || box.right > window.innerWidth) problems.push(button.id + ' does not fit')
			if (box.top >= brand.bottom) problems.push(button.id + ' wrapped')
		}
		return problems.join(', ')
	}`, buttons)
	helpers.Ok(t, err, "could not measure the top bar")
	helpers.Assert(t, got == "", "top bar: %v", got)
}

// expectMenuUsable checks that the open menu is between the screen edges and above the bottom navigation, and that
// its content is not cut off sideways and its links and buttons are large enough to tap.
func expectMenuUsable(t *testing.T, page playwright.Page) {
	t.Helper()
	got, err := page.Evaluate(`() => {
		const menu = document.querySelector('.dropdown-menu.show')
		const box = menu.getBoundingClientRect()
		const bottom = document.querySelector('.navbar.fixed-bottom').getBoundingClientRect().top
		const fits = box.left >= 0 && box.top >= 0 && box.right <= window.innerWidth && box.bottom <= bottom
		if (!fits || menu.scrollWidth > menu.clientWidth) return 'menu is not fully on screen: ' + JSON.stringify(box)
		const small = [...menu.querySelectorAll('.dropdown-item')].filter((item) => item.getBoundingClientRect().height < 44)
		return small.map((item) => item.textContent.trim() + ' is too small to tap').join(', ')
	}`)
	helpers.Ok(t, err, "could not measure the menu")
	helpers.Assert(t, got == "", "open menu: %v", got)
}

// expectDesktopTopBar checks that the page does not scroll sideways, and that the brand, page links, bell, user menu and
// theme toggle are on one line, in that order. Unlike on phones, the buttons may be smaller than 44px.
func expectDesktopTopBar(t *testing.T, page playwright.Page, width int) {
	t.Helper()
	got, err := page.Evaluate(`() => {
		const problems = []
		if (document.documentElement.scrollWidth > window.innerWidth) problems.push('page scrolls sideways')
		const nav = document.querySelector('nav.sticky-top')
		const line = nav.querySelector('.navbar-brand').getBoundingClientRect()
		const links = [...nav.querySelectorAll('#navbarContent .nav-link')]
		if (links.length === 0) problems.push('found no page links')
		const buttons = ['#notification-bell-btn', '#user-nav-dropdown-btn', '#theme-toggle']
		let end = line.right
		for (const item of [...links, ...buttons]) {
			const element = typeof item === 'string' ? nav.querySelector(item) : item
			const name = typeof item === 'string' ? item : item.textContent.trim()
			if (!element?.checkVisibility({ visibilityProperty: true, opacityProperty: true })) {
				problems.push(name + ' is missing or hidden')
				continue
			}
			const box = element.getBoundingClientRect()
			const offset = (box.top + box.bottom - line.top - line.bottom) / 2
			if (Math.abs(offset) > 4) problems.push(name + ' is ' + offset + 'px off the line of the brand')
			if (box.left < end) problems.push(name + ' is not to the right of the item before it')
			end = box.right
		}
		if (end > window.innerWidth) problems.push('the last button does not fit')
		return problems.join(', ')
	}`)
	helpers.Ok(t, err, "could not measure the top bar")
	helpers.Assert(t, got == "", "top bar at %dpx: %v", width, got)
}
