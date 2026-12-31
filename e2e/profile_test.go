package e2e_test

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/e2e/internal/helpers"
	"github.com/mxschmitt/playwright-go"
)

func TestProfile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	connPool, page, port := helpers.SetupSuite(ctx, t)

	tests := map[string]func(*testing.T){
		"testCanViewProfile":                          testCanViewProfile(ctx, connPool, page, port),
		"testWatchHistoryFitsLongWords":               testWatchHistoryFitsLongWords(ctx, connPool, page, port),
		"testAnswerInvitationsOnProfile":              testAnswerInvitationsOnProfile(ctx, connPool, page, port),
		"testEmailChangeShowsInvitations":             testEmailChangeShowsInvitations(ctx, connPool, page, port),
		"testCanEditProfile":                          testCanEditProfile(ctx, connPool, page, port),
		"testProfileEditErrors":                       testProfileEditErrors(ctx, connPool, page, port),
		"testRejectedProfileFocusesFirstInvalidField": testRejectedProfileFocusesFirstInvalidField(ctx, connPool, page, port),
		"testPasswordChangeEndsOtherSessions":         testPasswordChangeEndsOtherSessions(ctx, connPool, page, port),
	}

	for name, testFn := range tests {
		t.Run(name, testFn)
	}
}

func testCanViewProfile(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		currentAccount := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		setupProfileViewData(ctx, t, testConn, currentAccount)
		helpers.LoginAs(t, page, currentAccount)

		profileURL := fmt.Sprintf("http://localhost:%s/profile", appPort)
		_, err := page.Goto(profileURL)
		helpers.Ok(t, err, "could not goto profile page")

		pageAssertions := playwright.NewPlaywrightAssertions()

		// Check the counts for movies watched
		helpers.LocatorHasText(t, page, pageAssertions, "#count-watched-movies", "16") // 7 movies from party1, 6 movies from party2, 3 movies from party3 -> 16 movies watched

		// Check the counts for joined parties
		helpers.LocatorHasText(t, page, pageAssertions, "#count-joined-parties", "3") // 3 parties joined

		// Check the watch time
		helpers.LocatorHasText(t, page, pageAssertions, "#watch-time", "31h 17m") // (7 movies * 125 minutes each) + (6 movies * 120 minutes each) + (3 movies * 94 minutes each) = 875min + 720min + 282min = 1877min = 31h 17m

		// Check the number of parties being shown
		parties := page.Locator(".party-card")
		helpers.Assert(t, parties != nil, "could not find items in .party-card")

		err = pageAssertions.Locator(parties).ToHaveCount(4) // 3 parties and 1 section for the "Create New Party" card
		helpers.Ok(t, err, "expected 3 parties and the 'Create Party' card, got %v", err)

		expectSectionsLineUp(t, page)

		// check that we paginate watched movies to 5 in a list, we should see 5 currently and when we hit the next page button we should see 3
		recentlyWatchedMovies := page.Locator(".recently-watched-movie")
		helpers.Assert(t, recentlyWatchedMovies != nil, "could not find recently watched movies in .recently-watched-movie")

		err = pageAssertions.Locator(recentlyWatchedMovies).ToHaveCount(5)
		helpers.Ok(t, err, "expected 5 recently watched movies, got %v", err)

		// the parties are seeded one after another, so the 3 movies of party3 are the newest, followed by those of party2
		runtimes := recentlyWatchedMovies.Locator("small")
		err = pageAssertions.Locator(runtimes).ToHaveText([]string{"1h 34m", "1h 34m", "1h 34m", "2h 0m", "2h 0m"})
		helpers.Ok(t, err, "expected each movie's own runtime, got %v", err)

		// check the pagination shows correctly
		pagination := page.Locator(".pagination")
		helpers.Assert(t, pagination != nil, "could not find pagination in .pagination")

		err = pageAssertions.Locator(pagination).ToHaveText("First 1 2 3 Last")
		helpers.Ok(t, err, "expected pagination to have text 'First 1 2 3 Last', got %v", err)

		// go to third page of pagination and check that there are 5 videos in the list and the pagination shows correctly
		helpers.Ok(t, pagination.Locator("text=3").Click(), "could not click button 3 in pagination")

		err = pageAssertions.Locator(pagination).ToHaveText("First 2 3 4 Last")
		helpers.Ok(t, err, "expected pagination to have text 'First 2 3 4 Last', got %v", err)

		err = pageAssertions.Locator(recentlyWatchedMovies).ToHaveCount(5)
		helpers.Ok(t, err, "expected 5 recently watched movies, got %v", err)
		helpers.ExpectHtmxSettled(t, page)

		// click the Last button and show that pagination shows correctly
		helpers.Ok(t, pagination.Locator("text=Last").Click(), "could not click 'Last' button in pagination")

		err = pageAssertions.Locator(pagination).ToHaveText("First 2 3 4 Last")
		helpers.Ok(t, err, "expected pagination to have text 'First 2 3 4 Last', got %v", err)
		helpers.Ok(t, pageAssertions.Page(page).ToHaveURL(profileURL), "expected paging to keep the URL")

		err = pageAssertions.Locator(recentlyWatchedMovies).ToHaveCount(1)
		helpers.Ok(t, err, "expected 1 recently watched movies, got %v", err)

		// the oldest movie is from party1
		err = pageAssertions.Locator(runtimes).ToHaveText([]string{"2h 5m"})
		helpers.Ok(t, err, "expected the runtime to be updated with the page, got %v", err)
		helpers.ExpectHtmxSettled(t, page)

		// click the First button and show that pagination shows correctly
		helpers.Ok(t, pagination.Locator("text=First").Click(), "could not click 'First' button in pagination")

		err = pageAssertions.Locator(pagination).ToHaveText("First 1 2 3 Last")
		helpers.Ok(t, err, "expected pagination to have text 'First 1 2 3 Last', got %v", err)

		err = pageAssertions.Locator(recentlyWatchedMovies).ToHaveCount(5)
		helpers.Ok(t, err, "expected 5 recently watched movies, got %v", err)
		helpers.ExpectHtmxSettled(t, page)

		// going back after paging opens the whole profile page, not only the list
		helpers.Ok(t, pagination.Locator("text=3").Click(), "could not click button 3 in pagination")
		helpers.Ok(t, pageAssertions.Locator(pagination).ToHaveText("First 2 3 4 Last"), "expected the third page")
		_, err = page.Goto(fmt.Sprintf("http://localhost:%s/parties", appPort))
		helpers.Ok(t, err, "could not leave the profile page")
		_, err = page.GoBack()
		helpers.Ok(t, err, "could not go back")
		helpers.Ok(t, pageAssertions.Page(page).ToHaveURL(profileURL), "expected to be back on the profile page")
		helpers.LocatorHasText(t, page, pageAssertions, "#profile-name", "Buddy TheElf")
		helpers.Ok(t, pageAssertions.Locator(recentlyWatchedMovies).ToHaveCount(5), "expected the watch history once")

		// opening the URL of the list opens the profile page
		_, err = page.Goto(profileURL + "/watched?page=2")
		helpers.Ok(t, err, "could not open the URL of the list")
		helpers.Ok(t, pageAssertions.Page(page).ToHaveURL(profileURL), "expected to be sent to the profile page")
		helpers.LocatorHasText(t, page, pageAssertions, "#profile-name", "Buddy TheElf")
	}
}

