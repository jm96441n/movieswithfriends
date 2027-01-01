package http_test

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/testhelpers"
)

var removeButton = regexp.MustCompile(`(?s)<button[^>]*/remove"[^>]*>`)

// membersCard returns the part of the settings page from the heading of the members to the end of the content.
func membersCard(t *testing.T, body string) string {
	t.Helper()
	_, card, found := strings.Cut(body, ">Members</h2>")
	testhelpers.Assert(t, found, "expected the members card")
	card, _, found = strings.Cut(card, "</main>")
	testhelpers.Assert(t, found, "expected the end of the content")
	return card
}

func TestPartySettings(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_party_settings_schema")
	t.Cleanup(connPool.Close)
	app := newPartyApp(t, connPool)

	// The tests share the recorded flash messages, so they do not run in parallel.
	t.Run("the form has the current name", func(t *testing.T) {
		f := seedPartyFixture(ctx, t, connPool)
		_, err := connPool.Exec(ctx, "update parties set name = $1 where id_party = $2", `Tom & "Jerry" <3`, f.idParty)
		testhelpers.Ok(t, err, "failed to set name")

		rec := app.send(f.idOwner, http.MethodGet, fmt.Sprintf("/parties/%d/edit", f.idParty), nil, false)
		testhelpers.Equals(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		testhelpers.Assert(t, strings.Contains(body, `value="Tom &amp; &#34;Jerry&#34; &lt;3"`), "expected the escaped name in the form")
		testhelpers.Assert(t, strings.Contains(body, `maxlength="100"`), "expected the maximum length")
		testhelpers.Assert(t, !strings.Contains(body, "is-invalid") && !strings.Contains(body, "aria-invalid"), "expected no error")
	})

	t.Run("the members are listed, and all but the owner can be removed", func(t *testing.T) {
		f := seedPartyFixture(ctx, t, connPool)
		_, err := connPool.Exec(ctx, `update party_members set created_at = case id_member when $2 then timestamp '2026-03-04 12:00' else timestamp '2026-01-02 12:00' end
			where id_party = $1`, f.idParty, f.idMember)
		testhelpers.Ok(t, err, "failed to set join dates")

		rec := app.send(f.idOwner, http.MethodGet, fmt.Sprintf("/parties/%d/edit", f.idParty), nil, false)
		testhelpers.Equals(t, http.StatusOK, rec.Code)
		card := membersCard(t, rec.Body.String())
		for _, want := range []string{">Olive Test</h6>", ">Mia Test</h6>", "Joined Jan 02, 2026", "Joined Mar 04, 2026"} {
			testhelpers.Assert(t, strings.Count(card, want) == 1, "expected %q once in %s", want, card)
		}
		owner, member, _ := strings.Cut(card, ">Mia Test</h6>")
		testhelpers.Assert(t, strings.Contains(owner, ">Owner</span>") && !strings.Contains(member, ">Owner</span>"), "expected the badge only for the owner in %s", card)
		testhelpers.Assert(t, !strings.Contains(card, "Nobody else has joined yet."), "unexpected hint in %s", card)

		testhelpers.Equals(t, 1, strings.Count(card, "<button"))
		buttons := removeButton.FindAllString(member, -1)
		testhelpers.Equals(t, 1, len(buttons))
		for _, want := range []string{
			`type="button"`,
			`aria-label="Remove Mia Test"`,
			fmt.Sprintf(`hx-post="/parties/%d/members/%d/remove"`, f.idParty, f.idMember),
			`hx-confirm="Remove Mia Test from the party? The movies they added that are not watched yet are deleted, and the current invite link stops working."`,
		} {
			testhelpers.Assert(t, strings.Contains(buttons[0], want), "expected %q in %s", want, buttons[0])
		}
	})

	t.Run("the names of members are escaped", func(t *testing.T) {
		f := seedPartyFixture(ctx, t, connPool)
		_, err := connPool.Exec(ctx, "update profiles set first_name = $1, last_name = $2 where id_profile = $3", `Mia "M" & 'Co'`, `<b>Smith`, f.idMember)
		testhelpers.Ok(t, err, "failed to set name")

		rec := app.send(f.idOwner, http.MethodGet, fmt.Sprintf("/parties/%d/edit", f.idParty), nil, false)
		testhelpers.Equals(t, http.StatusOK, rec.Code)
		card := membersCard(t, rec.Body.String())
		const escaped = "Mia &#34;M&#34; &amp; &#39;Co&#39; &lt;b&gt;Smith"
		for _, want := range []string{">" + escaped + "</h6>", `aria-label="Remove ` + escaped + `"`, `hx-confirm="Remove ` + escaped + ` from the party?`} {
			testhelpers.Assert(t, strings.Contains(card, want), "expected %q in %s", want, card)
		}
		testhelpers.Assert(t, !strings.Contains(card, "<b>"), "expected no markup from the name in %s", card)
	})

	t.Run("the owner is the only member", func(t *testing.T) {
		f := seedPartyFixture(ctx, t, connPool)
		_, err := connPool.Exec(ctx, "delete from party_members where id_party = $1 and id_member = $2", f.idParty, f.idMember)
		testhelpers.Ok(t, err, "failed to delete member")

		rec := app.send(f.idOwner, http.MethodGet, fmt.Sprintf("/parties/%d/edit", f.idParty), nil, false)
		testhelpers.Equals(t, http.StatusOK, rec.Code)
		card := membersCard(t, rec.Body.String())
		for _, want := range []string{">Olive Test</h6>", "Nobody else has joined yet."} {
			testhelpers.Assert(t, strings.Contains(card, want), "expected %q in %s", want, card)
		}
		testhelpers.Assert(t, !strings.Contains(card, "<button"), "expected no button in %s", card)
	})

	t.Run("a valid name is saved", func(t *testing.T) {
		f := seedPartyFixture(ctx, t, connPool)
		before := databaseState(ctx, t, connPool)
		app.flash.infos = nil

		rec := app.send(f.idOwner, http.MethodPost, fmt.Sprintf("/parties/%d/edit", f.idParty), url.Values{"partyName": {"  Renamed Club "}}, false)
		testhelpers.Equals(t, http.StatusSeeOther, rec.Code)
		testhelpers.Equals(t, fmt.Sprintf("/parties/%d", f.idParty), rec.Header().Get("Location"))
		testhelpers.Equals(t, []string{"Party successfully renamed!"}, app.flash.infos)

		var name string
		testhelpers.Ok(t, connPool.QueryRow(ctx, "select name from parties where id_party = $1", f.idParty).Scan(&name), "failed to get name")
		testhelpers.Equals(t, "Renamed Club", name)

		after := databaseState(ctx, t, connPool)
		delete(before, "parties")
		delete(after, "parties")
		testhelpers.Equals(t, before, after)
	})

	invalid := map[string]struct{ name, wantMessage, otherMessage string }{
		"empty":           {"", "Party Name is required", "characters or fewer"},
		"only whitespace": {"   ", "Party Name is required", "characters or fewer"},
		"too long":        {strings.Repeat("é", 101), "Party Name must be 100 characters or fewer", "is required"},
	}
	for name, tc := range invalid {
		t.Run("an invalid name is rejected: "+name, func(t *testing.T) {
			f := seedPartyFixture(ctx, t, connPool)
			before := databaseState(ctx, t, connPool)
			page := app.send(f.idOwner, http.MethodGet, fmt.Sprintf("/parties/%d/edit", f.idParty), nil, false)
			testhelpers.Equals(t, http.StatusOK, page.Code)
			app.flash.errors, app.flash.infos = nil, nil

			rec := app.send(f.idOwner, http.MethodPost, fmt.Sprintf("/parties/%d/edit", f.idParty), url.Values{"partyName": {tc.name}}, false)
			testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
			body := rec.Body.String()
			for _, want := range []string{
				tc.wantMessage,
				fmt.Sprintf(`value="%s"`, tc.name),
				"is-invalid",
				`aria-invalid="true" aria-describedby="partyNameFeedback"`,
				fmt.Sprintf(`action="/parties/%d/edit"`, f.idParty),
			} {
				testhelpers.Assert(t, strings.Contains(body, want), "expected %q", want)
			}
			card := membersCard(t, body)
			testhelpers.Equals(t, 1, len(removeButton.FindAllString(card, -1)))
			testhelpers.Equals(t, membersCard(t, page.Body.String()), card)
			testhelpers.Assert(t, !strings.Contains(body, tc.otherMessage), "unexpected %q", tc.otherMessage)
			testhelpers.Assert(t, len(app.flash.errors)+len(app.flash.infos) == 0, "expected no flash message")
			testhelpers.Equals(t, before, databaseState(ctx, t, connPool))
		})
	}

	t.Run("only the owner gets a link", func(t *testing.T) {
		f := seedPartyFixture(ctx, t, connPool)
		link := fmt.Sprintf(`href="/parties/%d/edit"`, f.idParty)
		for _, path := range []string{fmt.Sprintf("/parties/%d", f.idParty), "/parties/"} {
			for idWatcher, want := range map[int]bool{f.idOwner: true, f.idMember: false} {
				rec := app.send(idWatcher, http.MethodGet, path, nil, false)
				testhelpers.Equals(t, http.StatusOK, rec.Code)
				testhelpers.Equals(t, want, strings.Contains(rec.Body.String(), link))
			}
		}
	})
}
