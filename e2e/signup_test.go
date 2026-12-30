package e2e_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jm96441n/movieswithfriends/e2e/internal/helpers"
	"github.com/mxschmitt/playwright-go"
)

func TestSignup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	connPool, page, port := helpers.SetupSuite(ctx, t)

	tests := map[string]func(*testing.T){
		"testSignupShowPasswordButton":           testSignupShowPasswordButton(ctx, connPool, page, port),
		"testSignupPasswordGroupCorners":         testSignupPasswordGroupCorners(ctx, connPool, page, port),
		"testSignupIsSuccessful":                 testSignupIsSuccessful(ctx, connPool, page, port),
		"testSignupFailsIfEmailIsInUse":          testSignupFailsIfEmailIsInUse(ctx, connPool, page, port),
		"testSignupIsRefusedAfterTooMany":        testSignupIsRefusedAfterTooMany(ctx, connPool, page, port),
		"testSignupFailsWithFormValidations":     testSignupFailsWithFormValidations(ctx, connPool, page, port),
		"testSignupFocusesFirstInvalidField":     testSignupFocusesFirstInvalidField(ctx, connPool, page, port),
		"testSignupInvalidFieldIsInViewOnPhones": testSignupInvalidFieldIsInViewOnPhones(ctx, connPool, page, port),
	}

	for name, testFn := range tests {
		t.Run(name, testFn)
	}
}

func testSignupIsSuccessful(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/signup", appPort))
		helpers.Ok(t, err, "could not goto signup page")

		helpers.FillInField(t, helpers.FormField{Label: "First Name", Value: "Buddy"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Last Name", Value: "TheElf"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Email", Value: "buddy3@santa.com"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "1Password"}, page)

		err = page.Locator("button:has-text('Create Account')").Click()
		helpers.Ok(t, err, "could not click create account button")

		flashMsg := page.GetByText("Successfully signed up! Please log in.")
		helpers.Assert(t, flashMsg != nil, "expected success message, got nil")

		curURL := page.URL()
		helpers.Assert(t, strings.Contains(curURL, "/login"), "expected to be on login page, got %s", curURL)

		helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "buddy3@santa.com"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "1Password"}, page)

		err = page.Locator("button:has-text('Sign In')").Click()
		helpers.Ok(t, err, "could not click sign in button")

		curURL = page.URL()
		helpers.Assert(t, strings.Contains(curURL, "/profile"), "expected to be on profile page, got %s", curURL)
	}
}

func testSignupShowPasswordButton(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/signup", appPort))
		helpers.Ok(t, err, "could not goto signup page")

		helpers.CheckShowPasswordButton(t, page)
	}
}

func testSignupPasswordGroupCorners(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		visibleFeedback := playwright.NewPlaywrightAssertions().Locator(page.Locator("#passwordFeedback:visible"))
		tests := map[string]struct {
			submit   func() error
			messages int
		}{
			"without an error": {submit: func() error { return nil }, messages: 0},
			"after a submit blocked by the browser": {submit: func() error {
				return page.Locator("button:has-text('Create Account')").Click()
			}, messages: 1},
			"after an error from the server": {submit: func() error {
				// submit() skips the validation of the browser
				_, err := page.ExpectNavigation(func() error {
					_, err := page.Locator("#password").Evaluate("field => field.form.submit()", nil)
					return err
				})
				return err
			}, messages: 1},
		}

		for name, tc := range tests {
			t.Run(name, func(t *testing.T) {
				helpers.Setup(ctx, t, testConn, page)
				_, err := page.Goto(fmt.Sprintf("http://localhost:%s/signup", appPort))
				helpers.Ok(t, err, "could not goto signup page")

				helpers.Ok(t, tc.submit(), "could not submit the form")
				helpers.Ok(t, visibleFeedback.ToHaveCount(tc.messages), "unexpected number of password messages")
				helpers.ExpectPasswordGroupCorners(t, page)
			})
		}
	}
}