// expectSectionsLineUp checks that the stats, the headings, the party cards and the watch history of the profile page have the
// same left and right edges.
func expectSectionsLineUp(t *testing.T, page playwright.Page) {
	t.Helper()

	desktop := *page.ViewportSize() // A copy, because resizing changes the original
	defer func() {
		helpers.Ok(t, page.SetViewportSize(desktop.Width, desktop.Height), "could not restore the page size")
	}()

	cardWith := func(selector string) playwright.Locator {
		return page.Locator(".card", playwright.PageLocatorOptions{Has: page.Locator(selector)})
	}
	heading := func(name string) playwright.Locator {
		return page.GetByRole("heading", playwright.PageGetByRoleOptions{Name: name, Exact: playwright.Bool(true)})
	}
	firstStat := cardWith("#count-watched-movies")
	viewAll := page.GetByRole("link", playwright.PageGetByRoleOptions{Name: "View All", Exact: playwright.Bool(true)})
	partyCards := page.Locator("#party-list > .party-card > .card")
	history := cardWith("#movies-table")

	for _, width := range []int{390, 1280} {
		helpers.Ok(t, page.SetViewportSize(width, 844), "could not resize page")

		edges := func(name string, locator playwright.Locator) (left, right float64) {
			t.Helper()
			box, err := locator.BoundingBox()
			helpers.Ok(t, err, "could not measure %s", name)
			return box.X, box.X + box.Width
		}
		left, _ := edges("the first stat", firstStat)
		_, right := edges("the link to all parties", viewAll)

		expectLeft := func(name string, locator playwright.Locator) {
			t.Helper()
			got, _ := edges(name, locator)
			helpers.Assert(t, math.Abs(got-left) < 1, "expected %s to start at %v at %dpx, got %v", name, left, width, got)
		}
		expectRight := func(name string, locator playwright.Locator) {
			t.Helper()
			_, got := edges(name, locator)
			helpers.Assert(t, math.Abs(got-right) < 1, "expected %s to end at %v at %dpx, got %v", name, right, width, got)
		}

		expectLeft("the parties heading", heading("My Movie Parties"))
		expectLeft("the first party card", partyCards.First())
		expectLeft("the watch history heading", heading("Recent Watch History"))
		expectLeft("the watch history", history)
		expectRight("the watch history", history)
		if width == 390 {
			expectRight("the first stat", firstStat)
			expectRight("the first party card", partyCards.First())
		} else {
			// The stats leave the last of their four columns empty, and there are three party cards in a row.
			expectRight("the third party card", partyCards.Nth(2))
		}
	}
}

