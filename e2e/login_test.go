package e2e_test

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
		"testLoginIsRefusedAfterTooManyFailures":          testLoginIsRefusedAfterTooManyFailures(ctx, connPool, page, port),
		"testFailedLoginFocusesMessage":                   testFailedLoginFocusesMessage(ctx, connPool, page, port),
		"testLoginFailsWithFormValidations":               testLoginFailsWithFormValidations(ctx, connPool, page, port),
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

				// The page does not say which of the two was wrong
				markedFields := page.Locator(".was-validated, .is-invalid, [aria-invalid=true], .invalid-feedback:visible")
				helpers.Ok(t, locatorChecker.Locator(markedFields).ToHaveCount(0), "expected no field to be marked as wrong")
			})
		}
	}
}

func testFailedLoginFocusesMessage(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		helpers.UsePhoneSize(t, page, 844)
		checker := playwright.NewPlaywrightAssertions()
		alert := page.Locator(".alert-danger")
		open := func(path string) {
			t.Helper()
			_, err := page.Goto(fmt.Sprintf("http://localhost:%s%s", appPort, path))
			helpers.Ok(t, err, "could not goto %s", path)
		}
		failToLogIn := func() {
			t.Helper()
			helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "nobody@santa.com"}, page)
			helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "WRONG"}, page)
			helpers.Ok(t, page.Locator("button:has-text('Sign In')").Click(), "could not click Sign In button")
			helpers.Ok(t, checker.Locator(alert).ToContainText("Email/Password combination is incorrect"), "expected the login to fail")
		}
		expectFocused := func() {
			t.Helper()
			helpers.Ok(t, checker.Locator(alert).ToBeFocused(), "expected the message to be focused")
			helpers.Ok(t, checker.Locator(alert).ToHaveAttribute("tabindex", "-1"), "expected the message not to be in the tab order")
			helpers.Ok(t, checker.Locator(alert).ToBeInViewport(playwright.LocatorAssertionsToBeInViewportOptions{Ratio: playwright.Float(1)}), "expected the message to be in view")
		}

		open("/login")
		helpers.ExpectNoFocus(t, page)
		failToLogIn()
		expectFocused()

		_, err := page.Reload()
		helpers.Ok(t, err, "could not reload the page")
		helpers.Ok(t, checker.Locator(alert).ToHaveCount(0), "expected the message to be gone")
		helpers.ExpectNoFocus(t, page)

		failToLogIn()
		expectFocused()
		helpers.Ok(t, page.Keyboard().Press("Tab"), "could not press Tab")
		helpers.Ok(t, checker.Locator(alert.GetByRole("button")).ToBeFocused(), "expected the Close button to come next")
		helpers.Ok(t, page.Keyboard().Press("Enter"), "could not close the message")
		helpers.Ok(t, checker.Locator(alert).ToHaveCount(0), "expected the message to be gone")
		helpers.Ok(t, checker.Locator(page.Locator("main")).ToBeFocused(), "expected the focus on the page")

		// Other errors on the login page are not about the form
		open("/profile")
		helpers.Ok(t, checker.Locator(alert).ToContainText("Please log in first."), "expected to be asked to log in")
		helpers.ExpectNoFocus(t, page)
	}
}

func testLoginIsRefusedAfterTooManyFailures(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		// no other test uses this email, because the app keeps counting its failures
		helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "limited@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/login", appPort))
		helpers.Ok(t, err, "could not goto login page")

		alert := playwright.NewPlaywrightAssertions().Locator(page.Locator(".alert-danger"))
		signIn := func(password string) {
			t.Helper()
			helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "limited@santa.com"}, page)
			helpers.FillInField(t, helpers.FormField{Label: "Password", Value: password}, page)
			_, err := page.ExpectNavigation(func() error { return page.Locator("button:has-text('Sign In')").Click() })
			helpers.Ok(t, err, "could not submit the login form")
		}

		for range 10 {
			signIn("WRONG")
			helpers.Ok(t, alert.ToContainText("Email/Password combination is incorrect"), "expected the password to be rejected")
		}

		signIn("anotherpassword")
		helpers.Ok(t, alert.ToContainText(regexp.MustCompile(`Too many failed attempts for this email\. Try again in \d+ minutes\.`)), "expected the login to be refused")
		helpers.Ok(t, alert.ToBeFocused(), "expected the message to be focused")
		helpers.Ok(t, playwright.NewPlaywrightAssertions().Page(page).ToHaveURL(loginURL), "expected to stay on the login page")
	}
}

