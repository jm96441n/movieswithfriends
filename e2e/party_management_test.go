package e2e_test

import (
	"context"
	"errors"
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

var partyPathRegex = regexp.MustCompile(`localhost:\d+/parties/\d+`)

func TestCreateParty(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool, page, port := helpers.SetupSuite(ctx, t)

	tests := map[string]func(t *testing.T){
		"testCreatePartyIsSuccessful":             testCreatePartyIsSuccessful(ctx, connPool, page, port),
		"testLengthLimits":                        testLengthLimits(ctx, connPool, page, port),
		"testPartyPageShowsActivity":              testPartyPageShowsActivity(ctx, connPool, page, port),
		"testPartyPageAccess":                     testPartyPageAccess(ctx, connPool, page, port),
		"testShowAllUnwatchedMovies":              testShowAllUnwatchedMovies(ctx, connPool, page, port),
		"testPickMovie":                           testPickMovie(ctx, connPool, page, port),
		"testSelectedMovieDetails":                testSelectedMovieDetails(ctx, connPool, page, port),
		"testLongWordsFitOnPhones":                testLongWordsFitOnPhones(ctx, connPool, page, port),
		"testPartyMenu":                           testPartyMenu(ctx, connPool, page, port),
		"testRenameParty":                         testRenameParty(ctx, connPool, page, port),
		"testRejectedPartyFormsFocusName":         testRejectedPartyFormsFocusName(ctx, connPool, page, port),
		"testAcceptInvitation":                    testAcceptInvitation(ctx, connPool, page, port),
		"testInviteThenSignUp":                    testInviteThenSignUp(ctx, connPool, page, port),
		"testInviteLink":                          testInviteLink(ctx, connPool, page, port),
		"testRevokeInvitation":                    testRevokeInvitation(ctx, connPool, page, port),
		"testRemoveMember":                        testRemoveMember(ctx, connPool, page, port),
		"testLeaveParty":                          testLeaveParty(ctx, connPool, page, port),
		"testFocusAfterInvite":                    testFocusAfterInvite(ctx, connPool, page, port),
		"testFocusAfterClosingAlert":              testFocusAfterClosingAlert(ctx, connPool, page, port),
		"testOverlappingAnswers":                  testOverlappingAnswers(ctx, connPool, page, port),
		"testDoubleClickAfterFailure":             testDoubleClickAfterFailure(ctx, connPool, page, port),
		"testErrorOutlivesOlderRequests":          testErrorOutlivesOlderRequests(ctx, connPool, page, port),
		"testNoErrorAfterSameAnswerSucceeded":     testNoErrorAfterSameAnswerSucceeded(ctx, connPool, page, port),
		"testNoErrorForRequestsStoppedByRedirect": testNoErrorForRequestsStoppedByRedirect(ctx, connPool, page, port),
		"testDeclineInvitation":                   testDeclineInvitation(ctx, connPool, page, port),
	}

	for name, testFn := range tests {
		t.Run(name, testFn)
	}
}

func testPartyShowPageNavigation(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		// accountInfo := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{})
	}
}

func testCreatePartyIsSuccessful(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		accountInfo := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		helpers.LoginAs(t, page, accountInfo)

		cases := map[string]struct {
			startPage        string
			createButtonText string
			partyName        string
		}{
			"profilePage": {
				startPage:        "profile",
				createButtonText: "Create Party",
				partyName:        "From Profile Page Party",
			},
			"partiesPage-CreatePartyButton": {
				startPage:        "parties",
				createButtonText: "Create Party",
				partyName:        "From Parties Page Create Party Button",
			},
			"partiesPage-CreateNewPartyButton": {
				startPage:        "parties",
				createButtonText: "Create New Party",
				partyName:        "From Parties Page Create New Party Button",
			},
		}

		for name, testCase := range cases {
			t.Run(name, func(t *testing.T) {
				_, err := page.Goto(fmt.Sprintf("http://localhost:%s/%s", appPort, testCase.startPage))
				helpers.Ok(t, err, "could not goto %s page", testCase.startPage)

				helpers.Assert(t, strings.Contains(page.URL(), fmt.Sprintf("/%s", testCase.startPage)), "expected to be on profile page, got %s", page.URL())

				helpers.Ok(t, page.GetByRole("link", playwright.PageGetByRoleOptions{Name: testCase.createButtonText}).Click(), "failed to click create party button on %s page", testCase.startPage)

				helpers.Assert(t, strings.Contains(page.URL(), "/parties/new"), "expected to be on /parties/new page, got %s", page.URL())

				helpers.FillInField(t, helpers.FormField{Label: "Party Name", Value: testCase.partyName}, page)

				helpers.Ok(t, page.Locator("button:has-text('Create Party')").Click(), "failed to click create party button on party create page")

				helpers.Assert(t, partyPathRegex.MatchString(page.URL()), "expected to be on party show page, got %s", page.URL())

				asserter := playwright.NewPlaywrightAssertions()
				helpers.Ok(t, asserter.Locator(page.GetByRole("heading", playwright.PageGetByRoleOptions{Name: testCase.partyName})).ToBeVisible(), "expected to see party name on party show page, could not find it")

				flashMsg := page.GetByText("Party successfully created!")
				helpers.Assert(t, flashMsg != nil, "expected success message, got nil")
			})
		}
	}
}

func testLengthLimits(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		owner := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "santa@santa.com", Password: "anotherpassword", FirstName: "Santa", LastName: "Claus"})
		_, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMovies: 1, CurrentAccount: owner, CurrentUserOwns: true})
		helpers.LoginAs(t, page, owner)

		asserter := playwright.NewPlaywrightAssertions()
		// removeLimit lets the browser send a longer value, so that the server has to reject it.
		removeLimit := func(field playwright.Locator) {
			t.Helper()
			helpers.Ok(t, asserter.Locator(field).ToHaveAttribute("maxlength", "100"), "expected a limit")
			_, err := field.Evaluate("input => input.removeAttribute('maxlength')", nil)
			helpers.Ok(t, err, "could not remove the limit")
		}
		expectError := func(field playwright.Locator, message, value string) {
			t.Helper()
			helpers.Ok(t, asserter.Locator(page.GetByText(message)).ToBeVisible(), "expected %q", message)
			helpers.Ok(t, asserter.Locator(field).ToHaveAttribute("aria-invalid", "true"), "expected the field to be marked")
			helpers.Ok(t, asserter.Locator(field).ToHaveValue(value), "expected the submitted value")
		}
		// expectNoError checks that editing the field has removed the server's error.
		expectNoError := func(field playwright.Locator) {
			t.Helper()
			helpers.Ok(t, asserter.Locator(page.Locator(".invalid-feedback:visible")).ToHaveCount(0), "expected the message to be removed")
			helpers.Ok(t, asserter.Locator(field).ToHaveAttribute("aria-invalid", "false"), "expected the field not to be marked")
		}

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties/new", appPort))
		helpers.Ok(t, err, "could not goto new party page")
		nameField := page.GetByLabel("Party Name")
		create := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Create Party"})
		helpers.Ok(t, create.Click(), "could not submit without a name")
		expectError(nameField, "Party Name is required", "")
		longName := strings.Repeat("n", 101)
		removeLimit(nameField)
		helpers.Ok(t, nameField.Fill(longName), "could not enter the name")
		helpers.Ok(t, create.Click(), "could not submit a long name")
		expectError(nameField, "Party Name must be 100 characters or fewer", longName)
		helpers.Ok(t, nameField.Fill("Friday Film Club"), "could not enter the name")
		expectNoError(nameField)
		helpers.Ok(t, create.Click(), "could not submit a valid name")
		helpers.Ok(t, asserter.Page(page).ToHaveURL(partyPathRegex), "expected the party page")

		_, err = page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID))
		helpers.Ok(t, err, "could not goto party page")
		helpers.Ok(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Invite", Exact: playwright.Bool(true)}).Click(), "could not open the invite modal")
		emailField := page.GetByLabel("Email Address")
		send := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Send Invite"})
		longEmail := strings.Repeat("b", 60) + "@" + strings.Repeat("e", 40) + ".com"
		helpers.ExpectGroupCorners(t, emailField, send)
		removeLimit(emailField)
		helpers.Ok(t, emailField.Fill(longEmail), "could not enter the email")
		helpers.Ok(t, send.Click(), "could not send a long email")
		expectError(emailField, "Email must be 100 characters or fewer", longEmail)
		helpers.ExpectGroupCorners(t, emailField, send)
		for _, invalid := range []struct{ email, message string }{
			{"", "Email is required"},
			{"buddy", "Enter a valid email address, like name@example.com"},
		} {
			// htmx sends the form without the browser's own checks, because hx-post is on the button.
			helpers.Ok(t, emailField.Fill(invalid.email), "could not enter the email")
			helpers.Ok(t, send.Click(), "could not send an invalid email")
			expectError(emailField, invalid.message, invalid.email)
		}
		helpers.Ok(t, emailField.Fill("buddy@santa.com"), "could not enter the email")
		expectNoError(emailField)
		helpers.ExpectGroupCorners(t, emailField, send)
		helpers.Ok(t, send.Click(), "could not send the invite")
		helpers.Ok(t, asserter.Locator(page.Locator("#invite-modal-body").GetByText("buddy@santa.com")).ToBeVisible(), "expected the pending invite")
		helpers.Ok(t, asserter.Locator(emailField).ToHaveValue(""), "expected an empty form")
	}
}

func testAcceptInvitation(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		partyName, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMembers: 2, NumMovies: 1})
		invited := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		invite := func() {
			_, err := testConn.Exec(ctx, `INSERT INTO invitations (id_party, id_profile, email) VALUES ($1, $2, $3)`, partyID, invited.ProfileID, invited.Email)
			helpers.Ok(t, err, "failed to seed invitation")
		}
		helpers.LoginAs(t, page, invited)

		asserter := playwright.NewPlaywrightAssertions()
		accept := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Accept"})
		openParties := func() {
			_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties", appPort))
			helpers.Ok(t, err, "could not goto parties page")
			helpers.Ok(t, asserter.Locator(accept).ToBeVisible(), "expected to see the invitation")
		}
		assertAcceptedCount := func(want int) {
			t.Helper()
			var got int
			err := testConn.QueryRow(ctx, `SELECT count(*) FROM notifications JOIN parties ON id_owner = id_profile WHERE id_party = $1 AND message = $2`,
				partyID, fmt.Sprintf("Buddy TheElf accepted your invitation to %s", partyName)).Scan(&got)
			helpers.Ok(t, err, "failed to count notifications")
			helpers.Equals(t, want, got)
		}

		// The page still shows an invitation that is gone by the time it is accepted.
		invite()
		openParties()
		_, err := testConn.Exec(ctx, `DELETE FROM invitations WHERE id_party = $1`, partyID)
		helpers.Ok(t, err, "failed to remove invitation")
		helpers.Ok(t, accept.Click(), "could not click Accept")
		helpers.Ok(t, asserter.Locator(page.GetByText("This invitation is no longer available.")).ToBeVisible(), "expected an error message")
		helpers.Ok(t, asserter.Locator(page.GetByText(partyName)).ToHaveCount(0), "expected the party to be gone")
		assertAcceptedCount(0)

		// A server error is shown on the page, and goes away when trying again works.
		invite()
		openParties()
		failure := page.GetByText("Something went wrong, please try again.")
		helpers.Ok(t, asserter.Locator(failure).ToHaveCount(0), "expected no error message yet")
		_, err = testConn.Exec(ctx, `ALTER TABLE party_members RENAME TO party_members_gone`)
		helpers.Ok(t, err, "failed to break the database")
		clickErr := accept.Click()
		failureErr := asserter.Locator(failure).ToBeVisible()
		_, err = testConn.Exec(ctx, `ALTER TABLE party_members_gone RENAME TO party_members`)
		helpers.Ok(t, err, "failed to repair the database")
		helpers.Ok(t, clickErr, "could not click Accept")
		helpers.Ok(t, failureErr, "expected an error message")
		assertAcceptedCount(0)

		// So is a request that gets no response, after an earlier message was closed.
		helpers.Ok(t, page.Locator("#htmx-error").GetByRole("button").Click(), "could not close the error message")
		helpers.Ok(t, asserter.Locator(failure).ToHaveCount(0), "expected the error message to be closed")
		helpers.Ok(t, page.Route("**/party_members", func(route playwright.Route) { _ = route.Abort() }), "could not block requests")
		helpers.Ok(t, accept.Click(), "could not click Accept")
		helpers.Ok(t, asserter.Locator(failure).ToHaveCount(1), "expected an error message")
		helpers.Ok(t, page.Unroute("**/party_members"), "could not unblock requests")

		helpers.Ok(t, accept.Click(), "could not click Accept")
		helpers.Ok(t, asserter.Locator(failure).ToHaveCount(0), "expected the error message to be gone")
		helpers.Ok(t, asserter.Locator(accept).ToHaveCount(0), "expected the invitation to be gone")
		helpers.Ok(t, asserter.Locator(page.GetByText(partyName)).ToBeVisible(), "expected to be in the party")
		assertAcceptedCount(1)
	}
}