// The watch history is a table, so a long word has to break instead of making the table wider than its card. Shorter words
// stay whole, because the column of a table can otherwise get narrower than a normal word.
func testWatchHistoryFitsLongWords(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMovies: 7, NumWatchedMovies: 7, MovieRuntime: 87, CurrentAccount: account, CurrentUserOwns: true})
		helpers.LoginAs(t, page, account)

		size := *page.ViewportSize() // A copy, because resizing changes the original
		t.Cleanup(func() { _ = page.SetViewportSize(size.Width, size.Height) })

		asserter := playwright.NewPlaywrightAssertions()
		rows := page.Locator(".recently-watched-movie")
		normalTitle := page.GetByRole("heading", playwright.PageGetByRoleOptions{Name: "Koyaanisqatsi", Exact: playwright.Bool(true)}).First()
		expectFit := func(t *testing.T) {
			t.Helper()
			for _, width := range []int{320, 390, 1280} {
				helpers.Ok(t, page.SetViewportSize(width, 844), "could not resize page")
				expectContentInside(t, page, "#movies-table", 1)
				lines, err := normalTitle.Evaluate(`(title) => Math.round(title.offsetHeight / parseFloat(getComputedStyle(title).lineHeight))`, nil)
				helpers.Ok(t, err, "could not measure the title")
				helpers.Assert(t, lines == 1, "expected a normal title on one line at %dpx, got %v lines", width, lines)
			}
		}

		tests := []struct{ name, otherTitle, party string }{
			{"long title", strings.Repeat("Koyaanisqatsi", 8)[:100], "Horror Club"},
			{"long party name", "Heat", strings.Repeat("MovieNight", 7)},
			{"both long", strings.Repeat("Koyaanisqatsi", 8)[:100], strings.Repeat("MovieNight", 7)},
			{"normal words that are too wide together at 320px", "Heat", "Neighborhood Cinephiles"},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				_, err := testConn.Exec(ctx, `UPDATE movies SET title = CASE WHEN id_movie % 2 = 0 THEN 'Koyaanisqatsi' ELSE $1 END`, test.otherTitle)
				helpers.Ok(t, err, "failed to update the titles")
				_, err = testConn.Exec(ctx, `UPDATE parties SET name = $1`, test.party)
				helpers.Ok(t, err, "failed to update the party name")

				_, err = page.Goto(fmt.Sprintf("http://localhost:%s/profile", appPort))
				helpers.Ok(t, err, "could not goto profile page")
				helpers.Ok(t, asserter.Locator(rows).ToHaveCount(5), "expected the first page")
				expectFit(t)

				helpers.Ok(t, page.Locator(".pagination").GetByText("Last").Click(), "could not open the last page")
				helpers.Ok(t, asserter.Locator(rows).ToHaveCount(2), "expected the last page")
				expectFit(t)
			})
		}
	}
}

