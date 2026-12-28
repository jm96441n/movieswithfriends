package e2e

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

func TestLogin(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool, page, port := helpers.SetupSuite(ctx, t)

	tests := map[string]func(t *testing.T){
		"testLoginShowPasswordButton":                     testLoginShowPasswordButton(ctx, connPool, page, port),
		"testLoginIsSuccessful":                           testLoginIsSuccessful(ctx, connPool, page, port),
		"testLoginFailsWhenUsernameOrPasswordIsIncorrect": testLoginFailsWhenUsernameOrPasswordIsIncorrect(ctx, connPool, page, port),
		"testLogoutShowsMessageAndEndsSession":            testLogoutShowsMessageAndEndsSession(ctx, connPool, page, port),
		"testLogoutEndsCopiesOfTheSession":                testLogoutEndsCopiesOfTheSession(ctx, connPool, page, port),
		"testHtmxRequestsWithExpiredLoginOpenLoginPage":   testHtmxRequestsWithExpiredLoginOpenLoginPage(ctx, connPool, page, port),
	}

	for name, testFn := range tests {
		t.Run(name, testFn)
	}
}

func testLoginIsSuccessful(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s", appPort))
		helpers.Ok(t, err, "could not goto index page")

		err = page.Locator(".dropdown > #user-nav-dropdown-btn").Click()
		helpers.Ok(t, err, "failed to click dropown button")

		err = page.Locator("text=Sign In").Click()
		helpers.Ok(t, err, "failed to click link to sign in")

		curURL := page.URL()
		helpers.Assert(t, strings.Contains(curURL, "/login"), "expected to be on login page, got %s", curURL)

		helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "buddy@santa.com"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "anotherpassword"}, page)

		err = page.Locator("button:has-text('Sign In')").Click()
		helpers.Ok(t, err, "could not click Sign In button")

		curURL = page.URL()
		helpers.Assert(t, strings.Contains(curURL, "/profile"), "expected to be on profile page, got %s", curURL)

		err = page.Locator(".dropdown > #user-nav-dropdown-btn").Click()
		helpers.Ok(t, err, "failed to click dropown button")

		locatorChecker := playwright.NewPlaywrightAssertions()

		dropdownMenu := page.Locator("#user-dropdown")
		dropdownAsserter := locatorChecker.Locator(dropdownMenu)

		err = dropdownAsserter.ToContainText("Sign Out")
		helpers.Ok(t, err, "expected dropdown menu to contain 'Sign Out', got %v", err)

		err = dropdownAsserter.ToContainText("Buddy TheElf")
		helpers.Ok(t, err, "expected dropdown menu to contain 'Buddy TheElf', got %v", err)

		err = dropdownAsserter.ToContainText("Profile")
		helpers.Ok(t, err, "expected dropdown menu to contain 'Settings', got %v", err)
	}
}

func testLoginShowPasswordButton(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/login", appPort))
		helpers.Ok(t, err, "could not goto login page")

		helpers.CheckShowPasswordButton(t, page)
	}
}

func testLoginFailsWhenUsernameOrPasswordIsIncorrect(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})

		testCases := map[string]struct {
			email    string
			password string
		}{
			"email only incorrect": {
				email:    "WRONG@gmail.com",
				password: "anotherpassword",
			},
			"password only incorrect": {
				email:    "buddy@santa.com",
				password: "WRONG",
			},
			"both incorrect": {
				email:    "WRONG@santa.com",
				password: "WRONG",
			},
		}

		for name, tc := range testCases {
			t.Run(name, func(t *testing.T) {
				_, err := page.Goto(fmt.Sprintf("http://localhost:%s", appPort))
				helpers.Ok(t, err, "could not goto index page")

				err = page.Locator(".dropdown > #user-nav-dropdown-btn").Click()
				helpers.Ok(t, err, "failed to click dropown button")

				err = page.Locator("text=Sign In").Click()
				helpers.Ok(t, err, "failed to click link to sign in")

				curURL := page.URL()
				if !strings.Contains(curURL, "/login") {
					t.Fatalf("expected to be on login page, got %s", curURL)
				}

				helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: tc.email}, page)
				helpers.FillInField(t, helpers.FormField{Label: "Password", Value: tc.password}, page)

				err = page.Locator("button:has-text('Sign In')").Click()
				if err != nil {
					t.Fatalf("could not click Sign In button: %v", err)
				}

				curURL = page.URL()
				helpers.Assert(t, strings.Contains(curURL, "/login"), "expected to be on login page, got %s", curURL)

				locatorChecker := playwright.NewPlaywrightAssertions()

				flashMsg := page.GetByText("Email/Password combination is incorrect")
				flashChecker := locatorChecker.Locator(flashMsg)
				helpers.Ok(t, flashChecker.Not().ToBeEmpty(), "expected error message in flash, got nothing")

				regex := regexp.MustCompile(`.*alert-danger.*`)

				err = flashChecker.ToHaveClass(regex)
				if err != nil {
					s, err := flashMsg.GetAttribute("class")
					helpers.Ok(t, err, "failed to get class attribute")

					t.Fatalf("expected flash message to be have class \"alert-danger\", it was %s", s)
				}
			})
		}
	}
}