func testLoginFailsWithFormValidations(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/login", appPort))
		helpers.Ok(t, err, "could not goto login page")

		const (
			emailMsg    = "Enter a valid email address, like name@example.com"
			passwordMsg = "Enter your password"
		)
		checker := playwright.NewPlaywrightAssertions()
		email, password := page.Locator("#email"), page.Locator("#password")
		visibleErrors := page.Locator(".invalid-feedback:visible")
		signIn := func() {
			t.Helper()
			helpers.Ok(t, page.Locator("button:has-text('Sign In')").Click(), "could not click Sign In button")
		}
		// the message is linked to the field for screen readers only while the field is invalid
		assertInvalid := func(field playwright.Locator, feedbackID string) {
			t.Helper()
			helpers.Ok(t, checker.Locator(field).ToHaveAttribute("aria-invalid", "true"), "expected the field to be invalid")
			helpers.Ok(t, checker.Locator(field).ToHaveAttribute("aria-describedby", feedbackID), "expected the message to be linked")
		}
		assertValid := func(field playwright.Locator) {
			t.Helper()
			helpers.Ok(t, checker.Locator(field).ToHaveAttribute("aria-invalid", "false"), "expected the field to be valid")
			helpers.Ok(t, checker.Locator(field).Not().ToHaveAttribute("aria-describedby", regexp.MustCompile(`.*`)), "expected the message to be unlinked")
		}

		helpers.Ok(t, checker.Locator(visibleErrors).ToHaveCount(0), "expected no messages before the form is submitted")
		helpers.ExpectPasswordGroupCorners(t, page)

		signIn()
		helpers.Ok(t, checker.Locator(visibleErrors).ToHaveText([]string{emailMsg, passwordMsg}), "expected a message for each empty field")
		assertInvalid(email, "emailFeedback")
		assertInvalid(password, "passwordFeedback")
		helpers.Ok(t, checker.Locator(email).ToBeFocused(), "expected the first invalid field to be focused")
		helpers.ExpectPasswordGroupCorners(t, page)

		helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "anotherpassword"}, page)
		helpers.Ok(t, checker.Locator(visibleErrors).ToHaveText([]string{emailMsg}), "expected only the email to be rejected")
		assertValid(password)

		helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "buddy@santa.com"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Password", Value: ""}, page)
		signIn()
		helpers.Ok(t, checker.Locator(password).ToBeFocused(), "expected the only invalid field to be focused")

		// a fresh form, so that the message can only come from this submit
		_, err = page.Reload()
		helpers.Ok(t, err, "could not reload the login page")
		helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "buddy"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "anotherpassword"}, page)
		helpers.Ok(t, checker.Locator(visibleErrors).ToHaveCount(0), "expected no messages before the form is submitted")
		signIn()
		helpers.Ok(t, checker.Locator(visibleErrors).ToHaveText([]string{emailMsg}), "expected the malformed email to be rejected")
		assertInvalid(email, "emailFeedback")
		helpers.Ok(t, checker.Page(page).ToHaveURL(loginURL), "expected to stay on the login page")

		helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "buddy@santa.com"}, page)
		helpers.Ok(t, checker.Locator(visibleErrors).ToHaveCount(0), "expected the message to be removed")
		assertValid(email)

		signIn()
		helpers.Ok(t, checker.Page(page).ToHaveURL(regexp.MustCompile(`/profile$`)), "expected the corrected form to be accepted")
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

var (
	loginURL         = regexp.MustCompile(`/login$`)
	notificationsURL = regexp.MustCompile(`/notifications$`)
)

const endedMessage = "htmx request ended"

// sendNotificationRequests sends htmx requests at the same time. The page logs endedMessage when one of them ends. With
// removed, the elements that sent them leave the page before the answers arrive.
func sendNotificationRequests(t *testing.T, page playwright.Page, n int, removed bool) {
	t.Helper()
	// Elements of their own, because htmx queues the requests of one element
	sent, err := page.Evaluate(`([n, removed, endedMessage]) => {
		let sent = 0
		const onSend = (evt) => {
			sent++
			evt.detail.xhr.addEventListener('loadend', () => console.log(endedMessage))
		}
		document.body.addEventListener('htmx:beforeSend', onSend)
		for (let i = 0; i < n; i++) {
			const source = document.body.appendChild(document.createElement('div'))
			htmx.ajax('GET', '/notifications', { source, target: '#notifications-list' })
			if (removed) {
				source.remove()
			}
		}
		document.body.removeEventListener('htmx:beforeSend', onSend)
		return sent
	}`, []any{n, removed, endedMessage})
	helpers.Ok(t, err, "could not send the requests")
	helpers.Assert(t, sent == n, "expected %d requests, got %v", n, sent)
}

// routePage handles requests of the page until the test ends. The handler must not call t.FailNow, because it runs in a
// goroutine of its own.
func routePage(t *testing.T, page playwright.Page, url *regexp.Regexp, handler func(playwright.Route)) {
	t.Helper()
	var running sync.WaitGroup
	err := page.Route(url, func(route playwright.Route) {
		running.Add(1)
		defer running.Done()
		handler(route)
	})
	helpers.Ok(t, err, "could not route %s", url)
	t.Cleanup(func() {
		// The handlers report to t, so they must not outlive the test
		defer running.Wait()
		helpers.Ok(t, page.Unroute(url), "could not stop routing %s", url)
	})
}

