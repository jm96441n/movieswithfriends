package http_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

// TestRoutes_InvalidText sends text that Postgres cannot store.
func TestRoutes_InvalidText(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_invalid_text_schema")
	app := newPartyApp(t, connPool)
	f := seedPartyFixture(ctx, t, connPool)
	idParty := fmt.Sprint(f.idParty)
	editPath := "/parties/" + idParty + "/edit"

	// The tests share the log and the database state, so they do not run in parallel.
	for kind, text := range map[string]string{"NUL": "Submitted\x00", "invalid UTF-8": "Submitted\xff"} {
		for name, tc := range map[string]struct {
			method, target string
			form           url.Values
		}{
			"party creation":                   {http.MethodPost, "/parties", url.Values{"partyName": {text}}},
			"party creation through the query": {http.MethodPost, "/parties?" + url.Values{"partyName": {text}}.Encode(), nil},
			"party edit":                       {http.MethodPost, editPath, url.Values{"partyName": {text}}},
			"invitation":                       {http.MethodPost, "/invitations", url.Values{"partyID": {idParty}, "email": {text + "@example.com"}}},
			"movie search":                     {http.MethodGet, "/movies?" + url.Values{"search": {text}}.Encode(), nil},
		} {
			for _, htmx := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s in %s, htmx %t", kind, name, htmx), func(t *testing.T) {
					app.errorLog.Reset()
					app.infoLog.Reset()
					before := databaseState(ctx, t, connPool)

					rec := app.send(f.idOwner, tc.method, tc.target, tc.form, htmx)
					testhelpers.Equals(t, http.StatusBadRequest, rec.Code)
					testhelpers.Equals(t, "Bad Request\n", rec.Body.String())
					testhelpers.Equals(t, "", app.errorLog.String())
					testhelpers.Assert(t, !strings.Contains(app.infoLog.String(), "Submitted"), "expected the text not to be logged, got %s", app.infoLog)
					testhelpers.Equals(t, before, databaseState(ctx, t, connPool))
				})
			}
		}
	}

	t.Run("valid Unicode is saved", func(t *testing.T) {
		for i, text := range []string{"José", "Jose\u0301", "🎬👩‍👩‍👧", "שלום \u202bمرحبا\u202c", "\uFFFD"} {
			email := identityaccess.NormalizeEmail(fmt.Sprintf("%s%d@example.com", strings.ReplaceAll(text, " ", ""), i))
			testhelpers.Equals(t, http.StatusSeeOther, app.send(f.idOwner, http.MethodPost, "/parties", url.Values{"partyName": {text}}, false).Code)
			testhelpers.Equals(t, http.StatusSeeOther, app.send(f.idOwner, http.MethodPost, editPath, url.Values{"partyName": {text}}, false).Code)
			testhelpers.Equals(t, http.StatusOK, app.send(f.idOwner, http.MethodPost, "/invitations", url.Values{"partyID": {idParty}, "email": {email}}, true).Code)
			testhelpers.Equals(t, http.StatusOK, app.send(f.idOwner, http.MethodGet, "/movies?"+url.Values{"search": {text}}.Encode(), nil, true).Code)

			var parties, invitations int
			err := connPool.QueryRow(ctx, "select (select count(*) from parties where name = $1), (select count(*) from invitations where email = $2)", text, email).Scan(&parties, &invitations)
			testhelpers.Ok(t, err, "failed to count rows")
			testhelpers.Equals(t, 2, parties)
			testhelpers.Equals(t, 1, invitations)
		}
	})
}
