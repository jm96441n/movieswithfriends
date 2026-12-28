package http_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

func TestFragments_KeepFlashMessagesForNextPage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_flash_messages_schema")
	fixture := seedPartyFixture(ctx, t, connPool)

	const message = "a pending message"
	tests := map[string]struct{ method, target string }{
		"search results": {method: http.MethodGet, target: "/movies?search=heat"},
		// Neither changes anything, because the owner is a member already.
		"accepted invitation": {method: http.MethodPost, target: fmt.Sprintf("/party_members?partyID=%d", fixture.idParty)},
		"declined invitation": {method: http.MethodDelete, target: fmt.Sprintf("/invitations?partyID=%d", fixture.idParty)},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			app := newPartyApp(t, connPool)
			handler := app.handlerFor(fixture.idOwner)
			rec := httptest.NewRecorder()
			web.NewFlashMessager(slog.New(slog.DiscardHandler), app.cookieStore).
				SetInfoFlashMessage(rec, httptest.NewRequest(http.MethodGet, "/", nil), message)
			cookies := rec.Result().Cookies()

			// send makes the request like a browser, which keeps its cookies unless the response replaces them.
			send := func(method, target string, htmx bool) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, target, nil)
				if htmx {
					req.Header.Set("HX-Request", "true")
				}
				for _, c := range cookies {
					req.AddCookie(c)
				}
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				testhelpers.Equals(t, http.StatusOK, rec.Code)
				if replaced := rec.Result().Cookies(); len(replaced) > 0 {
					cookies = replaced
				}
				return rec
			}

			fragment := send(tc.method, tc.target, true)
			testhelpers.Assert(t, !strings.Contains(fragment.Body.String(), "<html"), "expected a fragment, got %s", fragment.Body)
			if got := len(fragment.Result().Cookies()); got != 0 {
				t.Errorf("expected the fragment not to set cookies, got %d", got)
			}
			for i, want := range []int{1, 0} {
				if got := strings.Count(send(http.MethodGet, "/parties/", false).Body.String(), message); got != want {
					t.Errorf("expected the message %d times on page %d after the fragment, got %d", want, i+1, got)
				}
			}
		})
	}
}
