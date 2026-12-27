package http_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestNewParty(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_new_party_schema")
	t.Cleanup(connPool.Close)
	app := newPartyApp(t, connPool)
	idOwner := insertProfile(ctx, t, connPool, "Olive")

	// The tests share the recorded flash messages, so they do not run in parallel.
	t.Run("the form is empty", func(t *testing.T) {
		rec := app.send(idOwner, http.MethodGet, "/parties/new", nil, false)
		testhelpers.Equals(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		testhelpers.Assert(t, strings.Contains(body, `value=""`), "expected an empty name")
		testhelpers.Assert(t, strings.Contains(body, `maxlength="100"`), "expected the maximum length")
		testhelpers.Assert(t, !strings.Contains(body, "is-invalid") && !strings.Contains(body, "aria-invalid"), "expected no error")
	})

	t.Run("a valid name is saved", func(t *testing.T) {
		app.flash.infos = nil
		longest := strings.Repeat("é", 100)
		rec := app.send(idOwner, http.MethodPost, "/parties", url.Values{"partyName": {"  " + longest + " "}}, false)
		testhelpers.Equals(t, http.StatusSeeOther, rec.Code)
		testhelpers.Equals(t, []string{"Party successfully created!"}, app.flash.infos)

		var idParty int
		var name string
		err := connPool.QueryRow(ctx, "select id_party, name from parties").Scan(&idParty, &name)
		testhelpers.Ok(t, err, "failed to get party")
		testhelpers.Equals(t, fmt.Sprintf("/parties/%d", idParty), rec.Header().Get("Location"))
		testhelpers.Equals(t, longest, name)
	})

	invalid := map[string]struct{ name, wantMessage, otherMessage string }{
		"empty":           {"", "Party Name is required", "characters or fewer"},
		"only whitespace": {"   ", "Party Name is required", "characters or fewer"},
		"too long":        {strings.Repeat("é", 101), "Party Name must be 100 characters or fewer", "is required"},
	}
	for name, tc := range invalid {
		t.Run("an invalid name is rejected: "+name, func(t *testing.T) {
			before := databaseState(ctx, t, connPool)
			app.flash.errors, app.flash.infos = nil, nil
			app.errorLog.Reset()

			rec := app.send(idOwner, http.MethodPost, "/parties", url.Values{"partyName": {tc.name}}, false)
			testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
			body := rec.Body.String()
			for _, want := range []string{
				tc.wantMessage,
				fmt.Sprintf(`value="%s"`, tc.name),
				"is-invalid",
				`aria-invalid="true" aria-describedby="partyNameFeedback"`,
			} {
				testhelpers.Assert(t, strings.Contains(body, want), "expected %q", want)
			}
			testhelpers.Assert(t, !strings.Contains(body, tc.otherMessage), "unexpected %q", tc.otherMessage)
			testhelpers.Assert(t, len(app.flash.errors)+len(app.flash.infos) == 0, "expected no flash message")
			testhelpers.Equals(t, "", app.errorLog.String())
			testhelpers.Equals(t, before, databaseState(ctx, t, connPool))
		})
	}

	t.Run("a failure keeps the name", func(t *testing.T) {
		app.flash.errors = nil
		_, err := connPool.Exec(ctx, "alter table parties add constraint no_club check (name <> 'Movie Club')")
		testhelpers.Ok(t, err, "failed to add constraint")
		rec := app.send(idOwner, http.MethodPost, "/parties", url.Values{"partyName": {"Movie Club"}}, false)
		testhelpers.Equals(t, http.StatusInternalServerError, rec.Code)
		testhelpers.Assert(t, strings.Contains(rec.Body.String(), `value="Movie Club"`), "expected the name in the form")
		testhelpers.Equals(t, []string{"There was an error creating this party, try again."}, app.flash.errors)
	})
}