func testSignupFailsIfEmailIsInUse(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)

		helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/signup", appPort))
		helpers.Ok(t, err, "could not goto signup page")

		helpers.FillInField(t, helpers.FormField{Label: "First Name", Value: "Buddy"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Last Name", Value: "TheElf"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Email", Value: "buddy@santa.com"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "1Password"}, page)

		err = page.Locator("button:has-text('Create Account')").Click()
		helpers.Ok(t, err, "could not click create account button")

		locatorChecker := playwright.NewPlaywrightAssertions()

		flashMsg := page.GetByText("An account exists with this email. Try logging in.")
		flashChecker := locatorChecker.Locator(flashMsg)
		helpers.Ok(t, flashChecker.Not().ToBeEmpty(), "could not get flash message")

		regex := regexp.MustCompile(`.*alert-danger.*`)

		if err := flashChecker.ToHaveClass(regex); err != nil {
			s, err := flashMsg.GetAttribute("class")
			helpers.Ok(t, err, "could not get class attribute")
			t.Fatalf("expected flash message to be have class \"alert-danger\", it was %s", s)
		}

		curURL := page.URL()
		helpers.Assert(t, strings.Contains(curURL, "/signup"), "expected to be on signup page, got %s", curURL)

		// everything but the password is kept, so only the email has to change
		for id, want := range map[string]string{"firstName": "Buddy", "lastName": "TheElf", "email": "buddy@santa.com", "password": ""} {
			helpers.Ok(t, locatorChecker.Locator(page.Locator("#"+id)).ToHaveValue(want), "unexpected value of %s", id)
		}
		helpers.Ok(t, locatorChecker.Locator(page.Locator("#emailFeedback")).ToBeVisible(), "expected the email to be marked as in use")

		// the message is about the old email, so it goes away when the email is edited, and does not come back when the
		// browser finds another error
		email := page.Locator("#email")
		visibleErrors := page.Locator(".invalid-feedback:visible")
		linkedFeedback := regexp.MustCompile(`\bemailFeedback\b`)
		helpers.Ok(t, locatorChecker.Locator(email).ToHaveAttribute("aria-invalid", "true"), "expected the email to be invalid")
		helpers.Ok(t, locatorChecker.Locator(email).ToBeFocused(), "expected the rejected email to be focused")
		// The page scrolls smoothly
		_, err = page.Evaluate(`async () => {
			for (let last = -1; last !== window.scrollY; ) {
				last = window.scrollY
				await new Promise((resolve) => setTimeout(resolve, 100))
			}
		}`)
		helpers.Ok(t, err, "could not wait for the page to stop scrolling")
		helpers.Ok(t, flashChecker.ToBeInViewport(), "expected the flash message to stay in view")

		// Sends the form again, so the error is still there
		_, err = page.Reload()
		helpers.Ok(t, err, "could not reload the page")
		helpers.Ok(t, locatorChecker.Locator(email).ToHaveAttribute("aria-invalid", "true"), "expected the email to be invalid after a reload")
		helpers.ExpectNoFocus(t, page)

		helpers.FillInField(t, helpers.FormField{Label: "Email", Value: "buddy4@santa.com"}, page)
		helpers.Ok(t, locatorChecker.Locator(visibleErrors).ToHaveCount(0), "expected the message to be removed")
		helpers.Ok(t, locatorChecker.Locator(email).ToHaveAttribute("aria-invalid", "false"), "expected the email to be valid")
		helpers.Ok(t, locatorChecker.Locator(email).Not().ToHaveAttribute("aria-describedby", linkedFeedback), "expected the message to be unlinked")

		// Back restores the edited email into the page with the error
		_, err = page.Goto(fmt.Sprintf("http://localhost:%s/login", appPort))
		helpers.Ok(t, err, "could not leave the signup page")
		_, err = page.GoBack()
		helpers.Ok(t, err, "could not go back")
		helpers.Ok(t, locatorChecker.Locator(email).ToHaveValue("buddy4@santa.com"), "expected the edited email")
		helpers.Ok(t, locatorChecker.Locator(visibleErrors).ToHaveCount(0), "expected no message about the old email")
		helpers.Ok(t, locatorChecker.Locator(email).ToHaveAttribute("aria-invalid", "false"), "expected the email to be valid")

		helpers.Ok(t, page.Locator("button:has-text('Create Account')").Click(), "could not click create account button")
		helpers.Ok(t, locatorChecker.Locator(visibleErrors).ToHaveText("Password does not meet the requirements below"), "expected only the password to be rejected")
		helpers.FillInField(t, helpers.FormField{Label: "Email", Value: ""}, page)
		helpers.Ok(t, locatorChecker.Locator(visibleErrors.First()).ToHaveText("Enter a valid email address, like name@example.com"), "expected a message that fits an empty email")
		helpers.Ok(t, locatorChecker.Locator(email).ToHaveAttribute("aria-describedby", linkedFeedback), "expected the message to be linked")

		helpers.FillInField(t, helpers.FormField{Label: "Email", Value: "buddy4@santa.com"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "1Password"}, page)
		helpers.Ok(t, page.Locator("button:has-text('Create Account')").Click(), "could not click create account button")
		helpers.Ok(t, locatorChecker.Page(page).ToHaveURL(regexp.MustCompile(`/login$`)), "expected the corrected form to be accepted")
		helpers.Ok(t, locatorChecker.Locator(page.Locator(".alert-danger")).ToHaveCount(0), "expected the error not to be shown again")
	}
}

