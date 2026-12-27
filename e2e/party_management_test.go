package e2e_test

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

var partyPathRegex = regexp.MustCompile(`localhost:\d+/parties/\d+`)

func TestCreateParty(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool, page, port := helpers.SetupSuite(ctx, t)

	tests := map[string]func(t *testing.T){
		"testCreatePartyIsSuccessful": testCreatePartyIsSuccessful(ctx, connPool, page, port),
		"testLengthLimits":            testLengthLimits(ctx, connPool, page, port),
		"testPartyPageShowsActivity":  testPartyPageShowsActivity(ctx, connPool, page, port),
		"testPartyPageAccess":         testPartyPageAccess(ctx, connPool, page, port),
		"testPickMovie":               testPickMovie(ctx, connPool, page, port),
		"testSelectedMovieDetails":    testSelectedMovieDetails(ctx, connPool, page, port),
		"testRenameParty":             testRenameParty(ctx, connPool, page, port),
		"testAcceptInvitation":        testAcceptInvitation(ctx, connPool, page, port),
		"testInviteThenSignUp":        testInviteThenSignUp(ctx, connPool, page, port),
		"testDeclineInvitation":       testDeclineInvitation(ctx, connPool, page, port),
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
		helpers.Ok(t, create.Click(), "could not submit a valid name")
		helpers.Ok(t, asserter.Page(page).ToHaveURL(partyPathRegex), "expected the party page")

		_, err = page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID))
		helpers.Ok(t, err, "could not goto party page")
		helpers.Ok(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Invite", Exact: playwright.Bool(true)}).Click(), "could not open the invite modal")
		emailField := page.GetByLabel("Email Address")
		send := page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Send Invite"})
		longEmail := strings.Repeat("b", 60) + "@" + strings.Repeat("e", 40) + ".com"
		removeLimit(emailField)
		helpers.Ok(t, emailField.Fill(longEmail), "could not enter the email")
		helpers.Ok(t, send.Click(), "could not send a long email")
		expectError(emailField, "Email must be 100 characters or fewer", longEmail)
		helpers.Ok(t, emailField.Fill("buddy@santa.com"), "could not enter the email")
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

		for _, partyID := range []int{acceptedID, declinedID} {
			_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID))
			helpers.Ok(t, err, "could not goto party page")
			helpers.Ok(t, openInvite.Click(), "could not open the invite modal")
			helpers.Ok(t, asserter.Locator(page.GetByText("They'll see the invitation when they log in or sign up with this address.")).ToBeVisible(), "expected an explanation")
			helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "Buddy@Santa.com"}, page)
			helpers.Ok(t, sendInvite.Click(), "could not send the invite")
			helpers.Ok(t, asserter.Locator(page.Locator("#invite-modal-body").GetByText("Buddy@Santa.com")).ToBeVisible(), "expected the pending invite")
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
		helpers.Ok(t, button(acceptedName, "Accept").Click(), "could not accept")
		helpers.Ok(t, asserter.Locator(card(acceptedName).GetByRole("link", playwright.LocatorGetByRoleOptions{Name: "View Party"})).ToBeVisible(), "expected to be in the party")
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
			p.OnDialog(func(dialog playwright.Dialog) { _ = dialog.Accept() })
			_, err = p.Goto(fmt.Sprintf("http://localhost:%s/parties", appPort))
			helpers.Ok(t, err, "could not goto parties page")
			helpers.Ok(t, asserter.Locator(p.GetByText(partyName)).ToBeVisible(), "expected to see the invitation")
		}

		for _, p := range pages {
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
	}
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
		helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: account.Email}, page)
		helpers.Ok(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Send Invite"}).Click(), "could not send the invite")
		helpers.Ok(t, asserter.Locator(page.Locator("#invite-modal-body").GetByText(account.Email)).ToBeVisible(), "expected the pending invite")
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
		expectSettingsBelowNameOnPhones(t, page)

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
		trailer := page.GetByRole("link", playwright.PageGetByRoleOptions{Name: "Watch Trailer"})

		update(`runtime = 170, release_date = '1995-06-15', genres = '{Crime,Drama}', tagline = 'A crime saga', trailer_url = 'https://www.youtube.com/watch?v=heat'`)
		helpers.Ok(t, asserter.Locator(details).ToHaveText(regexp.MustCompile(`^\s*Jun \d\d, 1995\s+•\s+Crime, Drama\s+•\s+2h 50m\s*$`)), "expected all details")
		helpers.Ok(t, asserter.Locator(page.GetByText("A crime saga")).ToBeVisible(), "expected the tagline")
		helpers.Ok(t, asserter.Locator(trailer).ToHaveAttribute("href", "https://www.youtube.com/watch?v=heat"), "expected a link to the trailer")
		helpers.Ok(t, asserter.Locator(trailer).ToHaveAttribute("target", "_blank"), "expected the trailer to open in a new tab")
		expectActionsStackedOnPhones(t, page, "Watch Trailer", "Mark as Watched", "Pick Another")

		update(`runtime = NULL, release_date = NULL, genres = NULL, tagline = '', trailer_url = NULL`)
		helpers.Ok(t, asserter.Locator(details).ToHaveCount(0), "expected no details")
		helpers.Ok(t, asserter.Locator(page.GetByText("Trailer")).ToHaveCount(0), "expected no trailer button")
		helpers.Ok(t, asserter.Locator(page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Mark as Watched"})).ToBeVisible(), "expected the other buttons")
		expectActionsStackedOnPhones(t, page, "Mark as Watched", "Pick Another")
	}
}

// expectSettingsBelowNameOnPhones checks that the link to the settings does not take space from the party's name on phones,
// and is beside it on a desktop.
func expectSettingsBelowNameOnPhones(t *testing.T, page playwright.Page) {
	t.Helper()

	desktop := page.ViewportSize()
	defer func() {
		helpers.Ok(t, page.SetViewportSize(desktop.Width, desktop.Height), "could not restore the page size")
	}()

	for _, width := range []int{320, 390, 1280} {
		helpers.Ok(t, page.SetViewportSize(width, 844), "could not resize page")
		name, err := page.Locator("h1").BoundingBox()
		helpers.Ok(t, err, "could not measure the name")
		settings, err := page.Locator(".btn", playwright.PageLocatorOptions{HasText: "Party Settings"}).BoundingBox()
		helpers.Ok(t, err, "could not measure the link")
		if width < 576 {
			helpers.Assert(t, settings.Y >= name.Y+name.Height && settings.Width == name.Width, "expected the link below the name at %dpx", width)
		} else {
			helpers.Assert(t, settings.X >= name.X+name.Width, "expected the link beside the name at %dpx", width)
		}
	}
}

// expectActionsStackedOnPhones checks that the actions for the selected movie are below each other on
// phones and beside each other on a desktop, in the given order and with each label on one line.
func expectActionsStackedOnPhones(t *testing.T, page playwright.Page, labels ...string) {
	t.Helper()

	desktop := page.ViewportSize()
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
