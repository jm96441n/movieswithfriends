package e2e_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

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