func testInviteThenSignUp(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		owner := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "santa@santa.com", Password: "anotherpassword", FirstName: "Santa", LastName: "Claus"})
		cfg := helpers.PartyConfig{NumMovies: 1, CurrentAccount: owner, CurrentUserOwns: true}
		acceptedName, acceptedID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, cfg)
		declinedName, declinedID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, cfg)
		helpers.LoginAs(t, page, owner)

		asserter := playwright.NewPlaywrightAssertions()
		openInvite := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Invite", Exact: playwright.Bool(true)})
		sendInvite := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Send Invite"})

		// An error is shown in the dialog, and is gone when the dialog is opened again.
		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, acceptedID))
		helpers.Ok(t, err, "could not goto party page")
		helpers.Ok(t, page.Route("**/invitations", func(route playwright.Route) { _ = route.Abort() }), "could not block requests")
		helpers.Ok(t, openInvite.Click(), "could not open the invite modal")
		helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "Buddy@Santa.com"}, page)
		helpers.Ok(t, sendInvite.Click(), "could not send the invite")
		inviteModal := page.Locator("#inviteModal")
		helpers.Ok(t, asserter.Locator(inviteModal.GetByRole("alert")).ToHaveText("Something went wrong, please try again."), "expected an error in the dialog")
		helpers.Ok(t, inviteModal.Locator(".modal-header .btn-close").Click(), "could not close the invite modal")
		helpers.Ok(t, asserter.Locator(inviteModal).ToBeHidden(), "expected the invite modal to close")
		helpers.Ok(t, openInvite.Click(), "could not open the invite modal again")
		helpers.Ok(t, asserter.Locator(sendInvite).ToBeVisible(), "expected the invite modal")
		helpers.Ok(t, asserter.Locator(page.Locator("#htmx-error")).ToHaveCount(0), "expected the error to be gone")
		helpers.Ok(t, page.Unroute("**/invitations"), "could not unblock requests")

		for partyID, partyName := range map[int]string{acceptedID: acceptedName, declinedID: declinedName} {
			_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID))
			helpers.Ok(t, err, "could not goto party page")
			helpers.Ok(t, openInvite.Click(), "could not open the invite modal")
			helpers.Ok(t, asserter.Locator(page.GetByText("They'll see the invitation when they log in or sign up with this address.")).ToBeVisible(), "expected an explanation")
			helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "Buddy@Santa.com"}, page)
			helpers.Ok(t, sendInvite.Click(), "could not send the invite")
			dialog := page.GetByRole("dialog", playwright.PageGetByRoleOptions{Name: "Invite to " + partyName, Exact: playwright.Bool(true)})
			helpers.Ok(t, asserter.Locator(dialog.Locator("#invite-modal-body").GetByText("Buddy@Santa.com")).ToBeVisible(), "expected the pending invite in the dialog, which still has its name")
		}

		buddy := helpers.NewIsolatedPage(t, page)
		buddy.OnDialog(func(dialog playwright.Dialog) { _ = dialog.Accept() })
		_, err = buddy.Goto(fmt.Sprintf("http://localhost:%s/signup", appPort))
		helpers.Ok(t, err, "could not goto signup page")
		helpers.FillInField(t, helpers.FormField{Label: "First Name", Value: "Buddy"}, buddy)
		helpers.FillInField(t, helpers.FormField{Label: "Last Name", Value: "TheElf"}, buddy)
		helpers.FillInField(t, helpers.FormField{Label: "Email", Value: "buddy@santa.com"}, buddy)
		helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "1Password"}, buddy)
		helpers.Ok(t, buddy.Locator("button:has-text('Create Account')").Click(), "could not create the account")

		helpers.Ok(t, asserter.Locator(buddy.GetByText("Successfully signed up! Please log in.")).ToBeVisible(), "expected to be signed up")
		helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "buddy@santa.com"}, buddy)
		helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "1Password"}, buddy)
		helpers.Ok(t, buddy.Locator("button:has-text('Sign In')").Click(), "could not log in")
		helpers.Ok(t, asserter.Page(buddy).ToHaveURL(regexp.MustCompile(`/profile`)), "expected to be logged in")

		_, err = buddy.Goto(fmt.Sprintf("http://localhost:%s/parties", appPort))
		helpers.Ok(t, err, "could not goto parties page")
		card := func(partyName string) playwright.Locator {
			return buddy.Locator(".party-card").Filter(playwright.LocatorFilterOptions{HasText: partyName})
		}
		button := func(partyName, name string) playwright.Locator {
			return card(partyName).GetByRole("button", playwright.LocatorGetByRoleOptions{Name: name})
		}
		helpers.Ok(t, asserter.Locator(button(acceptedName, "Accept")).ToHaveCount(1), "expected the first invitation")
		helpers.Ok(t, asserter.Locator(button(declinedName, "Decline")).ToHaveCount(1), "expected the second invitation")

		helpers.Ok(t, button(declinedName, "Decline").Click(), "could not decline")
		helpers.Ok(t, asserter.Locator(card(declinedName)).ToHaveCount(0), "expected the declined invitation to be gone")
		helpers.ExpectHtmxSettled(t, buddy)
		helpers.Ok(t, button(acceptedName, "Accept").Click(), "could not accept")
		helpers.Ok(t, asserter.Locator(card(acceptedName).GetByRole("link", playwright.LocatorGetByRoleOptions{Name: "View Party"})).ToBeVisible(), "expected to be in the party")
	}
}

// testInviteLink lets the owner share the link, and someone without an account join with it.
func testInviteLink(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		owner := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "santa@santa.com", Password: "anotherpassword", FirstName: "Santa", LastName: "Claus"})
		partyName, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMovies: 1, CurrentAccount: owner, CurrentUserOwns: true})
		helpers.LoginAs(t, page, owner)
		helpers.Ok(t, page.Context().GrantPermissions([]string{"clipboard-read", "clipboard-write"}), "could not allow using the clipboard")

		asserter := playwright.NewPlaywrightAssertions()
		partyURL := fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID)
		_, err := page.Goto(partyURL + "#inviteModal")
		helpers.Ok(t, err, "could not goto party page")
		dialog := page.GetByRole("dialog")
		button := func(name string) playwright.Locator {
			return dialog.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: name})
		}
		address := dialog.GetByLabel("Invite Link", playwright.LocatorGetByLabelOptions{Exact: playwright.Bool(true)})
		status := dialog.Locator("#inviteLinkStatus")
		linkRegex := regexp.MustCompile(fmt.Sprintf(`^http://localhost:%s/join\?token=\w{26}$`, appPort))

		helpers.Ok(t, button("Create Invite Link").Click(), "could not create the link")
		helpers.Ok(t, asserter.Locator(address).ToHaveValue(linkRegex), "expected the whole link")
		helpers.Ok(t, asserter.Locator(address).ToBeFocused(), "expected the focus to move to the link")
		oldLink, err := address.InputValue()
		helpers.Ok(t, err, "could not read the link")

		// Inviting someone by email replaces the other part of the dialog.
		helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "rudolph@santa.com"}, page)
		helpers.Ok(t, button("Send Invite").Click(), "could not send the invite")
		helpers.Ok(t, asserter.Locator(dialog.Locator("#invite-modal-body").GetByText("rudolph@santa.com")).ToBeVisible(), "expected the pending invite")
		helpers.Ok(t, asserter.Locator(address).ToHaveValue(oldLink), "expected the link to stay")
		helpers.ExpectHtmxSettled(t, page)

		page.Once("dialog", func(confirm playwright.Dialog) { _ = confirm.Accept() })
		helpers.Ok(t, button("Reset Link").Click(), "could not reset the link")
		helpers.Ok(t, asserter.Locator(status).ToHaveText("This is the new link. The old one no longer works."), "expected a confirmation")
		helpers.Ok(t, asserter.Locator(address).ToHaveValue(linkRegex), "expected the whole new link")
		helpers.Ok(t, asserter.Locator(address).ToBeFocused(), "expected the focus to move to the new link")
		link, err := address.InputValue()
		helpers.Ok(t, err, "could not read the new link")
		helpers.Assert(t, link != oldLink, "expected a new link")

		// The browser only has navigator.clipboard with HTTPS and on localhost.
		_, err = page.Evaluate(`() => { window.realClipboard = navigator.clipboard }`)
		helpers.Ok(t, err, "could not keep the clipboard")
		for _, prepare := range []string{
			`() => {}`,
			`() => Object.defineProperty(navigator, 'clipboard', { value: undefined })`,
		} {
			_, err = page.Evaluate(`() => realClipboard.writeText('something else')`)
			helpers.Ok(t, err, "could not fill the clipboard")
			_, err = page.Evaluate(prepare)
			helpers.Ok(t, err, "could not change the clipboard")
			helpers.Ok(t, button("Copy Link").Click(), "could not copy the link")
			helpers.Ok(t, asserter.Locator(status).ToHaveText("Link copied"), "expected a confirmation")
			copied, err := page.Evaluate(`() => realClipboard.readText()`)
			helpers.Ok(t, err, "could not read the clipboard")
			helpers.Equals(t, any(link), copied)
			_, err = page.Evaluate(`() => { document.getElementById('inviteLinkStatus').textContent = '' }`)
			helpers.Ok(t, err, "could not clear the confirmation")
		}

		buddy := helpers.NewIsolatedPage(t, page)
		_, err = buddy.Goto(oldLink)
		helpers.Ok(t, err, "could not open the old link")
		helpers.Ok(t, asserter.Locator(buddy.GetByRole("heading", playwright.PageGetByRoleOptions{Name: "This invite link doesn't work"})).ToBeVisible(), "expected the old link not to work")

		partyHeading := buddy.GetByRole("heading", playwright.PageGetByRoleOptions{Name: partyName, Exact: playwright.Bool(true)})
		_, err = buddy.Goto(link)
		helpers.Ok(t, err, "could not open the link")
		helpers.Ok(t, asserter.Locator(partyHeading).ToBeVisible(), "expected the name of the party")
		helpers.Ok(t, buddy.GetByRole("main").GetByRole("link", playwright.LocatorGetByRoleOptions{Name: "Sign Up"}).Click(), "could not go to the signup page")
		helpers.FillInField(t, helpers.FormField{Label: "First Name", Value: "Buddy"}, buddy)
		helpers.FillInField(t, helpers.FormField{Label: "Last Name", Value: "TheElf"}, buddy)
		helpers.FillInField(t, helpers.FormField{Label: "Email", Value: "buddy@santa.com"}, buddy)
		helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "1Password"}, buddy)
		helpers.Ok(t, buddy.Locator("button:has-text('Create Account')").Click(), "could not create the account")
		helpers.Ok(t, asserter.Locator(buddy.GetByText("Successfully signed up! Please log in.")).ToBeVisible(), "expected to be signed up")
		helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "buddy@santa.com"}, buddy)
		helpers.FillInField(t, helpers.FormField{Label: "Password", Value: "1Password"}, buddy)
		helpers.Ok(t, buddy.Locator("button:has-text('Sign In')").Click(), "could not log in")

		helpers.Ok(t, asserter.Page(buddy).ToHaveURL(link), "expected to be back at the link")
		helpers.Ok(t, asserter.Locator(partyHeading).ToBeVisible(), "expected the name of the party")
		helpers.Ok(t, buddy.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Join Party"}).Click(), "could not join")
		helpers.Ok(t, asserter.Page(buddy).ToHaveURL(partyURL), "expected the party page")
		helpers.InfoFlashMessageShouldBe(t, buddy, asserter, fmt.Sprintf("You joined %s!", partyName))
		helpers.Ok(t, asserter.Locator(buddy.GetByRole("heading", playwright.PageGetByRoleOptions{Name: "Buddy TheElf"})).ToBeVisible(), "expected to be a member")
	}
}

