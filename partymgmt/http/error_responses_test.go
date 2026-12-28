package http_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	partymgmthttp "github.com/jm96441n/movieswithfriends/partymgmt/http"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

const (
	acceptError  = "There was an error accepting this invite, try again."
	declineError = "There was an error declining this invite, try again."
	loginError   = "There was an issue authenticating you, please log in again."
)

// brokenSession belongs to a user whose profile ID cannot be read.
type brokenSession struct{ fixedSession }

func (brokenSession) GetProfileIDFromSession(context.Context, *http.Request) (int, error) {
	return 0, errors.New("no profile ID")
}

// errorResponse is what a failed request results in: either a redirect with a flash message, or an error status.
type errorResponse struct {
	redirect, flash string
	status          int
}

// assertErrorResponse sends the request as a page request and as an htmx request.
func assertErrorResponse(t *testing.T, conn *pgxpool.Pool, session partymgmthttp.SessionStore, method, target string, form url.Values, want errorResponse) {
	t.Helper()

	for _, htmx := range []bool{false, true} {
		flash := &recordingFlash{}
		logger := slog.New(slog.DiscardHandler)
		partyRepo := store.NewPartyRepository(conn)
		handlers := partymgmthttp.NewHandlers(partymgmthttp.Config{
			Renderer:      &recordingRenderer{},
			Logger:        logger,
			FlashMessager: flash,
			SessionStore:  session,
			NewBaseTemplateData: func(*http.Request, http.ResponseWriter, string) web.BaseTemplateData {
				return web.BaseTemplateData{}
			},
			MoviesService:        partymgmt.NewMovieService(nil, store.NewMoviesRepository(conn)),
			PartyService:         partymgmt.NewPartyService(logger, partyRepo),
			WatcherService:       partymgmt.NewWatcherService(store.NewWatcherRepository(conn)),
			InvitationsService:   partymgmt.NewInvitationsService(store.NewInvitationsRepository(conn)),
			NotificationsService: partymgmt.NewNotificationsService(store.NewNotificationsRepository(conn)),
			PartiesRepository:    partyRepo,
			Telemetry:            &countingTelemetry{},
		})
		routes := web.Routes(logger, fstest.MapFS{}, passthroughMiddlewares{}, handlers)

		req := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		wantStatus, wantLocation, wantHXRedirect := want.status, "", ""
		if htmx {
			req.Header.Set("HX-Request", "true")
		}
		if want.redirect != "" {
			wantStatus, wantLocation = http.StatusSeeOther, want.redirect
			if htmx {
				wantStatus, wantLocation, wantHXRedirect = http.StatusOK, "", want.redirect
			}
		}
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, req)

		testhelpers.Equals(t, wantStatus, rec.Code)
		testhelpers.Equals(t, wantLocation, rec.Header().Get("Location"))
		testhelpers.Equals(t, wantHXRedirect, rec.Header().Get("HX-Redirect"))
		var wantFlashes []string
		if want.flash != "" {
			wantFlashes = []string{want.flash}
		}
		testhelpers.Equals(t, wantFlashes, flash.errors)
	}
}

func TestErrorResponses_WithoutDatabase(t *testing.T) {
	t.Parallel()

	// Every query on a closed pool fails.
	connPool, err := pgxpool.New(context.Background(), "postgres://localhost/unused")
	testhelpers.Ok(t, err, "failed to create pool")
	connPool.Close()

	working, broken := fixedSession{idProfile: 1}, brokenSession{}
	party := url.Values{"partyID": {"1"}}
	databaseDown := errorResponse{status: http.StatusInternalServerError}
	unreadable := errorResponse{status: http.StatusBadRequest}
	login := errorResponse{redirect: "/login", flash: loginError}
	acceptAgain := errorResponse{redirect: "/parties", flash: acceptError}
	declineAgain := errorResponse{redirect: "/parties", flash: declineError}

	tests := map[string]struct {
		session        partymgmthttp.SessionStore
		method, target string
		form           url.Values
		want           errorResponse
	}{
		"parties, database down":      {working, http.MethodGet, "/parties/", nil, databaseDown},
		"movie, database down":        {working, http.MethodGet, "/movies/1", nil, databaseDown},
		"modal, database down":        {working, http.MethodGet, "/movies/1/modal?type=id", nil, databaseDown},
		"modal, broken session":       {broken, http.MethodGet, "/movies/1/modal?type=id", nil, login},
		"modal, unknown type":         {working, http.MethodGet, "/movies/1/modal", nil, errorResponse{status: http.StatusBadRequest}},
		"accept, database down":       {working, http.MethodPost, "/party_members", party, databaseDown},
		"accept, broken session":      {broken, http.MethodPost, "/party_members", party, login},
		"accept, unreadable form":     {working, http.MethodPost, "/party_members?partyID=%zz", nil, unreadable},
		"decline, unreadable form":    {working, http.MethodDelete, "/invitations?partyID=1&a=%zz", nil, unreadable},
		"invite, unreadable form":     {working, http.MethodPost, "/invitations?a=%zz", party, unreadable},
		"new party, unreadable form":  {working, http.MethodPost, "/parties?partyName=%zz", nil, unreadable},
		"new movie, unreadable form":  {working, http.MethodPost, "/movies/create?tmdb_id=%zz", nil, unreadable},
		"add movie, unreadable form":  {working, http.MethodPost, "/party_movies?party_ids[]=%zz", nil, unreadable},
		"movies, malformed query":     {working, http.MethodGet, "/movies?a=%zz", nil, errorResponse{status: http.StatusOK}},
		"accept, invalid party ID":    {working, http.MethodPost, "/party_members", url.Values{"partyID": {"abc"}}, acceptAgain},
		"accept, party ID of zero":    {working, http.MethodPost, "/party_members", url.Values{"partyID": {"0"}}, acceptAgain},
		"decline, database down":      {working, http.MethodDelete, "/invitations?partyID=1", nil, databaseDown},
		"decline, broken session":     {broken, http.MethodDelete, "/invitations?partyID=1", nil, login},
		"decline, invalid party ID":   {working, http.MethodDelete, "/invitations?partyID=abc", nil, declineAgain},
		"decline, without a party ID": {working, http.MethodDelete, "/invitations", nil, declineAgain},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertErrorResponse(t, connPool, tc.session, tc.method, tc.target, tc.form, tc.want)
		})
	}
}