func testAnswerInvitationsOnProfile(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})

		// More parties than the list shows, so that the count cannot come from the list.
		for range 10 {
			helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMembers: 1, CurrentAccount: account})
		}
		invite := func(cfg helpers.PartyConfig) string {
			name, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, cfg)
			_, err := testConn.Exec(ctx, `INSERT INTO invitations (id_party, id_profile, email) VALUES ($1, $2, $3)`, partyID, account.ProfileID, account.Email)
			helpers.Ok(t, err, "failed to seed invitation")
			return name
		}
		accepted := invite(helpers.PartyConfig{NumMembers: 2, NumMovies: 3, NumWatchedMovies: 2, MovieRuntime: 90})
		alsoAccepted := invite(helpers.PartyConfig{NumMembers: 2, NumMovies: 1, NumWatchedMovies: 1, MovieRuntime: 30})
		declined := invite(helpers.PartyConfig{NumMembers: 2})

		page.OnDialog(func(dialog playwright.Dialog) { _ = dialog.Accept() })
		helpers.LoginAs(t, page, account)
		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/profile", appPort))
		helpers.Ok(t, err, "could not goto profile page")

		asserter := playwright.NewPlaywrightAssertions()
		card := func(partyName string) playwright.Locator {
			title := page.GetByRole("heading", playwright.PageGetByRoleOptions{Name: partyName, Exact: playwright.Bool(true)})
			return page.Locator("#party-list > .party-card").Filter(playwright.LocatorFilterOptions{Has: title})
		}
		button := func(partyName, name string) playwright.Locator {
			return card(partyName).GetByRole("button", playwright.LocatorGetByRoleOptions{Name: name})
		}
		assertPage := func(parties, movies, watchTime string, cards, historyRows int) {
			t.Helper()
			helpers.LocatorHasText(t, page, asserter, "#count-joined-parties", parties)
			helpers.LocatorHasText(t, page, asserter, "#count-watched-movies", movies)
			helpers.LocatorHasText(t, page, asserter, "#watch-time", watchTime)
			helpers.Ok(t, asserter.Locator(page.Locator("#party-list > .party-card")).ToHaveCount(cards), "expected %d cards", cards)
			helpers.Ok(t, asserter.Locator(page.Locator("#party-list")).ToHaveCount(1), "expected one party list")
			helpers.Ok(t, asserter.Locator(page.Locator("#movies-table")).ToHaveCount(1), "expected one watch history")
			helpers.Ok(t, asserter.Locator(page.Locator(".recently-watched-movie")).ToHaveCount(historyRows), "expected %d watched movies", historyRows)
			helpers.ExpectHtmxSettled(t, page)
		}
		viewParty := playwright.LocatorGetByRoleOptions{Name: "View Party"}

		// 10 parties, the 3 invitations and the "Create New Party" card
		assertPage("10", "0", "0h 0m", 14, 0)

		helpers.Ok(t, button(declined, "Decline").Click(), "could not decline")
		helpers.Ok(t, asserter.Locator(card(declined)).ToHaveCount(0), "expected the declined invitation to be gone")
		assertPage("10", "0", "0h 0m", 13, 0)

		// Accept both before either is answered, so that the first answer replaces the second one's button.
		requests := make(chan playwright.Route, 2)
		helpers.Ok(t, page.Route("**/party_members", func(route playwright.Route) { requests <- route }), "could not hold requests")
		nextRequest := func() playwright.Route {
			t.Helper()
			select {
			case route := <-requests:
				return route
			case <-time.After(10 * time.Second):
				t.Fatal("expected a request to accept the invitation")
				return nil
			}
		}
		helpers.Ok(t, button(accepted, "Accept").Click(), "could not accept")
		first := nextRequest()
		helpers.Ok(t, button(alsoAccepted, "Accept").Click(), "could not accept")
		second := nextRequest()

		helpers.Ok(t, first.Continue(), "could not continue the first request")
		helpers.Ok(t, asserter.Locator(card(accepted).GetByRole("link", viewParty)).ToBeVisible(), "expected to be in the party")
		// The list only shows the 10 newest parties.
		assertPage("11", "2", "3h 0m", 12, 2)

		// The stats are updated again the second time.
		helpers.Ok(t, second.Continue(), "could not continue the second request")
		helpers.Ok(t, asserter.Locator(card(alsoAccepted).GetByRole("link", viewParty)).ToBeVisible(), "expected to be in the party")
		assertPage("12", "3", "3h 30m", 11, 3)

		helpers.Ok(t, page.Unroute("**/party_members"), "could not stop holding requests")

		// If only the refresh fails, the user is not told to try accepting again.
		unrefreshed := invite(helpers.PartyConfig{NumMembers: 2})
		_, err = page.Reload()
		helpers.Ok(t, err, "could not reload the page")
		helpers.Ok(t, page.Route("**/profile", func(route playwright.Route) {
			_ = route.Fulfill(playwright.RouteFulfillOptions{Status: playwright.Int(500)})
		}), "could not break the refresh")
		_, err = page.ExpectResponse("**/profile", func() error { return button(unrefreshed, "Accept").Click() })
		helpers.Ok(t, err, "expected a refresh after accepting")
		helpers.Ok(t, asserter.Locator(card(unrefreshed).GetByRole("link", viewParty)).ToBeVisible(), "expected to be in the party")
		helpers.Ok(t, asserter.Locator(page.Locator("#htmx-error")).ToHaveCount(0), "expected no error message")
		helpers.Ok(t, page.Unroute("**/profile"), "could not repair the refresh")

		// Declining the only invitation without being in a party leaves the empty state.
		_, err = testConn.Exec(ctx, `DELETE FROM party_members WHERE id_member = $1`, account.ProfileID)
		helpers.Ok(t, err, "failed to leave the parties")
		last := invite(helpers.PartyConfig{NumMembers: 2})
		_, err = page.Reload()
		helpers.Ok(t, err, "could not reload the page")
		assertPage("0", "0", "0h 0m", 2, 0)
		helpers.Ok(t, button(last, "Decline").Click(), "could not decline")
		helpers.Ok(t, asserter.Locator(page.Locator("#party-list").GetByText("You're not in any parties yet")).ToBeVisible(), "expected an empty party list")
		assertPage("0", "0", "0h 0m", 0, 0)
	}
}