func testSignupIsRefusedAfterTooMany(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)

		signupURL := fmt.Sprintf("http://localhost:%s/signup", appPort)
		client := map[string]string{helpers.ClientIPHeader: "203.0.113.7"}
		// The first one creates the account, and the others count although its email is in use
		for range 20 {
			_, err := page.Context().Request().Post(signupURL, playwright.APIRequestContextPostOptions{
				Headers: client,
				Form:    map[string]any{"firstName": "Buddy", "lastName": "TheElf", "email": "buddy@santa.com", "password": "1Password"},
			})
			helpers.Ok(t, err, "could not send a signup")
		}
		helpers.Ok(t, page.Context().ClearCookies(), "could not clear the messages of the signups")

		helpers.Ok(t, page.SetExtraHTTPHeaders(client), "could not set the address of the client")
		defer func() {
			helpers.Ok(t, page.SetExtraHTTPHeaders(nil), "could not remove the address of the client")
		}()
		_, err := page.Goto(signupURL)
		helpers.Ok(t, err, "could not goto signup page")
		helpers.FillInField(t, helpers.FormField{Label: "First Name", Value: "Jovie"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Last Name", Value: "TheElf"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Email", Value: "jovie@santa.com"}, page)
		helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "1Password"}, page)
		helpers.Ok(t, page.Locator("button:has-text('Create Account')").Click(), "could not click create account button")

		checker := playwright.NewPlaywrightAssertions()
		alert := checker.Locator(page.Locator(".alert-danger"))
		helpers.Ok(t, alert.ToContainText(regexp.MustCompile(`Too many signups from your network\. Try again in \d+ minutes\.`)), "expected the signup to be refused")
		helpers.Ok(t, alert.ToBeFocused(), "expected the message to be focused")
		for id, want := range map[string]string{"firstName": "Jovie", "lastName": "TheElf", "email": "jovie@santa.com", "password": ""} {
			helpers.Ok(t, checker.Locator(page.Locator("#"+id)).ToHaveValue(want), "unexpected value of %s", id)
		}
	}
}