// testRemoveMember uses two browsers, one of the owner and one of the member who is removed. Its output has no names,
// emails or invite links, see redactError.
func testRevokeInvitation(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		owner := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "santa@santa.com", Password: "anotherpassword", FirstName: "Santa", LastName: "Claus"})
		invited := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		partyName, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{CurrentAccount: owner, CurrentUserOwns: true})
		longEmail := strings.Repeat("jovie", 16) + "@santa.com"
		_, err := testConn.Exec(ctx, `INSERT INTO invitations (id_party, email, id_profile, created_at) VALUES ($1, $2, $3, now() - interval '1 day'), ($1, $4, NULL, now())`,
			partyID, invited.Email, invited.ProfileID, longEmail)
		helpers.Ok(t, err, "could not insert the invitations")

		helpers.LoginAs(t, page, owner)
		invitedPage := helpers.NewIsolatedPage(t, page)
		helpers.LoginAs(t, invitedPage, invited)
		asserter := playwright.NewPlaywrightAssertions()
		partiesURL := fmt.Sprintf("http://localhost:%s/parties", appPort)
		card := invitedPage.Locator(".party-card").Filter(playwright.LocatorFilterOptions{HasText: partyName})
		accept := card.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Accept"})
		_, err = invitedPage.Goto(partiesURL)
		helpers.Ok(t, err, "could not goto parties page")
		helpers.Ok(t, asserter.Locator(accept).ToBeVisible(), "expected the invitation")

		size := *page.ViewportSize() // A copy, because resizing changes the original
		t.Cleanup(func() { _ = page.SetViewportSize(size.Width, size.Height) })
		_, err = page.Goto(fmt.Sprintf("%s/%d#inviteModal", partiesURL, partyID))
		helpers.Ok(t, err, "could not goto party page")
		dialog := page.Locator("#inviteModal")
		pending := dialog.Locator("#pending-invites")
		status := dialog.Locator("#inviteStatus")
		heading := pending.GetByRole("heading", playwright.LocatorGetByRoleOptions{Name: "Pending Invites"})
		revoke := func(email string) playwright.Locator {
			return dialog.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Revoke invitation for " + email, Exact: playwright.Bool(true)})
		}
		helpers.Ok(t, asserter.Locator(dialog).ToBeFocused(), "expected the focus on the dialog")
		for _, width := range []int{320, 390} {
			helpers.Ok(t, page.SetViewportSize(width, 844), "could not resize page")
			expectContentInside(t, page, "#inviteModal .modal-content", 1)
			helpers.Ok(t, asserter.Locator(revoke(longEmail)).ToBeInViewport(playwright.LocatorAssertionsToBeInViewportOptions{Ratio: playwright.Float(1)}), "expected the whole button at %dpx", width)
		}

		// The browser would not submit the form with this text.
		email := dialog.GetByLabel("Email Address")
		helpers.Ok(t, email.Fill("not an email"), "could not enter the text")

		// Set from the playwright goroutine
		var requests atomic.Int32
		page.OnRequest(func(r playwright.Request) {
			if strings.HasSuffix(r.URL(), "/revoke") {
				requests.Add(1)
			}
		})
		page.Once("dialog", func(confirm playwright.Dialog) { _ = confirm.Dismiss() })
		helpers.Ok(t, revoke(invited.Email).Click(), "could not click the button")
		// A request would be sent right after the click, so give it a moment.
		page.WaitForTimeout(300)
		helpers.Equals(t, int32(0), requests.Load())
		helpers.Ok(t, asserter.Locator(revoke(invited.Email)).ToBeVisible(), "expected the invitation to stay")

		revokeByKeyboard := func(email string) {
			t.Helper()
			page.Once("dialog", func(confirm playwright.Dialog) { _ = confirm.Accept() })
			helpers.Ok(t, revoke(email).Press("Enter"), "could not revoke the invitation")
			helpers.Ok(t, asserter.Locator(revoke(email)).ToHaveCount(0), "expected the invitation to be gone")
			helpers.ExpectHtmxSettled(t, page)
			helpers.Ok(t, asserter.Locator(heading).ToBeFocused(), "expected the focus on the heading")
		}
		revokeByKeyboard(invited.Email)
		helpers.Ok(t, asserter.Locator(status).ToHaveText("Revoked the invitation for "+invited.Email), "expected the status")
		helpers.Ok(t, asserter.Locator(revoke(longEmail)).ToBeVisible(), "expected the other invitation to stay")
		helpers.Ok(t, asserter.Locator(email).ToHaveValue("not an email"), "expected the text to stay")

		helpers.Ok(t, accept.Click(), "could not click the old button")
		helpers.Ok(t, asserter.Locator(invitedPage.GetByText("This invitation is no longer available.")).ToBeVisible(), "expected the invitation not to work")
		helpers.Ok(t, asserter.Locator(card).ToHaveCount(0), "expected the invitation to be gone")

		// As if it was declined or revoked in another tab.
		_, err = testConn.Exec(ctx, `DELETE FROM invitations WHERE id_party = $1`, partyID)
		helpers.Ok(t, err, "could not delete the invitation")
		revokeByKeyboard(longEmail)
		helpers.Ok(t, asserter.Locator(status.Locator(".alert")).ToBeInViewport(), "expected the status on screen")
		helpers.Ok(t, asserter.Locator(status).ToHaveText("This invitation was already gone. It may have been accepted, declined or revoked."), "expected the status")
		helpers.Ok(t, asserter.Locator(pending.GetByText("No pending invites.")).ToBeVisible(), "expected an empty list")
		helpers.Equals(t, int32(2), requests.Load())

		helpers.Ok(t, email.Fill(invited.Email), "could not enter the email")
		helpers.Ok(t, email.Press("Enter"), "could not send the invite")
		helpers.Ok(t, asserter.Locator(revoke(invited.Email)).ToBeVisible(), "expected the pending invite")
		_, err = invitedPage.Goto(partiesURL)
		helpers.Ok(t, err, "could not goto parties page")
		helpers.Ok(t, accept.Click(), "could not accept the new invitation")
		helpers.Ok(t, asserter.Locator(card.GetByRole("link", playwright.LocatorGetByRoleOptions{Name: "View Party"})).ToBeVisible(), "expected to be in the party")
	}
}