func testCanEditProfile(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		currentAccount := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{
			Email:     "buddy@santa.com",
			Password:  "anotherpassword",
			FirstName: "Buddy",
			LastName:  "TheElf",
		})

		helpers.LoginAs(t, page, currentAccount)

		pageAssertions := playwright.NewPlaywrightAssertions()

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/profile", appPort))
		helpers.Ok(t, err, "could not goto profile page")

		newName := "NewName"
		newLastName := "NewLastName"

		nameCases := []struct {
			expectedNameValue string
			formField         helpers.FormField
		}{
			{
				expectedNameValue: fmt.Sprintf("%s TheElf", newName),
				formField:         helpers.FormField{Label: "First Name", Value: newName},
			},
			{
				expectedNameValue: fmt.Sprintf("%s %s", newName, newLastName),
				formField:         helpers.FormField{Label: "Last Name", Value: newLastName},
			},
		}

		// Test the profile fields for changes
		for _, field := range nameCases {
			// navigate to profile edit page
			helpers.Ok(t, page.Locator("text=Edit Profile").Click(), "failed to click the 'Edit Profile' link")

			curURL := page.URL()
			helpers.Assert(t, curURL == fmt.Sprintf("http://localhost:%s/profile/edit", appPort), "expected to be on the edit profile page, got %s", curURL)

			// fill in specific field
			helpers.FillInField(t, field.formField, page)

			// persist changes
			helpers.Ok(t, page.Locator("button:has-text('Save Changes')").Click(), "Could not click the 'Save Changes' button")

			curURL = page.URL()
			helpers.Assert(t, curURL == fmt.Sprintf("http://localhost:%s/profile", appPort), "expected to be on the profile page, got %s", curURL)

			helpers.Ok(t, pageAssertions.Locator(page.Locator("#profile-name")).ToHaveText(field.expectedNameValue), "expected profile name field to have value %s", field.expectedNameValue)

			helpers.InfoFlashMessageShouldBe(t, page, pageAssertions, "Edited your profile!")
		}

		newEmail := "new@email.com"
		newPassword := "1NewPassword"

		// check email update

		helpers.Ok(t, page.Locator("text=Edit Profile").Click(), "failed to click the 'Edit Profile' link")

		curURL := page.URL()
		helpers.Assert(t, curURL == fmt.Sprintf("http://localhost:%s/profile/edit", appPort), "expected to be on the edit profile page, got %s", curURL)

		// fill in email field
		helpers.FillInField(t, helpers.FormField{Value: newEmail, Label: "Email Address"}, page)
		helpers.FillInField(t, helpers.FormField{Value: "anotherpassword", Label: "Current Password"}, page)

		// persist changes
		helpers.Ok(t, page.Locator("button:has-text('Save Changes')").Click(), "Could not click the 'Save Changes' button")

		curURL = page.URL()
		helpers.Assert(t, curURL == fmt.Sprintf("http://localhost:%s/profile", appPort), "expected to be on the profile page, got %s", curURL)

		// logout and then login to try the new email
		logoutViaDropdown(t, page)

		// login with the new email
		loginThroughUI(t, page, newEmail, "anotherpassword")

		// check password update

		helpers.Ok(t, page.Locator("text=Edit Profile").Click(), "failed to click the 'Edit Profile' link")

		curURL = page.URL()
		helpers.Assert(t, curURL == fmt.Sprintf("http://localhost:%s/profile/edit", appPort), "expected to be on the edit profile page, got %s", curURL)

		// fill in password fields
		helpers.FillInField(t, helpers.FormField{Value: "anotherpassword", Label: "Current Password"}, page)
		helpers.FillInField(t, helpers.FormField{Value: newPassword, Label: "New Password"}, page, playwright.PageGetByLabelOptions{Exact: playwright.Bool(true)})
		helpers.FillInField(t, helpers.FormField{Value: newPassword, Label: "Confirm New Password"}, page)

		// persist changes
		helpers.Ok(t, page.Locator("button:has-text('Save Changes')").Click(), "Could not click the 'Save Changes' button")

		curURL = page.URL()
		helpers.Assert(t, curURL == fmt.Sprintf("http://localhost:%s/profile", appPort), "expected to be on the profile page, got %s", curURL)

		// logout and then login to try the new email
		logoutViaDropdown(t, page)

		// login with the new email
		loginThroughUI(t, page, newEmail, newPassword)
	}
}

func testEmailChangeShowsInvitations(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		owner := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "santa@santa.com", Password: "anotherpassword", FirstName: "Santa", LastName: "Claus"})
		account := helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})
		partyName, partyID := helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, helpers.PartyConfig{NumMovies: 1, CurrentAccount: owner, CurrentUserOwns: true})
		asserter := playwright.NewPlaywrightAssertions()

		helpers.LoginAs(t, page, owner)
		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/parties/%d", appPort, partyID))
		helpers.Ok(t, err, "could not goto party page")
		helpers.Ok(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Invite", Exact: playwright.Bool(true)}).Click(), "could not open the invite modal")
		helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "Buddy@Elf.com"}, page)
		helpers.Ok(t, page.GetByRole("button", playwright.PageGetByRoleOptions{Name: "Send Invite"}).Click(), "could not send the invite")
		helpers.Ok(t, asserter.Locator(page.Locator("#invite-modal-body").GetByText("Buddy@Elf.com")).ToBeVisible(), "expected the pending invite")

		buddy := helpers.NewIsolatedPage(t, page)
		helpers.LoginAs(t, buddy, account)
		_, err = buddy.Goto(fmt.Sprintf("http://localhost:%s/profile", appPort))
		helpers.Ok(t, err, "could not goto profile page")
		card := buddy.Locator("#party-list > .party-card").Filter(playwright.LocatorFilterOptions{HasText: partyName})
		helpers.Ok(t, asserter.Locator(buddy.Locator("#profile-name")).ToBeVisible(), "expected the profile page")
		helpers.Ok(t, asserter.Locator(card).ToHaveCount(0), "expected no invitation yet")

		helpers.Ok(t, buddy.Locator("text=Edit Profile").Click(), "failed to click the 'Edit Profile' link")
		helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: "buddy@elf.com"}, buddy)
		helpers.FillInField(t, helpers.FormField{Label: "Current Password", Value: "anotherpassword"}, buddy)
		helpers.Ok(t, buddy.Locator("button:has-text('Save Changes')").Click(), "could not save the profile")
		helpers.InfoFlashMessageShouldBe(t, buddy, asserter, "Edited your profile!")

		helpers.Ok(t, card.GetByRole("button", playwright.LocatorGetByRoleOptions{Name: "Accept"}).Click(), "expected an invitation to accept")
		helpers.Ok(t, asserter.Locator(card.GetByRole("link", playwright.LocatorGetByRoleOptions{Name: "View Party"})).ToBeVisible(), "expected to be in the party")
	}
}