// redirectTwice sends two requests, and lets the second one redirect after the server has sent the login page. With late,
// the server also answers it only then, so that its cookie contains a message that the login page has already shown. For
// removed, see sendNotificationRequests.
func redirectTwice(page playwright.Page, late, removed bool) func(*testing.T) {
	return func(t *testing.T) {
		secondReady, loginSent, bothEnded := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var requests, logins, ended atomic.Int32

		// Not page.WaitForFunction, which waits for the navigation that is held below
		onConsole := func(msg playwright.ConsoleMessage) {
			if msg.Text() == endedMessage && ended.Add(1) == 2 {
				close(bothEnded)
			}
		}
		page.OnConsole(onConsole)
		t.Cleanup(func() { page.RemoveListener("console", onConsole) })

		routePage(t, page, notificationsURL, func(route playwright.Route) {
			if requests.Add(1) == 1 {
				waitFor(t, secondReady, "the second request")
				if err := route.Continue(); err != nil {
					t.Errorf("could not continue the first request: %s", err)
				}
				return
			}
			if late {
				close(secondReady)
				waitFor(t, loginSent, "the login page")
				_ = route.Continue() // fails if the page has stopped the request
				return
			}
			answer := fetchStoringCookies(t, route)
			close(secondReady)
			waitFor(t, loginSent, "the login page")
			_ = route.Fulfill(answer) // fails if the page has stopped the request
		})
		routePage(t, page, loginURL, func(route playwright.Route) {
			if logins.Add(1) > 1 {
				_ = route.Continue()
				return
			}
			// The server has used up the message once it has sent the page
			answer := fetchStoringCookies(t, route)
			close(loginSent)
			waitFor(t, bothEnded, "both requests to end")
			_ = route.Fulfill(answer) // fails if another redirect has cancelled this load
		})

		sendNotificationRequests(t, page, 2, removed)
		waitFor(t, loginSent, "the login page")
	}
}

// fetchStoringCookies gets the server's answer. The browser stores its cookies now, and not again when it gets the answer.
func fetchStoringCookies(t *testing.T, route playwright.Route) playwright.RouteFulfillOptions {
	t.Helper()
	resp, err := route.Fetch()
	if err != nil {
		t.Errorf("could not fetch %s: %s", route.Request().URL(), err)
		return playwright.RouteFulfillOptions{}
	}
	headers := resp.Headers()
	delete(headers, "set-cookie")
	return playwright.RouteFulfillOptions{Response: resp, Headers: headers}
}

func waitFor(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Errorf("timed out waiting for %s", what)
	}
}

func testHtmxRequestsWithExpiredLoginOpenLoginPage(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		actions := map[string]func(t *testing.T){
			"one request": func(t *testing.T) {
				helpers.Ok(t, page.Locator("#notification-bell-btn").Click(), "could not click the bell")
			},
			"several requests at once": func(t *testing.T) {
				sendNotificationRequests(t, page, 5, false)
			},
			"a second redirect while the login page loads":          redirectTwice(page, false, false),
			"a second redirect after its element has left the page": redirectTwice(page, false, true),
			"a second answer after the login page has been sent":    redirectTwice(page, true, false),
			"a queued request of the same element": func(t *testing.T) {
				var requests atomic.Int32
				routePage(t, page, notificationsURL, func(route playwright.Route) {
					requests.Add(1)
					_ = route.Continue()
				})
				_, err := page.Evaluate(`() => {
					const source = document.body.appendChild(document.createElement('div'))
					for (let i = 0; i < 2; i++) {
						htmx.ajax('GET', '/notifications', { source, target: '#notifications-list' })
					}
				}`)
				helpers.Ok(t, err, "could not send the requests")
				helpers.Ok(t, playwright.NewPlaywrightAssertions().Page(page).ToHaveURL(loginURL), "expected to be on login page")
				helpers.Equals(t, int32(1), requests.Load())
			},
			"a request after a redirect that was cancelled": func(t *testing.T) {
				var logins atomic.Int32
				routePage(t, page, loginURL, func(route playwright.Route) {
					if logins.Add(1) > 1 {
						_ = route.Continue()
						return
					}
					// The browser stays on the current page
					if err := route.Fulfill(playwright.RouteFulfillOptions{Status: playwright.Int(http.StatusNoContent)}); err != nil {
						t.Errorf("could not cancel the redirect: %s", err)
					}
				})

				_, err := page.ExpectRequestFinished(func() error {
					sendNotificationRequests(t, page, 1, false)
					return nil
				}, playwright.PageExpectRequestFinishedOptions{Predicate: func(r playwright.Request) bool { return loginURL.MatchString(r.URL()) }})
				helpers.Ok(t, err, "expected a redirect to the login page")
				helpers.Assert(t, strings.HasSuffix(page.URL(), "/profile"), "expected to stay on the profile page, got %s", page.URL())

				sendNotificationRequests(t, page, 1, false)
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
				helpers.Ok(t, pageAssertions.Page(page).ToHaveURL(loginURL), "expected to be on login page")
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