func testRemoveMember(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		owner := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "santa@santa.com", Password: "anotherpassword", FirstName: "Santa", LastName: "Claus"})
		member := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		gone := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "jovie@santa.com", Password: "anotherpassword", FirstName: "Jovie", LastName: "Singer"})
		partyName, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{CurrentAccount: owner, CurrentUserOwns: true})

		var secrets []string
		for _, account := range []helpers.TestAccountInfo{owner, member, gone} {
			secrets = append(secrets, account.Email, "<email>", account.FirstName, "<first name>", account.LastName, "<last name>")
		}
		redact := func(err error) error { return redactError(err, secrets) }

		exec := func(query string, args ...any) {
			t.Helper()
			_, err := testConn.Exec(ctx, query, args...)
			helpers.Ok(t, err, "failed to update the database")
		}
		exec(`INSERT INTO party_members (id_party, id_member) VALUES ($1, $2), ($1, $3)`, partyID, member.ProfileID, gone.ProfileID)
		const memberWatched, memberUnwatched, ownerUnwatched = "Arthur Christmas", "Home Alone", "Die Hard"
		addMovie := func(title string, idAddedBy int) int {
			idMovie := helpers.SeedMovie(ctx, t, testConn, title, 90)
			exec(`INSERT INTO party_movies (id_party, id_movie, id_added_by) VALUES ($1, $2, $3)`, partyID, idMovie, idAddedBy)
			return idMovie
		}
		idWatched := addMovie(memberWatched, member.ProfileID)
		exec(`UPDATE party_movies SET watch_status = 'watched', watch_date = now() WHERE id_party = $1 AND id_movie = $2`, partyID, idWatched)
		addMovie(memberUnwatched, member.ProfileID)
		addMovie(ownerUnwatched, owner.ProfileID)

		helpers.LoginAs(t, page, owner)
		memberPage := helpers.NewIsolatedPage(t, page)
		helpers.LoginAs(t, memberPage, member)

		asserter := playwright.NewPlaywrightAssertions()
		partiesURL := fmt.Sprintf("http://localhost:%s/parties", appPort)
		partyURL := fmt.Sprintf("%s/%d", partiesURL, partyID)
		exact := playwright.Bool(true)
		open := func(who string, p playwright.Page, url string, wantStatus int) {
			t.Helper()
			res, err := p.Goto(url)
			helpers.Ok(t, redact(err), "%s could not open a page of party %d", who, partyID)
			t.Logf("party %d: %s opened a page, status %d", partyID, who, res.Status())
			helpers.Equals(t, wantStatus, res.Status())
		}
		expectMovies := func(p playwright.Page, unwatched ...string) {
			t.Helper()
			helpers.Ok(t, redact(asserter.Locator(p.Locator("#unwatched-movies h6")).ToHaveText(unwatched)), "unexpected unwatched movies in party %d", partyID)
			history := p.Locator(".card").Filter(playwright.LocatorFilterOptions{Has: p.GetByRole("heading", playwright.PageGetByRoleOptions{Name: "Watch History"})})
			helpers.Ok(t, redact(asserter.Locator(history.Locator("h6")).ToHaveText([]string{memberWatched})), "unexpected watched movies in party %d", partyID)
		}
		expectMembers := func(text string) {
			t.Helper()
			helpers.Ok(t, redact(asserter.Locator(page.GetByText(text, playwright.PageGetByTextOptions{Exact: exact})).ToBeVisible()), "expected %s in party %d", text, partyID)
		}
		removeButton := func(account helpers.TestAccountInfo) playwright.Locator {
			return page.GetByRole("button", playwright.PageGetByRoleOptions{Name: fmt.Sprintf("Remove %s %s", account.FirstName, account.LastName), Exact: exact})
		}

		dialog := page.GetByRole("dialog")
		dialogButton := func(name string) playwright.Locator {
			return dialog.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: name})
		}
		address := dialog.GetByLabel("Invite Link", playwright.LocatorGetByLabelOptions{Exact: exact})
		openInviteDialog := func() {
			t.Helper()
			helpers.Ok(t, redact(page.GetByRole("link", playwright.PageGetByRoleOptions{Name: "Back to Party"}).Click()), "could not go back to party %d", partyID)
			helpers.Ok(t, redact(page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Invite", Exact: exact}).Click()), "could not open the invite dialog of party %d", partyID)
			helpers.Ok(t, redact(asserter.Locator(dialog).ToBeVisible()), "expected the invite dialog of party %d", partyID)
		}

		open("the owner", page, partyURL+"#inviteModal", 200)
		helpers.Ok(t, redact(dialogButton("Create Invite Link").Click()), "could not create the link")
		linkRegex := regexp.MustCompile(fmt.Sprintf(`^http://localhost:%s/join\?token=\w{26}$`, appPort))
		helpers.Ok(t, redact(asserter.Locator(address).ToHaveValue(linkRegex)), "expected the whole link")
		link, err := address.InputValue()
		helpers.Ok(t, redact(err), "could not read the link")
		_, token, _ := strings.Cut(link, "token=")
		secrets = append(secrets, token, "<token>")
		t.Logf("party %d: created the invite link", partyID)

		open("the member", memberPage, partyURL, 200)
		open("the owner", page, partyURL, 200)
		expectMembers("3 members")
		expectMovies(page, ownerUnwatched, memberUnwatched)

		open("the owner", page, partyURL+"/edit", 200)
		exec(`DELETE FROM party_members WHERE id_party = $1 AND id_member = $2`, partyID, gone.ProfileID)
		page.Once("dialog", func(confirm playwright.Dialog) { _ = confirm.Accept() })
		helpers.Ok(t, redact(removeButton(gone).Click()), "could not remove profile %d, which is already gone", gone.ProfileID)
		helpers.Ok(t, redact(asserter.Locator(page.Locator(".alert-danger")).ToHaveText("This person is no longer in the party. The invite link still works, so they could join again with it. To make it stop working, choose Invite on the party page and then Reset Link.")),
			"expected the message that profile %d is already gone", gone.ProfileID)
		helpers.Ok(t, redact(asserter.Page(page).ToHaveURL(partyURL+"/edit")), "expected the settings page")
		helpers.Ok(t, redact(asserter.Locator(removeButton(member)).ToBeVisible()), "expected profile %d to stay", member.ProfileID)
		helpers.Ok(t, redact(asserter.Locator(removeButton(gone)).ToHaveCount(0)), "expected the row of profile %d to be gone", gone.ProfileID)
		t.Logf("party %d: profile %d was already gone", partyID, gone.ProfileID)

		openInviteDialog()
		helpers.Ok(t, redact(asserter.Locator(address).ToHaveValue(linkRegex)), "expected the link to stay on")
		current, err := address.InputValue()
		helpers.Ok(t, redact(err), "could not read the link")
		helpers.Assert(t, current == link, "expected party %d to keep the same link", partyID)
		helpers.Ok(t, redact(asserter.Locator(dialogButton("Reset Link")).ToBeVisible()), "expected the button that the message names")
		t.Logf("party %d: the invite link is still the same", partyID)

		open("the owner", page, partyURL+"/edit", 200)
		// Set from the playwright goroutine
		var removals, dismissed atomic.Int32
		page.OnRequest(func(r playwright.Request) {
			if strings.HasSuffix(r.URL(), "/remove") {
				removals.Add(1)
			}
		})
		page.Once("dialog", func(confirm playwright.Dialog) {
			dismissed.Add(1)
			_ = confirm.Dismiss()
		})
		helpers.Ok(t, redact(removeButton(member).Click()), "could not click the button of profile %d", member.ProfileID)
		// A request would be sent right after the click, so give it a moment.
		page.WaitForTimeout(300)
		helpers.Equals(t, int32(1), dismissed.Load())
		helpers.Equals(t, int32(0), removals.Load())
		helpers.Ok(t, redact(asserter.Locator(removeButton(member)).ToBeVisible()), "expected the row of profile %d to stay", member.ProfileID)
		var memberships int
		err = testConn.QueryRow(ctx, `SELECT count(*) FROM party_members WHERE id_party = $1 AND id_member = $2`, partyID, member.ProfileID).Scan(&memberships)
		helpers.Ok(t, err, "failed to count memberships")
		helpers.Equals(t, 1, memberships)
		t.Logf("party %d: dismissing the confirmation kept profile %d", partyID, member.ProfileID)

		page.Once("dialog", func(confirm playwright.Dialog) { _ = confirm.Accept() })
		helpers.Ok(t, redact(removeButton(member).Click()), "could not remove profile %d", member.ProfileID)
		helpers.Ok(t, redact(asserter.Locator(page.Locator(".alert-primary")).ToHaveText(fmt.Sprintf("%s %s was removed from the party. The old invite link no longer works.", member.FirstName, member.LastName))),
			"expected the message that profile %d was removed", member.ProfileID)
		helpers.Ok(t, redact(asserter.Page(page).ToHaveURL(partyURL+"/edit")), "expected the settings page")
		helpers.Ok(t, redact(asserter.Locator(page.GetByText("Nobody else has joined yet.")).ToBeVisible()), "expected only the owner in party %d", partyID)
		helpers.Ok(t, redact(asserter.Locator(removeButton(member)).ToHaveCount(0)), "expected the row of profile %d to be gone", member.ProfileID)
		helpers.Equals(t, int32(1), removals.Load())
		t.Logf("party %d: removed profile %d", partyID, member.ProfileID)

		openInviteDialog()
		helpers.Ok(t, redact(asserter.Locator(dialogButton("Create Invite Link")).ToBeVisible()), "expected the link to be off")
		helpers.Ok(t, redact(asserter.Locator(address).ToHaveCount(0)), "expected the old link to be gone")
		expectMembers("1 member")
		expectMovies(page, ownerUnwatched)
		t.Logf("party %d: the party page no longer has profile %d, their unwatched movie or the link", partyID, member.ProfileID)

		open("the removed member", memberPage, partyURL, 404)
		helpers.Ok(t, redact(asserter.Locator(memberPage.GetByText("This scene didn't make the final cut")).ToBeVisible()), "expected the 404 page")
		open("the removed member", memberPage, partiesURL, 200)
		helpers.Ok(t, redact(asserter.Locator(memberPage.GetByText("You're not in any parties yet.")).ToBeVisible()), "expected profile %d to have no party", member.ProfileID)
		card := memberPage.Locator(".party-card").Filter(playwright.LocatorFilterOptions{HasText: partyName})
		helpers.Ok(t, redact(asserter.Locator(card).ToHaveCount(0)), "expected no card for party %d", partyID)
		helpers.Ok(t, redact(memberPage.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Notifications"}).Click()), "could not open the notifications")
		notification := memberPage.Locator("#notifications-list").GetByText("You were removed from "+partyName, playwright.LocatorGetByTextOptions{Exact: exact})
		helpers.Ok(t, redact(asserter.Locator(notification).ToBeVisible()), "expected profile %d to be notified", member.ProfileID)
		t.Logf("party %d: profile %d has no card for it, and was notified", partyID, member.ProfileID)
		open("the removed member", memberPage, link, 404)
		helpers.Ok(t, redact(asserter.Locator(memberPage.GetByRole("heading", playwright.PageGetByRoleOptions{Name: "This invite link doesn't work"})).ToBeVisible()), "expected the old link not to work")

		helpers.Ok(t, redact(dialog.GetByLabel("Email Address").Fill(member.Email)), "could not enter the email")
		helpers.Ok(t, redact(dialogButton("Send Invite").Click()), "could not send the invite")
		helpers.Ok(t, redact(asserter.Locator(dialog.Locator("#invite-modal-body").GetByText(member.Email)).ToBeVisible()), "expected the pending invite")
		t.Logf("party %d: invited profile %d again", partyID, member.ProfileID)

		open("the invited person", memberPage, partiesURL, 200)
		helpers.Ok(t, redact(card.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Accept"}).Click()), "could not accept the invitation")
		helpers.Ok(t, redact(asserter.Locator(card.GetByRole("link", playwright.LocatorGetByRoleOptions{Name: "View Party"})).ToBeVisible()), "expected profile %d to be in party %d", member.ProfileID, partyID)
		open("the member", memberPage, partyURL, 200)
		expectMovies(memberPage, ownerUnwatched)
		t.Logf("party %d: profile %d is back, without their unwatched movie", partyID, member.ProfileID)
	}
}

// testLeaveParty checks a member leaving, which keeps the invite link, and joining again with it. Its output has no names,
// emails or invite links, see redactError.
func testLeaveParty(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		member := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		// The other member owns the party and adds the first movie, and the current user adds the second.
		partyName, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMembers: 1, NumMovies: 2, CurrentAccount: member})
		const ownerMovie, memberMovie = "Movie 0", "Movie 1"

		const token = "abcdefghijklmnopqrstuvwxyz"
		_, err := testConn.Exec(ctx, `UPDATE parties SET invite_token = $1 WHERE id_party = $2`, token, partyID)
		helpers.Ok(t, err, "failed to create the invite link")
		var ownerID int
		err = testConn.QueryRow(ctx, `SELECT id_owner FROM parties WHERE id_party = $1`, partyID).Scan(&ownerID)
		helpers.Ok(t, err, "failed to get the owner")
		helpers.Assert(t, ownerID != member.ProfileID, "expected profile %d not to own party %d", member.ProfileID, partyID)
		t.Logf("party %d: owned by profile %d, with profile %d as a member", partyID, ownerID, member.ProfileID)

		redact := func(err error) error {
			return redactError(err, []string{
				member.Email, "<email>", member.FirstName, "<first name>", member.LastName, "<last name>",
				"Random LastName", "<owner>", partyName, "<party>", token, "<token>",
			})
		}
		expectCount := func(want int, what, query string, args ...any) {
			t.Helper()
			var got int
			helpers.Ok(t, testConn.QueryRow(ctx, query, args...).Scan(&got), "failed to count %s", what)
			helpers.Assert(t, got == want, "party %d: expected %d %s, got %d", partyID, want, what, got)
		}
		expectMemberships := func(want int) {
			t.Helper()
			expectCount(want, "memberships of the person", `SELECT count(*) FROM party_members WHERE id_party = $1 AND id_member = $2`, partyID, member.ProfileID)
		}
		expectMovies := func(want int, idAddedBy int) {
			t.Helper()
			expectCount(want, fmt.Sprintf("movies of profile %d", idAddedBy), `SELECT count(*) FROM party_movies WHERE id_party = $1 AND id_added_by = $2`, partyID, idAddedBy)
		}

		asserter := playwright.NewPlaywrightAssertions()
		baseURL := "http://localhost:" + appPort
		partiesURL := baseURL + "/parties"
		partyURL := fmt.Sprintf("%s/%d", partiesURL, partyID)
		open := func(what, url string, wantStatus int) {
			t.Helper()
			res, err := page.Goto(url)
			helpers.Ok(t, redact(err), "could not open %s of party %d", what, partyID)
			t.Logf("party %d: profile %d opened %s, status %d", partyID, member.ProfileID, what, res.Status())
			helpers.Equals(t, wantStatus, res.Status())
		}
		leave := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Leave Party", Exact: playwright.Bool(true)})
		unwatched := page.Locator("#unwatched-movies h6")

		helpers.LoginAs(t, page, member)
		open("the party page", partyURL, 200)
		helpers.Ok(t, redact(asserter.Locator(leave).ToBeVisible()), "expected the button to leave party %d", partyID)
		helpers.Ok(t, redact(asserter.Locator(page.GetByText("Party Settings")).ToHaveCount(0)), "expected no settings for a member of party %d", partyID)
		helpers.Ok(t, redact(asserter.Locator(unwatched.Filter(playwright.LocatorFilterOptions{HasText: memberMovie})).ToBeVisible()), "expected the movie of profile %d", member.ProfileID)
		expectButtonBelowNameOnPhones(t, page, "Leave Party")
		expectMovies(1, member.ProfileID)
		expectMovies(1, ownerID)
		t.Logf("party %d: the button fits beside or below the name", partyID)

		dismissed := make(chan error, 1) // Sent from the playwright goroutine
		page.Once("dialog", func(confirm playwright.Dialog) { dismissed <- confirm.Dismiss() })
		helpers.Ok(t, redact(leave.Click()), "could not click the button to leave party %d", partyID)
		select {
		case err := <-dismissed:
			helpers.Ok(t, redact(err), "could not dismiss the confirmation")
		case <-time.After(5 * time.Second):
			t.Fatalf("party %d: expected a confirmation", partyID)
		}
		// A request would be sent right after the dismissal, so give it a moment.
		page.WaitForTimeout(300)
		helpers.Ok(t, redact(asserter.Page(page).ToHaveURL(partyURL)), "expected the page of party %d to stay open", partyID)
		helpers.Ok(t, redact(asserter.Locator(leave).ToBeVisible()), "expected the button to leave party %d to stay", partyID)
		expectMemberships(1)
		t.Logf("party %d: dismissing the confirmation kept profile %d", partyID, member.ProfileID)

		page.Once("dialog", func(confirm playwright.Dialog) { _ = confirm.Accept() })
		helpers.Ok(t, redact(leave.Click()), "could not leave party %d", partyID)
		helpers.Ok(t, redact(asserter.Page(page).ToHaveURL(partiesURL+"/")), "expected the party list")
		helpers.Ok(t, redact(asserter.Locator(page.Locator(".alert-primary")).ToHaveText(fmt.Sprintf("You left %s.", partyName))), "expected the message that profile %d left", member.ProfileID)
		helpers.Ok(t, redact(asserter.Locator(page.Locator(".party-card")).ToHaveCount(0)), "expected no card for party %d", partyID)
		t.Logf("party %d: profile %d left", partyID, member.ProfileID)

		expectMemberships(0)
		expectMovies(0, member.ProfileID)
		expectMovies(1, ownerID)
		expectCount(1, "notifications of the owner", `SELECT count(*) FROM notifications WHERE id_profile = $1`, ownerID)
		expectCount(0, "notifications of the person who left", `SELECT count(*) FROM notifications WHERE id_profile = $1`, member.ProfileID)
		t.Logf("party %d: the database has the owner's movie and notification, and nothing of profile %d", partyID, member.ProfileID)

		open("the party page", partyURL, 404)
		helpers.Ok(t, redact(asserter.Locator(page.GetByText("This scene didn't make the final cut")).ToBeVisible()), "expected the 404 page")

		open("the invite link", baseURL+"/join?token="+token, 200)
		helpers.Ok(t, redact(page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Join Party"}).Click()), "could not join party %d again", partyID)
		helpers.Ok(t, redact(asserter.Page(page).ToHaveURL(partyURL)), "expected the page of party %d", partyID)
		helpers.Ok(t, redact(asserter.Locator(leave).ToBeVisible()), "expected profile %d to be a member again", member.ProfileID)
		helpers.Ok(t, redact(asserter.Locator(unwatched).ToHaveText([]string{ownerMovie})), "expected only the owner's movie in party %d", partyID)
		expectMemberships(1)
		t.Logf("party %d: profile %d joined again, without their old movie", partyID, member.ProfileID)
	}
}

// redactError takes secrets, which are pairs of a text and its replacement, out of an error of playwright, which quotes
// locators, addresses and the text of the page.
func redactError(err error, secrets []string) error {
	if err == nil {
		return nil
	}
	return errors.New(strings.NewReplacer(secrets...).Replace(err.Error()))
}

// testFocusAfterInvite checks that the keyboard focus is in the email field after each answer, which replaces the form, and
// that screen readers are told about a sent invite.
func testFocusAfterInvite(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		owner := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "santa@santa.com", Password: "anotherpassword", FirstName: "Santa", LastName: "Claus"})
		_, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMovies: 1, CurrentAccount: owner, CurrentUserOwns: true})
		helpers.LoginAs(t, page, owner)

		// The database refuses this email, which is an error that the server does not expect.
		_, err := testConn.Exec(ctx, `ALTER TABLE invitations ADD CONSTRAINT refuse_grinch CHECK (email <> 'grinch@santa.com')`)
		helpers.Ok(t, err, "could not add the constraint")
		t.Cleanup(func() {
			_, err := testConn.Exec(ctx, `ALTER TABLE invitations DROP CONSTRAINT refuse_grinch`)
			helpers.Ok(t, err, "could not remove the constraint")
		})

		asserter := playwright.NewPlaywrightAssertions()
		_, err = page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID))
		helpers.Ok(t, err, "could not goto party page")
		openInvite := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Invite", Exact: playwright.Bool(true)})
		dialog := page.Locator("#inviteModal")
		body := dialog.Locator("#invite-modal-body")
		email := dialog.GetByLabel("Email Address")
		send := dialog.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Send Invite"})
		helpers.Ok(t, openInvite.Click(), "could not open the invite modal")
		helpers.Ok(t, asserter.Locator(dialog).ToBeFocused(), "expected the focus on the dialog")

		// Screen readers only announce the text reliably if it is put into an element that was already there.
		status := dialog.Locator("#inviteStatus")
		helpers.Ok(t, asserter.Locator(status).ToHaveRole(*playwright.AriaRoleStatus), "expected a live region")
		notice := status.Locator(".alert") // Everything else in the status is only for screen readers.
		_, err = status.Evaluate("status => status.dataset.original = 'true'", nil)
		helpers.Ok(t, err, "could not mark the status")

		submit := map[string]func() error{
			"button": func() error {
				if err := send.Focus(); err != nil {
					return err
				}
				return page.Keyboard().Press("Space")
			},
			"enter": func() error { return email.Press("Enter") },
		}
		for _, tc := range []struct{ name, email, message, status string }{
			{"success", "buddy@santa.com", "buddy@santa.com", "Invited buddy@santa.com"},
			{"invited again", "buddy@santa.com", "buddy@santa.com", "buddy@santa.com is already invited"},
			{"empty", "", "Email is required", ""},
			{"malformed", "buddy", "Enter a valid email address, like name@example.com", ""},
			{"already in the party", "santa@santa.com", "This person is already in the party", ""},
			{"general error", "grinch@santa.com", "There was an error inviting this member, try again.", ""},
		} {
			for key, submitForm := range submit {
				t.Run(tc.name+" with "+key, func(t *testing.T) {
					if tc.name == "success" {
						_, err := testConn.Exec(ctx, `DELETE FROM invitations WHERE id_party = $1`, partyID)
						helpers.Ok(t, err, "could not delete the earlier invite")
					}
					_, err := body.Evaluate("body => body.dataset.old = 'true'", nil)
					helpers.Ok(t, err, "could not mark the old form")
					helpers.Ok(t, email.Fill(tc.email), "could not enter the email")
					helpers.Ok(t, submitForm(), "could not send the invite")
					helpers.Ok(t, asserter.Locator(dialog.Locator("[data-old]")).ToHaveCount(0), "expected a new form")
					helpers.Ok(t, asserter.Locator(body.GetByText(tc.message).First()).ToBeVisible(), "expected %q", tc.message)
					helpers.ExpectHtmxSettled(t, page)
					helpers.Ok(t, asserter.Locator(email).ToBeFocused(), "expected the focus in the email field")
					helpers.Ok(t, asserter.Locator(status).ToHaveText(tc.status), "expected the status %q", tc.status)
					helpers.Ok(t, asserter.Locator(status).ToHaveAttribute("data-original", "true"), "expected the same live region")
					notices := 0
					if tc.name == "invited again" {
						notices = 1
						helpers.Ok(t, asserter.Locator(notice).ToHaveText(tc.status), "expected the status on screen")
						helpers.Ok(t, asserter.Locator(notice).ToBeInViewport(), "expected the status on screen")
					}
					helpers.Ok(t, asserter.Locator(notice).ToHaveCount(notices), "expected %d visible messages", notices)
					helpers.Ok(t, asserter.Locator(body.GetByText("buddy@santa.com")).ToHaveCount(1), "expected one pending invite")
				})
			}
		}

		inviteAgain := func() {
			t.Helper()
			helpers.Ok(t, email.Fill("buddy@santa.com"), "could not enter the email")
			helpers.Ok(t, email.Press("Enter"), "could not send the invite")
			helpers.Ok(t, asserter.Locator(notice).ToBeVisible(), "expected the status on screen")
			helpers.ExpectHtmxSettled(t, page)
		}

		// The message is about the last invite, so it also goes away if the next one gets no response.
		inviteAgain()
		helpers.Ok(t, page.Route("**/invitations", func(route playwright.Route) { _ = route.Abort() }), "could not block requests")
		helpers.Ok(t, email.Fill("elf@santa.com"), "could not enter the email")
		helpers.Ok(t, email.Press("Enter"), "could not send the invite")
		helpers.Ok(t, asserter.Locator(dialog.GetByRole("alert")).ToHaveText("Something went wrong, please try again."), "expected an error")
		helpers.Ok(t, asserter.Locator(status).ToBeEmpty(), "expected no old message")
		helpers.Ok(t, page.Unroute("**/invitations"), "could not allow requests")
		inviteAgain()

		// The dialog still keeps the focus inside.
		helpers.Ok(t, dialog.Locator(".modal-header .btn-close").Press("Shift+Tab"), "could not move the focus")
		helpers.Ok(t, asserter.Locator(dialog.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Create Invite Link"})).ToBeFocused(), "expected the focus to go from the first to the last button")

		// Opening the dialog again focuses the dialog, like the first time.
		helpers.Ok(t, page.Keyboard().Press("Escape"), "could not close the invite modal")
		helpers.Ok(t, asserter.Locator(openInvite).ToBeFocused(), "expected the focus on the button that opens the dialog")
		helpers.Ok(t, openInvite.Click(), "could not open the invite modal again")
		helpers.Ok(t, asserter.Locator(dialog).ToBeFocused(), "expected the focus on the dialog")
		helpers.Ok(t, asserter.Locator(status).ToBeEmpty(), "expected no old message")
	}
}