func testProfileEditErrors(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "taken@santa.com", Password: "anotherpassword", FirstName: "Jovie", LastName: "Elf"})
		helpers.LoginAs(t, page, helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{
			Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf",
		}))
		pageAssertions := playwright.NewPlaywrightAssertions()

		_, err := page.Goto(fmt.Sprintf("http://localhost:%s/profile/edit", appPort))
		helpers.Ok(t, err, "could not goto the edit profile page")
		helpers.Ok(t, pageAssertions.Locator(page.Locator("#passwordRules")).ToBeVisible(), "expected the password rules to be shown")
		helpers.Ok(t, pageAssertions.Locator(page.Locator(".invalid-feedback:visible")).ToHaveCount(0), "expected no errors before submitting")
		helpers.FillInField(t, helpers.FormField{Label: "First Name", Value: "Bud"}, page)

		// Every step continues on the form that the previous one was rejected with.
		steps := []struct {
			fields       map[string]string
			invalidField string
			message      string
		}{
			{map[string]string{"email": "taken@santa.com"}, "currentPassword", "Current password is required"},
			{map[string]string{"currentPassword": "wrong"}, "currentPassword", "Current password is incorrect"},
			{map[string]string{"currentPassword": "anotherpassword"}, "email", "This email address is already in use"},
			{map[string]string{"email": "buddy@santa.com", "currentPassword": "anotherpassword", "newPassword": "weakpassword", "confirmPassword": "weakpassword"}, "newPassword", "Password does not meet the requirements below"},
			{map[string]string{"currentPassword": "anotherpassword", "newPassword": "1NewPassword", "confirmPassword": "other"}, "confirmPassword", "Passwords do not match"},
			{map[string]string{"email": "taken@santa.com", "currentPassword": "anotherpassword", "newPassword": "1NewPassword", "confirmPassword": "1NewPassword"}, "email", "This email address is already in use"},
			{map[string]string{"email": strings.Repeat("a", 100) + "@santa.com", "currentPassword": "anotherpassword"}, "email", "Email must be 100 characters or fewer"},
			{map[string]string{"email": "foo", "currentPassword": "anotherpassword"}, "email", "Enter a valid email address, like name@example.com"},
		}
		for _, step := range steps {
			for id, value := range step.fields {
				helpers.Ok(t, page.Locator("#"+id).Fill(value), "could not fill in %s", id)
			}
			helpers.Ok(t, page.Locator("button:has-text('Save Changes')").Click(), "Could not click the 'Save Changes' button")

			helpers.Ok(t, pageAssertions.Locator(page.Locator(".invalid-feedback:visible")).ToHaveText(step.message), "expected only the message %q", step.message)
			helpers.Ok(t, pageAssertions.Locator(page.Locator(".is-invalid")).ToHaveId(step.invalidField), "expected only %s to be marked", step.invalidField)
			helpers.Ok(t, pageAssertions.Locator(page.Locator("#"+step.invalidField)).ToBeFocused(), "expected %s to be focused", step.invalidField)
			helpers.Ok(t, pageAssertions.Locator(page.Locator("input[type=password].is-valid")).ToHaveCount(0), "expected no cleared password to be marked valid")
			helpers.Ok(t, pageAssertions.Locator(page.Locator("#firstName")).ToHaveValue("Bud"), "expected the other edits to be kept")
			wantHints := 0
			if step.fields["newPassword"] != "" && step.invalidField != "newPassword" {
				wantHints = 1
			}
			helpers.Ok(t, pageAssertions.Locator(page.Locator("#newPasswordCleared:visible")).ToHaveCount(wantHints), "expected a hint only when a new password without an error was cleared")
			if email, ok := step.fields["email"]; ok {
				helpers.Ok(t, pageAssertions.Locator(page.Locator("#email")).ToHaveValue(email), "expected the email to be kept")
			}
		}

		// editing another field keeps the message, and editing the rejected one removes it
		email := page.Locator("#email")
		helpers.Ok(t, page.Locator("#lastName").Fill("Elf"), "could not fill in the last name")
		helpers.Ok(t, pageAssertions.Locator(page.Locator("#emailFeedback")).ToBeVisible(), "expected the message to stay")
		helpers.Ok(t, pageAssertions.Locator(email).ToHaveAttribute("aria-invalid", "true"), "expected the email to stay invalid")
		helpers.Ok(t, pageAssertions.Locator(email).ToHaveAttribute("aria-describedby", "emailFeedback"), "expected the message to stay linked")
		helpers.Ok(t, email.Fill(""), "could not empty the email")
		helpers.Ok(t, pageAssertions.Locator(page.Locator(".invalid-feedback:visible")).ToHaveCount(0), "expected the message to be removed")
		helpers.Ok(t, pageAssertions.Locator(email).ToHaveAttribute("aria-invalid", "false"), "expected the email not to be marked before saving")
		helpers.Ok(t, pageAssertions.Locator(page.Locator("#email[aria-describedby]")).ToHaveCount(0), "expected the message to be unlinked")
	}
}