func testSignupFailsWithFormValidations(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/signup", appPort))
		helpers.Ok(t, err, "could not goto signup page")

		expectedMsgs := []string{"First Name is required", "Last Name is required", "Enter a valid email address, like name@example.com", "Password does not meet the requirements below"}
		fieldVals := [][]string{
			{"First Name", "Buddy"},
			{"Last Name", "TheElf"},
			{"Email", "buddy3@santa.com"},
			{"Password", "1Password"},
		}

		fieldIDs := []string{"firstName", "lastName", "email", "password"}

		errMsgs := page.Locator(".invalid-feedback:visible")
		helpers.Assert(t, errMsgs != nil, "could not get error messages")
		helpers.Ok(t, playwright.NewPlaywrightAssertions().Locator(page.Locator("#passwordRules")).ToBeVisible(), "expected the password rules to be shown")

		err = playwright.NewPlaywrightAssertions().Locator(errMsgs).ToHaveCount(0)
		helpers.Ok(t, err, "Expected 0 warnings before submission but there were some")

		for i := 0; i < 4; i++ {
			err := page.Locator("button:has-text('Create Account')").Click()
			helpers.Ok(t, err, "could not click create account button")

			errMsgs := page.Locator(".invalid-feedback:visible")
			helpers.Assert(t, errMsgs != nil, "could not get error messages")

			err = playwright.NewPlaywrightAssertions().Locator(errMsgs).ToHaveCount(len(expectedMsgs))
			helpers.Ok(t, err, "Expected %d warnings before submission but there were not", len(expectedMsgs))

			texts, err := errMsgs.AllInnerTexts()
			helpers.Ok(t, err, "could not get error messages text")

			helpers.Assert(t, slices.Equal(texts, expectedMsgs), "expected error messages to be %v, got %v", expectedMsgs, texts)

			// the message is linked to the field for screen readers until the field is valid
			checker := playwright.NewPlaywrightAssertions()
			field := page.Locator("#" + fieldIDs[i])
			feedbackID := regexp.MustCompile(`\b` + fieldIDs[i] + `Feedback\b`)
			helpers.Ok(t, checker.Locator(field).ToHaveAttribute("aria-describedby", feedbackID), "expected the message to be linked")
			helpers.Ok(t, checker.Locator(field).ToHaveAttribute("aria-invalid", "true"), "expected the field to be invalid")

			helpers.FillInField(t, helpers.FormField{Label: fieldVals[i][0], Value: fieldVals[i][1]}, page)
			helpers.Ok(t, checker.Locator(field).Not().ToHaveAttribute("aria-describedby", feedbackID), "expected the message to be unlinked")
			helpers.Ok(t, checker.Locator(field).ToHaveAttribute("aria-invalid", "false"), "expected the field to be valid")
			expectedMsgs = expectedMsgs[1:]
		}

		// a malformed email is caught by the browser, with a message that fits
		helpers.FillInField(t, helpers.FormField{Label: "Email", Value: "foo"}, page)
		helpers.Ok(t, page.Locator("button:has-text('Create Account')").Click(), "could not click create account button")
		helpers.Ok(t, playwright.NewPlaywrightAssertions().Locator(page.Locator(".invalid-feedback:visible")).ToHaveText("Enter a valid email address, like name@example.com"), "expected only the email to be rejected")
		helpers.FillInField(t, helpers.FormField{Label: "Email", Value: "buddy3@santa.com"}, page)

		// the browser applies the password rules too, without cutting the password off
		checker := playwright.NewPlaywrightAssertions()
		for password, invalid := range map[string]string{
			strings.Repeat("aB3", 24): "false", strings.Repeat("aB3", 24) + "a": "true",
			// like the server, it counts characters, even those that JavaScript counts as two
			"1Passwé": "true", "1Passwéé": "false", "1Pa🎬🎬🎬🎬": "true", "1Pa🎬🎬🎬🎬🎬": "false",
			// and it accepts accented letters as uppercase and lowercase
			"1passwoÉ": "false", "1PASSWOé": "false", "1passwoé": "true", "1PASSWOÉ": "true", "PasswordÉé": "true",
		} {
			helpers.FillInField(t, helpers.FormField{Label: "Password", Value: password}, page)
			helpers.Ok(t, checker.Locator(page.Locator("#password")).ToHaveValue(password), "expected the whole password to be kept")
			helpers.Ok(t, checker.Locator(page.Locator("#password")).ToHaveAttribute("aria-invalid", invalid), "unexpected validity of password %q", password)
		}
	}
}

