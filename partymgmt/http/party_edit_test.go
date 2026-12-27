package http_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/testhelpers"
)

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