func testRejectedProfileFocusesFirstInvalidField(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		helpers.LoginAs(t, page, helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{
			Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf",
		}))
		checker := playwright.NewPlaywrightAssertions()
		formURL := fmt.Sprintf("http://localhost:%s/profile/edit", appPort)
		save := func(t *testing.T, fields map[string]string) {
			t.Helper()
			_, err := page.Goto(formURL)
			helpers.Ok(t, err, "could not goto the edit profile page")
			helpers.ExpectNoFocus(t, page)
			for id, value := range fields {
				helpers.Ok(t, page.Locator("#"+id).Fill(value), "could not fill in %s", id)
			}
			helpers.Ok(t, page.Locator("button:has-text('Save Changes')").Click(), "could not save")
		}

		tests := map[string]struct {
			fields map[string]string
			// In page order
			invalid []string
		}{
			"both names":    {map[string]string{"firstName": "", "lastName": ""}, []string{"firstName", "lastName"}},
			"last name":     {map[string]string{"lastName": ""}, []string{"lastName"}},
			"email":         {map[string]string{"email": "foo", "currentPassword": "anotherpassword"}, []string{"email"}},
			"all passwords": {map[string]string{"newPassword": "weak", "confirmPassword": "other", "currentPassword": "wrong"}, []string{"newPassword", "confirmPassword", "currentPassword"}},
			"two passwords": {map[string]string{"newPassword": "1NewPassword", "confirmPassword": "other", "currentPassword": "wrong"}, []string{"confirmPassword", "currentPassword"}},
			"last password": {map[string]string{"email": "new@santa.com"}, []string{"currentPassword"}},
		}
		// The low height is about what the soft keyboard leaves
		for _, height := range []int{844, 450} {
			for name, tc := range tests {
				t.Run(fmt.Sprintf("%s, height %d", name, height), func(t *testing.T) {
					helpers.UsePhoneSize(t, page, height)
					save(t, tc.fields)

					helpers.Ok(t, checker.Locator(page.Locator("main .is-invalid")).ToHaveCount(len(tc.invalid)), "expected the errors %v", tc.invalid)
					for i, id := range tc.invalid {
						helpers.Ok(t, checker.Locator(page.Locator("main .is-invalid").Nth(i)).ToHaveId(id), "expected an error for %s", id)
					}
					helpers.Ok(t, checker.Locator(page.Locator("#"+tc.invalid[0])).ToBeFocused(), "expected the first invalid field to be focused")
					helpers.ExpectFieldInView(t, page, tc.invalid[0])
				})
			}
		}

		t.Run("too many wrong passwords", func(t *testing.T) {
			helpers.UsePhoneSize(t, page, 844)
			// The hidden message of a page without errors does not match
			message := page.Locator("#currentPassword.is-invalid ~ #currentPasswordFeedback")

			// The correct password with an invalid email starts the count again
			save(t, map[string]string{"email": "foo", "currentPassword": "anotherpassword"})
			for range 10 {
				save(t, map[string]string{"email": "new@santa.com", "currentPassword": "wrong"})
				helpers.Ok(t, checker.Locator(message).ToHaveText("Current password is incorrect"), "expected the password to be incorrect")
			}

			save(t, map[string]string{"email": "new@santa.com", "currentPassword": "anotherpassword"})
			helpers.Ok(t, checker.Locator(message).ToHaveText(regexp.MustCompile(`^\s*Too many failed attempts\. Try again in \d+ minutes\.\s*$`)), "expected the password to be refused")
			helpers.Ok(t, checker.Locator(page.Locator("#currentPassword")).ToBeFocused(), "expected the current password to be focused")
			helpers.ExpectFieldInView(t, page, "currentPassword")
		})

		save(t, map[string]string{"firstName": "Bud"})
		helpers.InfoFlashMessageShouldBe(t, page, checker, "Edited your profile!")
		helpers.ExpectNoFocus(t, page)
	}
}