func testSignupFocusesFirstInvalidField(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		checker := playwright.NewPlaywrightAssertions()
		click := func() error { return page.Locator("button:has-text('Create Account')").Click() }
		enterIn := func(id string) func() error {
			return func() error { return page.Locator("#" + id).Press("Enter") }
		}
		tests := map[string]struct {
			filled map[string]string
			submit func() error
			want   string
		}{
			"click":                            {submit: click, want: "firstName"},
			"Enter in another field":           {submit: enterIn("password"), want: "firstName"},
			"Enter in the first invalid field": {submit: enterIn("firstName"), want: "firstName"},
			"the first field is valid":         {filled: map[string]string{"First Name": "Buddy"}, submit: click, want: "lastName"},
		}

		for name, tc := range tests {
			t.Run(name, func(t *testing.T) {
				helpers.Setup(ctx, t, testConn, page)
				_, err := page.Goto(fmt.Sprintf("http://localhost:%s/signup", appPort))
				helpers.Ok(t, err, "could not goto signup page")
				for label, value := range tc.filled {
					helpers.FillInField(t, helpers.FormField{Label: label, Value: value}, page)
				}
				// Screen readers read the message when the field gets the focus, so it has to be linked by then
				_, err = page.Evaluate(`() => document.addEventListener('focusin', (evt) => {
					evt.target.dataset.describedOnFocus = evt.target.getAttribute('aria-describedby') ?? ''
				})`)
				helpers.Ok(t, err, "could not watch the focus")

				helpers.Ok(t, tc.submit(), "could not submit the form")

				field, feedbackID := page.Locator("#"+tc.want), tc.want+"Feedback"
				helpers.Ok(t, checker.Locator(field).ToBeFocused(), "expected the first invalid field to be focused")
				helpers.Ok(t, checker.Locator(field).ToHaveAttribute("aria-describedby", feedbackID), "expected the message to be linked")
				if name != "Enter in the first invalid field" { // it had the focus before
					helpers.Ok(t, checker.Locator(field).ToHaveAttribute("data-described-on-focus", feedbackID), "expected the message to be linked before the focus moves")
				}
			})
		}
	}
}

func testSignupInvalidFieldIsInViewOnPhones(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)

		tests := map[string]struct {
			height int
			filled map[string]string
			want   string
			// Where the top of the field is before the submit
			top int
		}{
			// focus() takes a field under the top bar for visible
			"under the top bar": {height: 844, want: "firstName", top: 10},
			// This height is about what the soft keyboard leaves
			"under the top bar, low page": {height: 450, want: "firstName", top: 10},
			// focus() brings only a part of this field into view
			"at the bottom of the page": {height: 450, filled: map[string]string{"First Name": "Buddy", "Last Name": "TheElf"}, want: "email", top: 440},
		}

		for name, tc := range tests {
			t.Run(name, func(t *testing.T) {
				helpers.UsePhoneSize(t, page, tc.height)
				_, err := page.Goto(fmt.Sprintf("http://localhost:%s/signup", appPort))
				helpers.Ok(t, err, "could not goto signup page")
				for label, value := range tc.filled {
					helpers.FillInField(t, helpers.FormField{Label: label, Value: value}, page)
				}

				_, err = page.Evaluate(`([id, top]) => {
					const field = document.getElementById(id)
					window.scrollBy({ top: field.getBoundingClientRect().top - top, behavior: 'instant' })
					field.form.requestSubmit()
				}`, []any{tc.want, tc.top})
				helpers.Ok(t, err, "could not submit the form")

				helpers.Ok(t, playwright.NewPlaywrightAssertions().Locator(page.Locator("#"+tc.want)).ToBeFocused(), "expected the first invalid field to be focused")
				helpers.ExpectFieldInView(t, page, tc.want)
			})
		}
	}
}