// Closing an alert removes the focused button, so the focus has to go somewhere else.
func testFocusAfterClosingAlert(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		owner := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "santa@santa.com", Password: "anotherpassword", FirstName: "Santa", LastName: "Claus"})
		_, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMovies: 1, CurrentAccount: owner, CurrentUserOwns: true})
		helpers.LoginAs(t, page, owner)

		asserter := playwright.NewPlaywrightAssertions()
		open := func(t *testing.T, path string) {
			t.Helper()
			_, err := page.Goto(fmt.Sprintf("http://localhost:%s%s", appPort, path))
			helpers.Ok(t, err, "could not goto %s", path)
		}
		abort := func(t *testing.T, url string) {
			t.Helper()
			helpers.Ok(t, page.Route(url, func(route playwright.Route) { _ = route.Abort() }), "could not block requests")
			t.Cleanup(func() { _ = page.Unroute(url) })
		}
		main := page.Locator("main")
		dialog := page.Locator("#inviteModal")
		openDialog := func(t *testing.T) {
			t.Helper()
			open(t, fmt.Sprintf("/parties/%d", partyID))
			helpers.Ok(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Invite", Exact: playwright.Bool(true)}).Click(), "could not open the invite modal")
			helpers.Ok(t, asserter.Locator(dialog).ToBeFocused(), "expected the dialog to open")
		}
		sendInvite := func(t *testing.T) {
			t.Helper()
			email := dialog.GetByLabel("Email Address")
			helpers.Ok(t, email.Fill("buddy@santa.com"), "could not enter the email")
			helpers.Ok(t, email.Press("Enter"), "could not send the invite")
		}
		inviteWithoutTable := func(t *testing.T) {
			t.Helper()
			openDialog(t)
			_, err := testConn.Exec(ctx, `ALTER TABLE invitations RENAME TO invitations_gone`)
			helpers.Ok(t, err, "failed to break the database")
			t.Cleanup(func() {
				_, err := testConn.Exec(ctx, `ALTER TABLE invitations_gone RENAME TO invitations`)
				helpers.Ok(t, err, "failed to repair the database")
			})
			sendInvite(t)
			helpers.Ok(t, asserter.Locator(dialog.GetByRole("alert")).ToHaveCount(2), "expected both errors")
			helpers.ExpectHtmxSettled(t, page)
		}

		for _, tc := range []struct {
			name, message string
			show          func(t *testing.T)
			focused       playwright.Locator
			// Clicking an alert near the top and removing it both move the page, with or without the focus.
			pageMoves bool
		}{
			{"flash message", "Could not find the requested movie in the database, try again", func(t *testing.T) { open(t, "/movies/999999") }, main, true},
			{"failed request on the page", "Something went wrong, please try again.", func(t *testing.T) {
				open(t, "/movies")
				abort(t, "**/movies?**")
				helpers.Ok(t, page.GetByLabel("Search", playwright.PageGetByLabelOptions{Exact: playwright.Bool(true)}).PressSequentially("a"), "could not type")
			}, main, false},
			{"failed request in a dialog", "Something went wrong, please try again.", func(t *testing.T) {
				openDialog(t)
				abort(t, "**/invitations")
				sendInvite(t)
			}, dialog, false},
			{"failed invite", "There was an error inviting this member, try again.", inviteWithoutTable, dialog, false},
			{"failed list of invites", "There was an error loading pending invites.", inviteWithoutTable, dialog, false},
		} {
			for key, press := range map[string]func(playwright.Locator) error{
				"mouse":    func(button playwright.Locator) error { return button.Click() },
				"keyboard": func(button playwright.Locator) error { return button.Press("Enter") },
			} {
				t.Run(tc.name+" with "+key, func(t *testing.T) {
					tc.show(t)
					alert := page.GetByRole("alert").Filter(playwright.LocatorFilterOptions{HasText: tc.message})
					helpers.Ok(t, asserter.Locator(alert).ToBeVisible(), "expected the alert")
					// The page must not jump to the element that gets the focus.
					_, err := page.Evaluate(`() => { document.body.style.paddingBottom = '2000px'; window.scrollTo({ top: 60, behavior: 'instant' }) }`)
					helpers.Ok(t, err, "could not scroll")

					helpers.Ok(t, press(alert.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Close"})), "could not close the alert")
					helpers.Ok(t, asserter.Locator(alert).ToHaveCount(0), "expected the alert to be gone")
					helpers.Ok(t, asserter.Locator(tc.focused).ToBeFocused(), "expected the focus near the alert")
					if !tc.pageMoves {
						scrolled, err := page.Evaluate(`() => Math.round(window.scrollY)`)
						helpers.Ok(t, err, "could not get the scroll position")
						helpers.Equals(t, any(60), scrolled)
					}
					if tc.focused == main {
						helpers.Ok(t, asserter.Locator(main).ToHaveCSS("outline-style", "none"), "expected no focus ring around the page")
					}
				})
			}
		}
	}
}

func testDeclineInvitation(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		partyName, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMembers: 2, NumMovies: 1})
		invited := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		_, err := testConn.Exec(ctx, `INSERT INTO invitations (id_party, id_profile, email) VALUES ($1, $2, $3)`, partyID, invited.ProfileID, invited.Email)
		helpers.Ok(t, err, "failed to seed invitation")
		helpers.LoginAs(t, page, invited)

		// The second browser still shows the invitation after it was declined in the first.
		stalePage := helpers.NewIsolatedPage(t, page)
		helpers.LoginAs(t, stalePage, invited)

		asserter := playwright.NewPlaywrightAssertions()
		pages := []playwright.Page{page, stalePage}
		for _, p := range pages {
			_, err = p.Goto(fmt.Sprintf("http://localhost:%s/parties", appPort))
			helpers.Ok(t, err, "could not goto parties page")
			helpers.Ok(t, asserter.Locator(p.GetByText(partyName)).ToBeVisible(), "expected to see the invitation")
		}

		for _, p := range pages {
			// Once, because the other tests use the same page, and some dismiss a dialog.
			p.Once("dialog", func(dialog playwright.Dialog) { _ = dialog.Accept() })
			helpers.Ok(t, p.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Decline"}).Click(), "could not click Decline")
			helpers.Ok(t, asserter.Locator(p.GetByText("You're not in any parties yet")).ToBeVisible(), "expected an empty party list")
			helpers.Ok(t, asserter.Locator(p.GetByText(partyName)).ToHaveCount(0), "expected the invitation to be gone")

			var messages []string
			err = testConn.QueryRow(ctx, `SELECT array_agg(message) FROM notifications JOIN parties ON id_owner = id_profile WHERE id_party = $1`, partyID).Scan(&messages)
			helpers.Ok(t, err, "failed to get notifications")
			helpers.Equals(t, []string{fmt.Sprintf("Buddy TheElf declined your invitation to %s", partyName)}, messages)
		}
	}
}