func testPasswordChangeEndsOtherSessions(ctx context.Context, testConn *pgxpool.Pool, page playwright.Page, appPort string) func(t *testing.T) {
	return func(t *testing.T) {
		helpers.Setup(ctx, t, testConn, page)
		helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "buddy@santa.com", Password: "anotherpassword", FirstName: "Buddy", LastName: "TheElf"})

		loginURL := fmt.Sprintf("http://localhost:%s/login", appPort)
		profileURL := fmt.Sprintf("http://localhost:%s/profile", appPort)
		pageAssertions := playwright.NewPlaywrightAssertions()

		otherPage := helpers.NewIsolatedPage(t, page)

		for _, p := range []playwright.Page{page, otherPage} {
			_, err := p.Goto(loginURL)
			helpers.Ok(t, err, "could not goto login page")
			loginThroughUI(t, p, "buddy@santa.com", "anotherpassword")
		}

		newPassword := "1NewPassword"
		helpers.Ok(t, page.Locator("text=Edit Profile").Click(), "failed to click the 'Edit Profile' link")
		helpers.FillInField(t, helpers.FormField{Value: "anotherpassword", Label: "Current Password"}, page)
		helpers.FillInField(t, helpers.FormField{Value: newPassword, Label: "New Password"}, page, playwright.PageGetByLabelOptions{Exact: playwright.Bool(true)})
		helpers.FillInField(t, helpers.FormField{Value: newPassword, Label: "Confirm New Password"}, page)
		helpers.Ok(t, page.Locator("button:has-text('Save Changes')").Click(), "Could not click the 'Save Changes' button")

		// the session that changed the password stays logged in
		helpers.Ok(t, pageAssertions.Page(page).ToHaveURL(profileURL), "expected to be on the profile page")
		helpers.InfoFlashMessageShouldBe(t, page, pageAssertions, "Edited your profile!")
		_, err := page.Reload()
		helpers.Ok(t, err, "could not reload profile page")
		helpers.Ok(t, pageAssertions.Page(page).ToHaveURL(profileURL), "expected to still be logged in")

		// the other one has to log in again
		_, err = otherPage.Goto(profileURL)
		helpers.Ok(t, err, "could not goto profile page")
		helpers.Ok(t, pageAssertions.Page(otherPage).ToHaveURL(loginURL), "expected the other session to be logged out")
		helpers.Ok(t, pageAssertions.Locator(otherPage.Locator(".alert-danger")).ToHaveText("Please log in first."), "expected to be asked to log in")

		loginThroughUI(t, otherPage, "buddy@santa.com", newPassword)
	}
}

func logoutViaDropdown(t *testing.T, page playwright.Page) {
	t.Helper()
	err := page.Locator(".dropdown > #user-nav-dropdown-btn").Click()
	helpers.Ok(t, err, "failed to click dropown button")

	err = page.Locator("text=Sign Out").Click()
	helpers.Ok(t, err, "failed to click link to sign out")
}

func loginThroughUI(t *testing.T, page playwright.Page, email, password string) {
	t.Helper()

	curURL := page.URL()
	helpers.Assert(t, strings.Contains(curURL, "/login"), "expected to be on login page, got %s", curURL)

	helpers.FillInField(t, helpers.FormField{Label: "Email Address", Value: email}, page)
	helpers.FillInField(t, helpers.FormField{Label: "Password", Value: password}, page)

	err := page.Locator("button:has-text('Sign In')").Click()
	helpers.Ok(t, err, "could not click Sign In button")

	curURL = page.URL()
	helpers.Assert(t, strings.Contains(curURL, "/profile"), "expected to be on profile page, got %s", curURL)
}

func setupProfileViewData(ctx context.Context, t *testing.T, testConn *pgxpool.Pool, currentAccount helpers.TestAccountInfo) {
	// user not in any party
	helpers.SeedAccountWithProfile(ctx, t, testConn, helpers.TestAccountInfo{Email: "anotheruser@gmail.com", Password: "anotherpassword", FirstName: "Another", LastName: "User"})
	partyCfgs := []helpers.PartyConfig{
		{
			NumMembers:       2,
			NumMovies:        8,
			NumWatchedMovies: 7,
			MovieRuntime:     125,
			CurrentAccount:   currentAccount,
		},
		{
			NumMembers:       3,
			NumMovies:        9,
			NumWatchedMovies: 6,
			MovieRuntime:     120,
			CurrentAccount:   currentAccount,
		},
		{
			NumMembers:       1,
			NumMovies:        5,
			NumWatchedMovies: 3,
			MovieRuntime:     94,
			CurrentAccount:   currentAccount,
		},
		{
			NumMembers:       2,
			NumMovies:        5,
			NumWatchedMovies: 3,
			MovieRuntime:     120,
		},
	}

	for _, partyCfg := range partyCfgs {
		helpers.SeedPartyWithUsersAndMovies(ctx, t, testConn, partyCfg)
	}
}