// statusRecorder records every status that is written. httptest.ResponseRecorder only keeps the first.
type statusRecorder struct {
	*httptest.ResponseRecorder
	statuses []int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.statuses = append(r.statuses, status)
	r.ResponseRecorder.WriteHeader(status)
}

func TestMoviesCreateHandler_RedirectsOnceWhenCreatingFails(t *testing.T) {
	t.Parallel()

	// Every query on a closed pool fails.
	connPool, err := pgxpool.New(context.Background(), "postgres://localhost/unused")
	testhelpers.Ok(t, err, "failed to create pool")
	connPool.Close()
	app := newPartyApp(t, connPool)

	req := httptest.NewRequest(http.MethodPost, "/movies/create", strings.NewReader("tmdb_id=1"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := &statusRecorder{ResponseRecorder: httptest.NewRecorder()}
	app.handlerFor(1).ServeHTTP(rec, req)

	testhelpers.Equals(t, []int{http.StatusSeeOther}, rec.statuses)
	testhelpers.Equals(t, "/movies", rec.Result().Header.Get("Location"))
	testhelpers.Equals(t, []string{"There was an error navigating to this movie, try again."}, app.flash.errors)
}

func TestErrorResponses_WithDatabase(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_error_responses_schema")
	t.Cleanup(connPool.Close)
	f := seedPartyFixture(ctx, t, connPool)
	serverError := errorResponse{status: http.StatusInternalServerError}

	// The steps rename tables in one shared schema, so they must not run in parallel.
	t.Run("a missing movie redirects to the search", func(t *testing.T) {
		assertErrorResponse(t, connPool, fixedSession{}, http.MethodGet, "/movies/999999", nil,
			errorResponse{redirect: "/movies", flash: "Could not find the requested movie in the database, try again"})
	})

	t.Run("the list cannot be loaded after declining", func(t *testing.T) {
		_, err := connPool.Exec(ctx, "alter table party_members rename to party_members_gone")
		testhelpers.Ok(t, err, "failed to rename table")
		t.Cleanup(func() {
			_, err := connPool.Exec(ctx, "alter table party_members_gone rename to party_members")
			testhelpers.Ok(t, err, "failed to restore table")
		})
		assertErrorResponse(t, connPool, fixedSession{f.idInvited}, http.MethodDelete, fmt.Sprintf("/invitations?partyID=%d", f.idParty), nil, serverError)
		testhelpers.Equals(t, 0, countRows(ctx, t, connPool, "invitations", f.idParty))
	})

	t.Run("the owner's pending invitations cannot be loaded", func(t *testing.T) {
		_, err := connPool.Exec(ctx, "alter table invitations rename to invitations_gone")
		testhelpers.Ok(t, err, "failed to rename table")
		t.Cleanup(func() {
			_, err := connPool.Exec(ctx, "alter table invitations_gone rename to invitations")
			testhelpers.Ok(t, err, "failed to restore table")
		})
		target := fmt.Sprintf("/parties/%d", f.idParty)
		assertErrorResponse(t, connPool, fixedSession{f.idOwner}, http.MethodGet, target, nil, serverError)
		// Other members do not need them.
		assertErrorResponse(t, connPool, fixedSession{f.idMember}, http.MethodGet, target, nil, errorResponse{status: http.StatusOK})
	})
}