// invitationsPage is the page with the user's parties, on which the requests that answer invitations wait for the test.
type invitationsPage struct {
	page     playwright.Page
	names    []string
	requests chan playwright.Route
}

// openInvitations logs in as a user with the given number of invitations and opens the page that lists them.
func openInvitations(ctx context.Context, t *testing.T, testConn *pgxpool.Pool, page playwright.Page, appPort string, count int) *invitationsPage {
	t.Helper()
	helpers.Setup(ctx, t, testConn, page)
	invited := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
	p := &invitationsPage{page: page, requests: make(chan playwright.Route, 10)}
	for range count {
		name, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMembers: 2})
		_, err := testConn.Exec(ctx, `INSERT INTO invitations (id_party, id_profile, email) VALUES ($1, $2, $3)`, partyID, invited.ProfileID, invited.Email)
		helpers.Ok(t, err, "failed to seed invitation")
		p.names = append(p.names, name)
	}

	helpers.LoginAs(t, page, invited)
	_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties", appPort))
	helpers.Ok(t, err, "could not goto parties page")

	answers := regexp.MustCompile(`/party_members$|/invitations\?`)
	helpers.Ok(t, page.Route(answers, func(route playwright.Route) { p.requests <- route }), "could not hold requests")
	t.Cleanup(func() { _ = page.Unroute(answers) })
	return p
}

func (p *invitationsPage) card(i int) playwright.Locator {
	title := p.page.GetByRole("heading", playwright.PageGetByRoleOptions{Name: p.names[i], Exact: playwright.Bool(true)})
	return p.page.Locator("#party-list > .party-card").Filter(playwright.LocatorFilterOptions{Has: title})
}

func (p *invitationsPage) acceptButton(i int) playwright.Locator {
	return p.card(i).GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Accept"})
}

// failure finds the error message by its role, so that it only matches one that screen readers get.
func (p *invitationsPage) failure() playwright.Locator {
	return p.page.GetByRole("alert").Filter(playwright.LocatorFilterOptions{HasText: "Something went wrong, please try again."})
}

// accept returns the request, which waits for an answer.
func (p *invitationsPage) accept(t *testing.T, i int) playwright.Route {
	t.Helper()
	helpers.Ok(t, p.acceptButton(i).Click(), "could not click Accept")
	return p.nextRequest(t)
}

// decline returns the request, which waits for an answer.
func (p *invitationsPage) decline(t *testing.T, i int) playwright.Route {
	t.Helper()
	p.page.Once("dialog", func(dialog playwright.Dialog) { _ = dialog.Accept() })
	helpers.Ok(t, p.card(i).GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Decline"}).Click(), "could not click Decline")
	return p.nextRequest(t)
}

func (p *invitationsPage) nextRequest(t *testing.T) playwright.Route {
	t.Helper()
	select {
	case route := <-p.requests:
		return route
	case <-time.After(10 * time.Second):
		t.Fatal("expected a request to answer the invitation")
		return nil
	}
}

func (p *invitationsPage) expectAccepted(t *testing.T, i int) {
	t.Helper()
	viewParty := p.card(i).GetByRole("link", playwright.LocatorGetByRoleOptions{Name: "View Party"})
	helpers.Ok(t, playwright.NewPlaywrightAssertions().Locator(viewParty).ToBeVisible(), "expected to be in the party")
	helpers.ExpectHtmxSettled(t, p.page)
}

func (p *invitationsPage) expectDeclined(t *testing.T, i int) {
	t.Helper()
	helpers.Ok(t, playwright.NewPlaywrightAssertions().Locator(p.card(i)).ToHaveCount(0), "expected the declined invitation to be gone")
	helpers.ExpectHtmxSettled(t, p.page)
}

func (p *invitationsPage) expectFailures(t *testing.T, count int) {
	t.Helper()
	asserter := playwright.NewPlaywrightAssertions()
	helpers.Ok(t, asserter.Locator(p.failure()).ToHaveCount(count), "unexpected number of error messages")
	if count > 0 {
		helpers.Ok(t, asserter.Locator(p.failure()).ToBeInViewport(), "expected the error message to be on the screen")
	}
}

func succeed(route playwright.Route) error { return route.Continue() }

func serverError(route playwright.Route) error {
	return route.Fulfill(playwright.RouteFulfillOptions{Status: playwright.Int(500)})
}

func noResponse(route playwright.Route) error { return route.Abort() }

// Answers a second invitation before the first answer has arrived. A successful answer replaces the whole list, so the
// second request can end after its button is gone.
func testOverlappingAnswers(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	tests := map[string]struct {
		firstAnswer, secondAnswer func(playwright.Route) error
		firstFails, secondFails   bool
	}{
		"both succeed":                      {firstAnswer: succeed, secondAnswer: succeed},
		"second gets a server error":        {firstAnswer: succeed, secondAnswer: serverError, secondFails: true},
		"second gets no response":           {firstAnswer: succeed, secondAnswer: noResponse, secondFails: true},
		"first fails, then second succeeds": {firstAnswer: serverError, secondAnswer: succeed, firstFails: true},
		"both fail":                         {firstAnswer: serverError, secondAnswer: noResponse, firstFails: true, secondFails: true},
	}

	return func(t *testing.T) {
		for name, tc := range tests {
			t.Run(name, func(t *testing.T) {
				p := openInvitations(ctx, t, testConn, page, appPort, 2)
				first := p.accept(t, 0)
				second := p.decline(t, 1)

				helpers.Ok(t, tc.firstAnswer(first), "could not answer the first request")
				if tc.firstFails {
					p.expectFailures(t, 1)
				} else {
					p.expectAccepted(t, 0)
					p.expectFailures(t, 0)
				}
				if tc.firstFails && tc.secondFails {
					// So that the message after the second answer is a new one.
					helpers.Ok(t, p.failure().GetByRole("button").Click(), "could not close the error message")
					p.expectFailures(t, 0)
				}

				helpers.Ok(t, tc.secondAnswer(second), "could not answer the second request")
				if !tc.secondFails {
					p.expectDeclined(t, 1)
				}
				if tc.firstFails || tc.secondFails {
					p.expectFailures(t, 1)
				} else {
					p.expectFailures(t, 0)
				}

				// What failed is still listed, and the message goes away when trying again.
				if tc.firstFails {
					helpers.Ok(t, succeed(p.accept(t, 0)), "could not answer the request")
					p.expectAccepted(t, 0)
				}
				if tc.secondFails {
					helpers.Ok(t, succeed(p.decline(t, 1)), "could not answer the request")
					p.expectDeclined(t, 1)
				}
				p.expectFailures(t, 0)
			})
		}
	}
}

// htmx sends the second click's request as soon as the first one has failed. When it succeeds, nothing is left to retry.
func testDoubleClickAfterFailure(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		for name, fail := range map[string]func(playwright.Route) error{"server error": serverError, "no response": noResponse} {
			t.Run(name, func(t *testing.T) {
				p := openInvitations(ctx, t, testConn, page, appPort, 1)
				helpers.Ok(t, p.acceptButton(0).Dblclick(), "could not double-click Accept")
				helpers.Ok(t, fail(p.nextRequest(t)), "could not fail the first request")
				helpers.Ok(t, succeed(p.nextRequest(t)), "could not answer the second request")
				p.expectAccepted(t, 0)
				p.expectFailures(t, 0)
			})
		}
	}
}

// htmx sends the second request of a double click later. The user clicked before the message appeared, so it must stay.
func testErrorOutlivesOlderRequests(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		p := openInvitations(ctx, t, testConn, page, appPort, 2)
		helpers.Ok(t, p.acceptButton(0).Dblclick(), "could not double-click Accept")
		accept := p.nextRequest(t)
		helpers.Ok(t, serverError(p.decline(t, 1)), "could not fail the decline")
		p.expectFailures(t, 1)

		helpers.Ok(t, serverError(accept), "could not fail the first accept")
		helpers.Ok(t, succeed(p.nextRequest(t)), "could not answer the second accept")
		p.expectAccepted(t, 0)
		p.expectFailures(t, 1)
	}
}

// Declining replaces the list, so the user can accept again with a new button while the first request still waits.
func testNoErrorAfterSameAnswerSucceeded(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		p := openInvitations(ctx, t, testConn, page, appPort, 2)
		slow := p.accept(t, 0)
		helpers.Ok(t, succeed(p.decline(t, 1)), "could not answer the decline")
		p.expectDeclined(t, 1)
		helpers.Ok(t, succeed(p.accept(t, 0)), "could not answer the second accept")
		p.expectAccepted(t, 0)

		_, err := page.ExpectEvent("requestfailed", func() error { return noResponse(slow) })
		helpers.Ok(t, err, "could not fail the first accept")
		// The page handles the failure after the browser has reported it.
		_, err = page.Evaluate(`() => new Promise((resolve) => setTimeout(resolve, 200))`)
		helpers.Ok(t, err, "could not wait")
		p.expectFailures(t, 0)
	}
}

// A response that opens another page stops the other requests, which is not a failure.
func testNoErrorForRequestsStoppedByRedirect(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		p := openInvitations(ctx, t, testConn, page, appPort, 2)
		// The browser stays on the current page, so that an error message would be seen.
		helpers.Ok(t, page.Route("**/elsewhere", func(route playwright.Route) {
			_ = route.Fulfill(playwright.RouteFulfillOptions{Status: playwright.Int(204)})
		}), "could not cancel the redirect")
		t.Cleanup(func() { _ = page.Unroute("**/elsewhere") })

		first := p.accept(t, 0)
		p.accept(t, 1)
		_, err := page.ExpectEvent("requestfailed", func() error {
			_, err := page.ExpectRequestFinished(func() error {
				return first.Fulfill(playwright.RouteFulfillOptions{Headers: map[string]string{"HX-Redirect": "/elsewhere"}})
			}, playwright.PageExpectRequestFinishedOptions{Predicate: func(r playwright.Request) bool { return strings.HasSuffix(r.URL(), "/elsewhere") }})
			return err
		}, playwright.PageExpectEventOptions{Predicate: func(r playwright.Request) bool { return strings.HasSuffix(r.URL(), "/party_members") }})
		helpers.Ok(t, err, "expected the redirect to stop the second request")

		// Not a locator assertion, which waits for the cancelled navigation to finish.
		shown, err := page.Evaluate(`() => document.getElementById('htmx-error') !== null`)
		helpers.Ok(t, err, "could not look for an error message")
		helpers.Equals(t, false, shown)
	}
}

func testPartyPageShowsActivity(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		_, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{
			NumMembers: 1, NumMovies: 2, NumWatchedMovies: 1, CurrentAccount: account, CurrentUserOwns: true,
		})
		helpers.LoginAs(t, page, account)

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID))
		helpers.Ok(t, err, "could not goto party page")

		asserter := playwright.NewPlaywrightAssertions()
		helpers.Ok(t, asserter.Locator(page.Locator(".mwf-avatar-stack .mwf-avatar")).ToHaveText([]string{"RL", "BT"}), "expected the initials of both members")

		helpers.Ok(t, asserter.Locator(page.GetByText("1 watched")).ToBeVisible(), "expected the number of watched movies")

		activity := page.Locator("#recent-activity li")
		helpers.Ok(t, asserter.Locator(activity).ToHaveCount(5), "expected 5 events")
		for _, text := range []string{
			"Buddy TheElf created the party",
			"Random LastName joined the party",
			"Random LastName added Movie 0",
			"Buddy TheElf added Movie 1",
			"The party watched Movie 0",
		} {
			helpers.Ok(t, asserter.Locator(activity.Filter(playwright.LocatorFilterOptions{HasText: text})).ToHaveCount(1), "expected event %q", text)
		}

		lists := page.Locator(".card:has(.list-group)")
		helpers.Ok(t, asserter.Locator(lists).ToHaveCount(4), "expected the members, the activity and both movie lists")
		for i, rows := range []int{2, 5, 1, 1} {
			expectRowsFitCard(t, lists.Nth(i), rows)
		}
	}
}

// expectRowsFitCard checks that a card's visible rows have a single line between them and that the last one follows the
// card's rounded corners.
func expectRowsFitCard(t *testing.T, card playwright.Locator, wantRows int) {
	t.Helper()

	got, err := card.Evaluate(`(card) => [...card.querySelectorAll('.list-group-item')].filter((row) => row.getClientRects().length > 0).map((row) => {
		const css = getComputedStyle(row)
		return css.borderWidth + ' / ' + css.borderRadius
	}).join('\n')`, nil)
	helpers.Ok(t, err, "could not read the styles of the rows")
	want := strings.Repeat("0px 0px 1px / 0px\n", wantRows-1) + "0px / 0px 0px 12px 12px"
	helpers.Equals(t, want, got.(string))
}