func testLogoutShowsMessageAndEndsSession(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		helpers.LoginAs(t, page, account)

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/profile", appPort))
		helpers.Ok(t, err, "could not goto profile page")

		err = page.Locator(".dropdown > #user-nav-dropdown-btn").Click()
		helpers.Ok(t, err, "failed to click dropdown button")

		err = page.Locator("button:has-text('Sign Out')").Click()
		helpers.Ok(t, err, "could not click Sign Out button")

		pageAssertions := playwright.NewPlaywrightAssertions()

		err = pageAssertions.Page(page).ToHaveURL(regexp.MustCompile(`/login$`))
		helpers.Ok(t, err, "expected to be on login page")
		helpers.InfoFlashMessageShouldBe(t, page, pageAssertions, "Successfully logged out.")

		_, err = page.Goto(fmt.Sprintf("http://localhost:%s/profile", appPort))
		helpers.Ok(t, err, "could not goto profile page")

		err = pageAssertions.Page(page).ToHaveURL(regexp.MustCompile(`/login$`))
		helpers.Ok(t, err, "expected the profile page to require a login")
	}
}

func testLogoutEndsCopiesOfTheSession(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})

		pageAssertions := playwright.NewPlaywrightAssertions()
		openProfile := func(p playwright.Page, wantPath string) {
			t.Helper()
			_, err := p.Goto(fmt.Sprintf("http://localhost:%s/profile", appPort))
			helpers.Ok(t, err, "could not goto profile page")
			err = pageAssertions.Page(p).ToHaveURL(regexp.MustCompile(wantPath + `$`))
			helpers.Ok(t, err, "expected to be on %s", wantPath)
		}
		login := func(p playwright.Page) {
			t.Helper()
			_, err := p.Goto(fmt.Sprintf("http://localhost:%s/login", appPort))
			helpers.Ok(t, err, "could not goto login page")
			helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "buddy@santa.com"}, p)
			helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "anotherpassword"}, p)
			helpers.Ok(t, p.Locator("button:has-text('Sign In')").Click(), "could not click Sign In button")
			err = pageAssertions.Page(p).ToHaveURL(regexp.MustCompile(`/profile$`))
			helpers.Ok(t, err, "expected to be logged in")
		}

		otherDevice := helpers.NewIsolatedPage(t, page)
		login(otherDevice)
		login(page)

		cookies, err := page.Context().Cookies()
		helpers.Ok(t, err, "could not read cookies")
		copied := make([]playwright.OptionalCookie, 0, len(cookies))
		for _, c := range cookies {
			copied = append(copied, c.ToOptionalCookie())
		}
		usedCopy := helpers.NewIsolatedPage(t, page)
		helpers.Ok(t, usedCopy.Context().AddCookies(copied), "could not copy cookies")
		openProfile(usedCopy, "/profile")

		helpers.Ok(t, page.Locator(".dropdown > #user-nav-dropdown-btn").Click(), "failed to click dropdown button")
		helpers.Ok(t, page.Locator("button:has-text('Sign Out')").Click(), "could not click Sign Out button")
		err = pageAssertions.Page(page).ToHaveURL(regexp.MustCompile(`/login$`))
		helpers.Ok(t, err, "expected to be on login page")

		// Both the copy that was in use, whose cookie has been signed again since, and the original copy are rejected.
		openProfile(usedCopy, "/login")
		unusedCopy := helpers.NewIsolatedPage(t, page)
		helpers.Ok(t, unusedCopy.Context().AddCookies(copied), "could not copy cookies")
		openProfile(unusedCopy, "/login")

		openProfile(otherDevice, "/profile")
	}
}

func testHtmxRequestsWithExpiredLoginOpenLoginPage(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		actions := map[string]func(t *testing.T){
			"one request": func(t *testing.T) {
				helpers.Ok(t, page.Locator("#notification-bell-btn").Click(), "could not click the bell")
			},
			"several requests at once": func(t *testing.T) {
				// Elements of their own, because htmx queues the requests of one element
				sent, err := page.Evaluate(`() => {
					let sent = 0
					document.body.addEventListener('htmx:beforeSend', () => sent++)
					for (let i = 0; i < 5; i++) {
						const source = document.body.appendChild(document.createElement('div'))
						htmx.ajax('GET', '/notifications', { source, target: '#notifications-list' })
					}
					return sent
				}`)
				helpers.Ok(t, err, "could not send the requests")
				helpers.Assert(t, sent == 5, "expected 5 requests, got %v", sent)
			},
		}

		for name, act := range actions {
			t.Run(name, func(t *testing.T) {
				helpers.Setup(ctx, t, testConn, page)
				account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
				helpers.LoginAs(t, page, account)

				_, err := page.Goto(fmt.Sprintf("http://localhost:%s/profile", appPort))
				helpers.Ok(t, err, "could not goto profile page")
				helpers.Ok(t, page.Context().ClearCookies(), "could not clear cookies")

				act(t)

				pageAssertions := playwright.NewPlaywrightAssertions()
				helpers.Ok(t, pageAssertions.Page(page).ToHaveURL(regexp.MustCompile(`/login$`)), "expected to be on login page")
				helpers.Ok(t, pageAssertions.Locator(page.Locator("nav.sticky-top")).ToHaveCount(1), "expected one page, not one inside another")
				helpers.Ok(t, pageAssertions.Locator(page.GetByLabel("Email Address")).ToBeVisible(), "expected the login form")
				helpers.Ok(t, pageAssertions.Locator(page.Locator(".alert-danger")).ToHaveCount(1), "expected one flash message")
				helpers.LocatorHasText(t, page, pageAssertions, ".alert-danger", "Please log in first.")

				// The message is not shown again.
				_, err = page.Reload()
				helpers.Ok(t, err, "could not reload the login page")
				helpers.Ok(t, pageAssertions.Locator(page.Locator(".alert-danger")).ToHaveCount(0), "expected no flash message after a reload")
			})
		}
	}
}