func testPickMovie(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		// The first movie, which the other member added, is watched.
		_, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{
			NumMembers: 1, NumMovies: 2, NumWatchedMovies: 1, CurrentAccount: account,
		})
		helpers.LoginAs(t, page, account)

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID))
		helpers.Ok(t, err, "could not goto party page")

		asserter := playwright.NewPlaywrightAssertions()
		button := func(name string) playwright.Locator {
			return page.GetByRole("button", playwright.PageGetByRoleOptions{Name: name})
		}
		// The list of unwatched movies has a smaller heading with the same title.
		pickedMovie := page.GetByRole("heading", playwright.PageGetByRoleOptions{Name: "Movie 1", Level: playwright.Int(2)})

		helpers.Ok(t, button("Pick a Movie").Click(), "could not pick a movie")
		helpers.Ok(t, asserter.Locator(pickedMovie).ToBeVisible(), "expected the unwatched movie to be picked")

		// The page still offers to pick another movie after the last one was watched.
		_, err = testConn.Exec(ctx, `UPDATE party_movies SET watch_status = 'watched', watch_date = now() WHERE id_party = $1`, partyID)
		helpers.Ok(t, err, "failed to watch the movie")
		helpers.Ok(t, button("Pick Another").Click(), "could not pick another movie")
		helpers.Ok(t, asserter.Locator(page.GetByRole("alert").Filter(playwright.LocatorFilterOptions{HasText: "There are no unwatched movies left to pick from."})).ToBeVisible(), "expected a message")
		helpers.Ok(t, asserter.Locator(page.GetByText("Nothing to Pick From")).ToBeVisible(), "expected the party page")
	}
}

func testShowAllUnwatchedMovies(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		_, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMovies: 14, CurrentAccount: account})
		helpers.LoginAs(t, page, account)

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID))
		helpers.Ok(t, err, "could not goto party page")

		asserter := playwright.NewPlaywrightAssertions()
		card := page.Locator("#unwatched-movies")
		movie := func(title string) playwright.Locator {
			return card.GetByRole("link", playwright.LocatorGetByRoleOptions{Name: title + " Added by"})
		}
		button := func(name string, expanded bool) playwright.Locator {
			return card.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: name, Exact: playwright.Bool(true), Expanded: playwright.Bool(expanded)})
		}

		helpers.Ok(t, asserter.Locator(card.GetByRole("link")).ToHaveCount(10), "expected the 10 movies added last")
		helpers.Ok(t, asserter.Locator(movie("Movie 4")).ToBeVisible(), "expected the last of the 10 movies")

		expectRowsFitCard(t, card, 11)

		// The next stop after the button is the first movie that it reveals.
		helpers.Ok(t, button("Show all 14", false).Press("Enter"), "could not open the rest of the list")
		helpers.Ok(t, asserter.Locator(button("Show fewer", true)).ToBeFocused(), "expected the focus to stay on the button")
		helpers.Ok(t, asserter.Locator(card.GetByRole("link")).ToHaveCount(14), "expected all movies")
		helpers.Ok(t, page.Keyboard().Press("Tab"), "could not press Tab")
		helpers.Ok(t, asserter.Locator(movie("Movie 3")).ToBeFocused(), "expected the focus on the first revealed movie")
		helpers.Ok(t, asserter.Locator(movie("Movie 3")).ToHaveCSS("outline-offset", "-2px"), "expected the focus ring inside the row, where the next row does not cover it")

		// Bootstrap ignores the button until the list has finished opening.
		helpers.Ok(t, asserter.Locator(page.Locator("#older-unwatched-movies.show")).ToBeVisible(), "expected the list to finish opening")
		expectRowsFitCard(t, card, 15)
		helpers.Ok(t, button("Show fewer", true).Click(), "could not close the rest of the list")
		helpers.Ok(t, asserter.Locator(button("Show all 14", false)).ToBeVisible(), "expected the first label again")
		helpers.Ok(t, asserter.Locator(card.GetByRole("link")).ToHaveCount(10), "expected the rest to be hidden again")
		expectRowsFitCard(t, card, 11)

		helpers.Ok(t, button("Show all 14", false).Click(), "could not open the rest of the list")
		helpers.Ok(t, movie("Movie 0").Click(), "could not open the movie added first")
		helpers.Ok(t, asserter.Locator(page.GetByRole("heading", playwright.PageGetByRoleOptions{Name: "Movie 0", Level: playwright.Int(1)})).ToBeVisible(), "expected the page of the movie")
	}
}

func testPartyPageAccess(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		cfg := helpers.PartyConfig{NumMembers: 1, NumMovies: 1}
		foreignName, foreignID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, cfg)
		cfg.CurrentAccount = account
		joinedName, joinedID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, cfg)
		cfg.CurrentUserOwns = true
		ownedName, ownedID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, cfg)
		helpers.LoginAs(t, page, account)

		asserter := playwright.NewPlaywrightAssertions()
		invite := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Invite", Exact: playwright.Bool(true)})
		open := func(partyID, wantStatus int) {
			t.Helper()
			res, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID))
			helpers.Ok(t, err, "could not goto party page")
			helpers.Equals(t, wantStatus, res.Status())
		}

		open(foreignID, 404)
		helpers.Ok(t, asserter.Locator(page.GetByText("This scene didn't make the final cut")).ToBeVisible(), "expected the 404 page")
		helpers.Ok(t, asserter.Locator(page.GetByText(foreignName)).ToHaveCount(0), "expected the party to stay hidden")

		open(joinedID, 200)
		helpers.Ok(t, asserter.Locator(page.GetByRole("heading", playwright.PageGetByRoleOptions{Name: joinedName})).ToBeVisible(), "expected the party page")
		helpers.Ok(t, asserter.Locator(invite).ToHaveCount(0), "expected members not to be able to invite")

		open(ownedID, 200)
		helpers.Ok(t, asserter.Locator(page.GetByRole("heading", playwright.PageGetByRoleOptions{Name: ownedName}).First()).ToBeVisible(), "expected the party page")
		helpers.Ok(t, invite.Click(), "could not open the invite modal")
		helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "jovie@santa.com"}, page)
		helpers.Ok(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Send Invite"}).Click(), "could not send the invite")
		helpers.Ok(t, asserter.Locator(page.Locator("#invite-modal-body").GetByText("jovie@santa.com")).ToBeVisible(), "expected the pending invite")
	}
}

func testPartyMenu(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		cfg := helpers.PartyConfig{NumMembers: 1, NumMovies: 1, CurrentAccount: account}
		joinedName, joinedID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, cfg)
		cfg.CurrentUserOwns = true
		ownedName, ownedID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, cfg)
		helpers.LoginAs(t, page, account)

		asserter := playwright.NewPlaywrightAssertions()
		partyURL := func(partyID int) string { return fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID) }
		card := func(name string) playwright.Locator {
			return page.Locator(".party-card").Filter(playwright.LocatorFilterOptions{HasText: name})
		}
		dialog := page.GetByRole("dialog", playwright.PageGetByRoleOptions{Name: "Invite to " + ownedName, Exact: playwright.Bool(true)})
		invite := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Invite", Exact: playwright.Bool(true)})

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties", appPort))
		helpers.Ok(t, err, "could not goto parties page")
		helpers.Ok(t, asserter.Locator(card(joinedName)).ToBeVisible(), "expected the joined party")
		helpers.Ok(t, asserter.Locator(card(joinedName).GetByRole("button")).ToHaveCount(0), "expected no menu for members")

		menu := card(ownedName).GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Menu for " + ownedName, Exact: playwright.Bool(true)})
		helpers.Ok(t, menu.Click(), "could not open the party's menu")
		helpers.Ok(t, asserter.Locator(card(ownedName).Locator(".dropdown-item")).ToHaveText([]string{"Settings", "Invite Members"}), "expected the owner's menu items")
		helpers.Ok(t, card(ownedName).GetByRole("link", playwright.LocatorGetByRoleOptions{Name: "Invite Members"}).Click(), "could not click Invite Members")
		helpers.Ok(t, asserter.Locator(dialog.GetByLabel("Email Address")).ToBeVisible(), "expected the invite dialog")
		helpers.Ok(t, asserter.Page(page).ToHaveURL(partyURL(ownedID)), "expected the party page, without the fragment")
		// Bootstrap ignores the close button until the dialog has finished opening, which is when it has the focus.
		helpers.Ok(t, asserter.Locator(dialog).ToBeFocused(), "expected the focus in the dialog")
		helpers.Ok(t, dialog.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Close", Exact: playwright.Bool(true)}).Click(), "could not close the dialog")
		helpers.Ok(t, asserter.Locator(dialog).ToBeHidden(), "expected the dialog to close")
		helpers.Ok(t, asserter.Locator(invite).ToBeFocused(), "expected the focus on the button that opens the dialog")

		_, err = page.Reload()
		helpers.Ok(t, err, "could not reload the page")
		helpers.Ok(t, asserter.Locator(invite).ToBeVisible(), "expected the party page")
		helpers.Ok(t, asserter.Locator(dialog).ToBeHidden(), "expected the dialog to stay closed after a reload")

		// Members have no dialog, so the link just shows them the party.
		_, err = page.Goto(partyURL(joinedID) + "#inviteModal")
		helpers.Ok(t, err, "could not goto party page")
		helpers.Ok(t, asserter.Page(page).ToHaveURL(partyURL(joinedID)), "expected the fragment to be removed")
		helpers.Ok(t, asserter.Locator(page.GetByRole("heading", playwright.PageGetByRoleOptions{Name: joinedName})).ToBeVisible(), "expected the party page")
		helpers.Ok(t, asserter.Locator(page.Locator(".modal-backdrop")).ToHaveCount(0), "expected no dialog")
	}
}

func testRenameParty(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		oldName, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMembers: 1, NumMovies: 1, CurrentAccount: account, CurrentUserOwns: true})
		helpers.LoginAs(t, page, account)

		asserter := playwright.NewPlaywrightAssertions()
		link := func(name string) playwright.Locator {
			return page.GetByRole("link", playwright.PageGetByRoleOptions{Name: name, Exact: playwright.Bool(true)})
		}
		nameField := page.GetByLabel("Party Name")
		save := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Save Changes"})
		partyURL := fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID)
		openParties := func() {
			t.Helper()
			_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties", appPort))
			helpers.Ok(t, err, "could not goto parties page")
		}

		openParties()
		card := page.Locator(".party-card").Filter(playwright.LocatorFilterOptions{HasText: oldName})
		helpers.Ok(t, card.Locator("[data-bs-toggle=dropdown]").Click(), "could not open the party's menu")
		helpers.Ok(t, card.GetByRole("link", playwright.LocatorGetByRoleOptions{Name: "Settings"}).Click(), "could not click Settings")
		helpers.Ok(t, asserter.Page(page).ToHaveURL(partyURL+"/edit"), "expected the settings page")
		helpers.Ok(t, asserter.Locator(nameField).ToHaveValue(oldName), "expected the current name")

		message := page.GetByText("Party Name is required")
		helpers.Ok(t, asserter.Locator(message).ToBeHidden(), "expected no error yet")
		helpers.Ok(t, nameField.Fill("  "), "could not clear the name")
		helpers.Ok(t, save.Click(), "could not save")
		helpers.Ok(t, asserter.Locator(message).ToBeVisible(), "expected an error")
		helpers.Ok(t, asserter.Locator(nameField).ToHaveAttribute("aria-invalid", "true"), "expected the field to be marked")

		helpers.Ok(t, nameField.Fill("Friday Film Club"), "could not enter the name")
		helpers.Ok(t, save.Click(), "could not save")
		helpers.Ok(t, asserter.Page(page).ToHaveURL(partyURL), "expected the party page")
		helpers.Ok(t, asserter.Locator(page.GetByText("Party successfully renamed!")).ToBeVisible(), "expected a message")
		helpers.Ok(t, asserter.Locator(page.GetByRole("heading", playwright.PageGetByRoleOptions{Name: "Friday Film Club", Level: playwright.Int(1)})).ToBeVisible(), "expected the new name")
		expectButtonBelowNameOnPhones(t, page, "Party Settings")

		openParties()
		helpers.Ok(t, asserter.Locator(page.Locator(".party-card").Filter(playwright.LocatorFilterOptions{HasText: "Friday Film Club"})).ToBeVisible(), "expected the new name in the list")
		helpers.Ok(t, asserter.Locator(page.GetByText(oldName)).ToHaveCount(0), "expected the old name to be gone")

		_, err := page.Goto(partyURL)
		helpers.Ok(t, err, "could not goto party page")
		helpers.Ok(t, link("Party Settings").Click(), "could not click Party Settings")
		helpers.Ok(t, asserter.Locator(nameField).ToHaveValue("Friday Film Club"), "expected the new name in the form")
		helpers.Ok(t, link("Back to Party").Click(), "could not go back")
		helpers.Ok(t, asserter.Page(page).ToHaveURL(partyURL), "expected the party page")
	}
}

func testRejectedPartyFormsFocusName(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		owner := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "santa@santa.com", Password: "anotherpassword", FirstName: "Santa", LastName: "Claus"})
		_, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMovies: 1, CurrentAccount: owner, CurrentUserOwns: true})
		helpers.LoginAs(t, page, owner)
		asserter := playwright.NewPlaywrightAssertions()

		for name, form := range map[string]struct{ path, button, success string }{
			"new party":  {"/parties/new", "Create Party", "Party successfully created!"},
			"edit party": {fmt.Sprintf("/parties/%d/edit", partyID), "Save Changes", "Party successfully renamed!"},
		} {
			// The low height is about what the soft keyboard leaves
			for _, height := range []int{844, 450} {
				t.Run(fmt.Sprintf("%s, height %d", name, height), func(t *testing.T) {
					helpers.UsePhoneSize(t, page, height)
					field := page.GetByLabel("Party Name")
					submit := func(name string) {
						t.Helper()
						helpers.Ok(t, field.Fill(name), "could not enter the name")
						helpers.Ok(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: form.button}).Click(), "could not submit the form")
					}

					_, err := page.Goto(fmt.Sprintf("http://localhost:%s%s", appPort, form.path))
					helpers.Ok(t, err, "could not goto %s", form.path)
					helpers.ExpectNoFocus(t, page)

					submit("")
					helpers.Ok(t, asserter.Locator(page.GetByText("Party Name is required")).ToBeVisible(), "expected an error")
					helpers.Ok(t, asserter.Locator(field).ToBeFocused(), "expected the invalid field to be focused")
					helpers.ExpectFieldInView(t, page, "partyName")

					_, err = page.Reload()
					helpers.Ok(t, err, "could not reload the form")
					helpers.ExpectNoFocus(t, page)

					submit("Friday Film Club")
					helpers.Ok(t, asserter.Locator(page.GetByText(form.success)).ToBeVisible(), "expected a message")
					helpers.ExpectNoFocus(t, page)
				})
			}
		}
	}
}

func testSelectedMovieDetails(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		_, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMovies: 1, CurrentAccount: account, CurrentUserOwns: true})
		helpers.LoginAs(t, page, account)

		_, err := testConn.Exec(ctx, `UPDATE party_movies SET watch_status = 'selected' WHERE id_party = $1`, partyID)
		helpers.Ok(t, err, "failed to select the movie")
		update := func(set string) {
			t.Helper()
			_, err := testConn.Exec(ctx, "UPDATE movies SET "+set)
			helpers.Ok(t, err, "failed to update the movie")
			_, err = page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID))
			helpers.Ok(t, err, "could not goto party page")
			helpers.Ok(t, playwright.NewPlaywrightAssertions().Locator(page.GetByAltText("Poster of Movie 0")).ToHaveCount(1), "expected the selected movie")
		}

		asserter := playwright.NewPlaywrightAssertions()
		details := page.Locator("#selected-movie-details")
		rating := page.GetByText("TMDB rating")
		trailer := page.GetByRole("link", playwright.PageGetByRoleOptions{Name: "Watch Trailer"})

		update(`runtime = 170, rating = 7.853, release_date = '1995-06-15', genres = '{Crime,Drama}', tagline = 'A crime saga', trailer_url = 'https://www.youtube.com/watch?v=heat'`)
		helpers.Ok(t, asserter.Locator(details).ToHaveText(regexp.MustCompile(`^\s*Jun 15, 1995\s+•\s+Crime, Drama\s+•\s+2h 50m\s*$`)), "expected all details")
		helpers.Ok(t, asserter.Locator(rating).ToHaveText("TMDB rating: 7.853"), "expected the rating")
		helpers.Ok(t, asserter.Locator(page.GetByText("A crime saga")).ToBeVisible(), "expected the tagline")
		helpers.Ok(t, asserter.Locator(trailer).ToHaveAttribute("href", "https://www.youtube.com/watch?v=heat"), "expected a link to the trailer")
		helpers.Ok(t, asserter.Locator(trailer).ToHaveAttribute("target", "_blank"), "expected the trailer to open in a new tab")
		expectActionsStackedOnPhones(t, page, "Watch Trailer", "Mark as Watched", "Pick Another")

		update(`runtime = NULL, rating = NULL, release_date = NULL, genres = NULL, tagline = '', trailer_url = NULL`)
		helpers.Ok(t, asserter.Locator(details).ToHaveCount(0), "expected no details")
		helpers.Ok(t, asserter.Locator(rating).ToHaveCount(0), "expected no rating")
		helpers.Ok(t, asserter.Locator(page.GetByText("Trailer")).ToHaveCount(0), "expected no trailer button")
		helpers.Ok(t, asserter.Locator(page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Mark as Watched"})).ToBeVisible(), "expected the other buttons")
		expectActionsStackedOnPhones(t, page, "Mark as Watched", "Pick Another")
	}
}

// Names, titles and emails can be one long word, which has to break instead of making its row wider than the card.
func testLongWordsFitOnPhones(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(*testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{
			Email: "buddy@santa.com", Password: "anotherpassword", FirstName: strings.Repeat("Buddy", 12), LastName: strings.Repeat("Elf", 20),
		})
		_, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{
			NumMembers: 1, NumMovies: 3, NumWatchedMovies: 1, CurrentAccount: account, CurrentUserOwns: true,
		})
		helpers.LoginAs(t, page, account)

		size := *page.ViewportSize() // A copy, because resizing changes the original
		t.Cleanup(func() { _ = page.SetViewportSize(size.Width, size.Height) })

		exec := func(query string, args ...any) {
			t.Helper()
			_, err := testConn.Exec(ctx, query, args...)
			helpers.Ok(t, err, "failed to update the database")
		}
		openParty := func() {
			t.Helper()
			_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID))
			helpers.Ok(t, err, "could not goto party page")
		}
		expectFit := func(selector string, count int) {
			t.Helper()
			for _, width := range []int{320, 390} {
				helpers.Ok(t, page.SetViewportSize(width, 844), "could not resize page")
				expectContentInside(t, page, selector, count)
			}
		}

		email := strings.Repeat("buddy", 16) + "@santa.com"
		exec(`UPDATE profiles SET first_name = repeat('Wolfe', 12), last_name = repeat('schlegel', 12) WHERE id_profile <> $1`, account.ProfileID)
		exec(`UPDATE parties SET name = repeat('MovieNight', 10)`)
		exec(`UPDATE movies SET title = repeat('Koyaanisqatsi', 8)`)
		exec(`UPDATE party_movies SET watch_status = 'selected' WHERE id_movie = (SELECT max(id_movie) FROM movies)`)
		exec(`INSERT INTO invitations (id_party, email) VALUES ($1, $2)`, partyID, email)

		openParty()
		expectFit(".card", 5)
		helpers.Ok(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Invite", Exact: playwright.Bool(true)}).Click(), "could not open the invite modal")
		helpers.Ok(t, playwright.NewPlaywrightAssertions().Locator(page.GetByText(email)).ToBeVisible(), "expected the pending invite")
		expectFit("#inviteModal .modal-content", 1)
		field := page.GetByLabel("Email Address")
		helpers.Ok(t, field.Fill(email), "could not enter the email")
		helpers.Ok(t, field.Press("Enter"), "could not send the invite")
		helpers.Ok(t, playwright.NewPlaywrightAssertions().Locator(page.GetByText(email+" is already invited")).ToBeVisible(), "expected the status on screen")
		expectFit("#inviteModal .modal-content", 1)

		// Without watched movies, the watch history has a hint with the title of the selected movie.
		exec(`UPDATE party_movies SET watch_status = 'unwatched', watch_date = NULL WHERE watch_status = 'watched'`)
		openParty()
		expectFit(".card", 5)

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d/edit", appPort, partyID))
		helpers.Ok(t, err, "could not goto party settings page")
		expectFit(".card", 2)
		remove := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Remove Wolfe"})
		for _, width := range []int{320, 390} {
			helpers.Ok(t, page.SetViewportSize(width, 844), "could not resize page")
			helpers.Ok(t, playwright.NewPlaywrightAssertions().Locator(remove).ToBeVisible(), "expected the remove button at %dpx", width)
		}
	}
}

// expectContentInside checks that the page does not scroll sideways, and that nothing sticks out of the right side of the
// elements that match the selector, of which there must be the given number.
func expectContentInside(t *testing.T, page playwright.Page, selector string, count int) {
	t.Helper()
	got, err := page.Evaluate(`([selector, count]) => {
		const problems = []
		if (document.documentElement.scrollWidth > window.innerWidth) problems.push('page is ' + document.documentElement.scrollWidth + 'px wide')
		const boxes = [...document.querySelectorAll(selector)]
		if (boxes.length !== count) problems.push('found ' + boxes.length + ' elements')
		for (const box of boxes) {
			const right = box.getBoundingClientRect().right
			if (right > window.innerWidth) problems.push(selector + ' is wider than the page')
			for (const element of box.querySelectorAll('*')) {
				if (!element.checkVisibility()) continue
				// The text can stick out of an element that fits, so measure both.
				const text = document.createRange()
				text.selectNodeContents(element)
				const end = Math.max(element.getBoundingClientRect().right, text.getBoundingClientRect().right)
				if (end > right + 0.5) problems.push(element.tagName + ' "' + element.textContent.trim().slice(0, 30) + '" sticks out')
			}
		}
		return problems.join(', ')
	}`, []any{selector, count})
	helpers.Ok(t, err, "could not measure the page")
	helpers.Assert(t, got == "", "at %dpx: %v", page.ViewportSize().Width, got)
}

// expectButtonBelowNameOnPhones checks that the button or link with the given text does not take space from the party's name
// on phones, and is beside it on a desktop.
func expectButtonBelowNameOnPhones(t *testing.T, page playwright.Page, text string) {
	t.Helper()

	desktop := *page.ViewportSize() // A copy, because resizing may change the original
	defer func() {
		helpers.Ok(t, page.SetViewportSize(desktop.Width, desktop.Height), "could not restore the page size")
	}()

	for _, width := range []int{320, 390, 1280} {
		helpers.Ok(t, page.SetViewportSize(width, 844), "could not resize page")
		name, err := page.Locator("h1").BoundingBox()
		helpers.Ok(t, err, "could not measure the name")
		button, err := page.Locator(".btn", playwright.PageLocatorOptions{HasText: text}).BoundingBox()
		helpers.Ok(t, err, "could not measure %q", text)
		if width < 576 {
			helpers.Assert(t, button.Y >= name.Y+name.Height && button.Width == name.Width, "expected %q below the name at %dpx", text, width)
		} else {
			helpers.Assert(t, button.X >= name.X+name.Width, "expected %q beside the name at %dpx", text, width)
		}
	}
}

// expectActionsStackedOnPhones checks that the actions for the selected movie are below each other on
// phones and beside each other on a desktop, in the given order and with each label on one line.
func expectActionsStackedOnPhones(t *testing.T, page playwright.Page, labels ...string) {
	t.Helper()

	desktop := *page.ViewportSize() // A copy, because resizing may change the original
	defer func() {
		helpers.Ok(t, page.SetViewportSize(desktop.Width, desktop.Height), "could not restore the page size")
	}()

	for _, width := range []int{320, 390, 1280} {
		helpers.Ok(t, page.SetViewportSize(width, 844), "could not resize page")

		var previous *playwright.Rect
		for _, label := range labels {
			box, err := page.Locator(".btn", playwright.PageLocatorOptions{HasText: label}).BoundingBox()
			helpers.Ok(t, err, "could not measure %q", label)
			// A second line makes the button more than 60 pixels tall.
			helpers.Assert(t, box.Height < 50, "expected %q on one line at %dpx, the button is %vpx tall", label, width, box.Height)
			if previous != nil && width < 576 {
				helpers.Assert(t, box.Y >= previous.Y+previous.Height && box.X == previous.X && box.Width == previous.Width, "expected %q below the previous button at %dpx", label, width)
			} else if previous != nil {
				helpers.Assert(t, box.X >= previous.X+previous.Width && box.Y == previous.Y, "expected %q beside the previous button at %dpx", label, width)
			}
			previous = box
		}
	}
}
