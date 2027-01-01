package http_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/gorilla/sessions"
	"github.com/jackc/pgx/v5/pgxpool"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	partymgmthttp "github.com/jm96441n/movieswithfriends/partymgmt/http"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

const (
	missingPartyID = 999999
	brokenTMDBID   = 535353
	missingTMDBID  = 646464
	pendingEmail   = "ingrid@example.com"
)

// noPartyRoutes do not take the ID of a party that the user has to belong to.
var noPartyRoutes = map[string]string{
	"GET /movies":              "no party",
	"GET /movies/{id}":         "no party",
	"POST /movies/create":      "no party",
	"GET /movies/{id}/modal":   "lists the user's own parties",
	"GET /parties/":            "lists the user's own parties",
	"GET /parties/new":         "no party yet",
	"POST /parties":            "no party yet",
	"DELETE /invitations":      "for invited people, tested in TestDeclineInviteHandler",
	"POST /party_members":      "for invited people, tested in TestAcceptInviteHandler",
	"GET /join":                "for people with the link, tested in TestInviteLink",
	"POST /join":               "for people with the link, tested in TestInviteLink",
	"GET /notifications":       "the user's own notifications",
	"GET /notifications/count": "the user's own notifications",
}

// partyFixture is a party with one selected and one unwatched movie, and a movie that is in no party.
type partyFixture struct {
	idOwner, idMember, idInvited, idOutsider int
	idParty                                  int
	idSelected, idUnwatched, idOtherMovie    int
	idInvitation                             int
}

type partyRouteTest struct {
	// request returns the path and the form for a request about idParty.
	request func(f partyFixture, idParty int) (path string, form url.Values)
	// wantOwner and wantMember are the statuses of allowed requests.
	wantOwner, wantMember int
}

func noForm(format string) func(partyFixture, int) (string, url.Values) {
	return func(_ partyFixture, idParty int) (string, url.Values) { return fmt.Sprintf(format, idParty), nil }
}

var partyRoutes = map[string]partyRouteTest{
	"GET /parties/{id}": {
		request:   noForm("/parties/%d"),
		wantOwner: http.StatusOK, wantMember: http.StatusOK,
	},
	"GET /parties/{id}/edit": {
		request:   noForm("/parties/%d/edit"),
		wantOwner: http.StatusOK, wantMember: http.StatusForbidden,
	},
	"POST /parties/{id}/edit": {
		request: func(_ partyFixture, idParty int) (string, url.Values) {
			return fmt.Sprintf("/parties/%d/edit", idParty), url.Values{"partyName": {"Renamed Club"}}
		},
		wantOwner: http.StatusSeeOther, wantMember: http.StatusForbidden,
	},
	"POST /parties/{party_id}/movies": {
		request:   noForm("/parties/%d/movies"),
		wantOwner: http.StatusSeeOther, wantMember: http.StatusSeeOther,
	},
	"POST /parties/{party_id}/movies/{id}": {
		request: func(f partyFixture, idParty int) (string, url.Values) {
			return fmt.Sprintf("/parties/%d/movies/%d", idParty, f.idSelected), nil
		},
		wantOwner: http.StatusSeeOther, wantMember: http.StatusSeeOther,
	},
	"POST /party_movies": {
		request: func(f partyFixture, idParty int) (string, url.Values) {
			return "/party_movies", url.Values{"movie_id": {fmt.Sprint(f.idOtherMovie)}, "party_ids[]": {fmt.Sprint(idParty)}}
		},
		wantOwner: http.StatusOK, wantMember: http.StatusOK,
	},
	"POST /invitations": {
		request: func(_ partyFixture, idParty int) (string, url.Values) {
			return "/invitations", url.Values{"email": {"olive@example.com"}, "partyID": {fmt.Sprint(idParty)}}
		},
		wantOwner: http.StatusOK, wantMember: http.StatusForbidden,
	},
	"POST /parties/{id}/invitations/{invitation_id}/revoke": {
		request: func(f partyFixture, idParty int) (string, url.Values) {
			return fmt.Sprintf("/parties/%d/invitations/%d/revoke", idParty, f.idInvitation), nil
		},
		wantOwner: http.StatusOK, wantMember: http.StatusForbidden,
	},
	"POST /parties/{id}/invite_link": {
		request:   noForm("/parties/%d/invite_link"),
		wantOwner: http.StatusOK, wantMember: http.StatusForbidden,
	},
	"POST /parties/{id}/invite_link/reset": {
		request:   noForm("/parties/%d/invite_link/reset"),
		wantOwner: http.StatusOK, wantMember: http.StatusForbidden,
	},
	"POST /parties/{id}/members/{member_id}/remove": {
		// The member asks to remove themselves, which only the owner can do.
		request: func(f partyFixture, idParty int) (string, url.Values) {
			return fmt.Sprintf("/parties/%d/members/%d/remove", idParty, f.idMember), nil
		},
		wantOwner: http.StatusSeeOther, wantMember: http.StatusForbidden,
	},
	"POST /parties/{id}/leave": {
		request:   noForm("/parties/%d/leave"),
		wantOwner: http.StatusForbidden, wantMember: http.StatusSeeOther,
	},
}

func TestRegisterRoutes_PartyRoutesAreClassified(t *testing.T) {
	t.Parallel()

	registered := map[string]bool{}
	for _, route := range partymgmthttp.NewHandlers(partymgmthttp.Config{}).RegisterRoutes() {
		registered[route.Path] = true
		_, isParty := partyRoutes[route.Path]
		_, isOther := noPartyRoutes[route.Path]
		if isParty == isOther {
			t.Errorf("%s: add it to partyRoutes if it takes a party ID, otherwise to noPartyRoutes", route.Path)
		}
		if isParty && !route.AuthenticatedRoute {
			t.Errorf("%s: expected a party route to require a login", route.Path)
		}
	}
	for path := range partyRoutes {
		if !registered[path] {
			t.Errorf("%s is tested but not registered", path)
		}
	}
}

func TestPartyRoutes_Access(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_party_access_schema")
	t.Cleanup(connPool.Close)
	app := newPartyApp(t, connPool)

	for path, tc := range partyRoutes {
		t.Run(path, func(t *testing.T) {
			f := seedPartyFixture(ctx, t, connPool)
			method, _, _ := strings.Cut(path, " ")
			send := func(idWatcher, idParty int, htmx bool) *httptest.ResponseRecorder {
				target, form := tc.request(f, idParty)
				return app.send(idWatcher, method, target, form, htmx)
			}

			before := databaseState(ctx, t, connPool)
			for name, idWatcher := range map[string]int{"invited": f.idInvited, "outsider": f.idOutsider} {
				for _, htmx := range []bool{false, true} {
					denied := send(idWatcher, f.idParty, htmx)
					missing := send(idWatcher, missingPartyID, htmx)

					testhelpers.Assert(t, denied.Code == http.StatusNotFound, "%s: expected 404, got %d", name, denied.Code)
					testhelpers.Equals(t, missing.Code, denied.Code)
					testhelpers.Equals(t, app.timelessHeader(t, missing), app.timelessHeader(t, denied))
					testhelpers.Equals(t, missing.Body.String(), denied.Body.String())
					testhelpers.Equals(t, !htmx, strings.Contains(denied.Body.String(), "<html"))
				}
			}
			for _, idWatcher := range []int{f.idOwner, f.idMember} {
				testhelpers.Equals(t, http.StatusNotFound, send(idWatcher, missingPartyID, false).Code)
			}
			testhelpers.Equals(t, before, databaseState(ctx, t, connPool))

			member := send(f.idMember, f.idParty, false)
			testhelpers.Equals(t, tc.wantMember, member.Code)
			testhelpers.Assert(t, !strings.Contains(member.Body.String(), pendingEmail), "expected pending invitations to be hidden from members")
			if tc.wantMember == http.StatusForbidden {
				testhelpers.Equals(t, before, databaseState(ctx, t, connPool))
			}

			// A fresh party, because the member may have changed the first one.
			f = seedPartyFixture(ctx, t, connPool)
			testhelpers.Equals(t, tc.wantOwner, send(f.idOwner, f.idParty, false).Code)
		})
	}

	t.Run("only the owner sees pending invitations on the party page, and nobody a menu for the members", func(t *testing.T) {
		f := seedPartyFixture(ctx, t, connPool)
		for idWatcher, want := range map[int]bool{f.idOwner: true, f.idMember: false} {
			body := app.send(idWatcher, http.MethodGet, fmt.Sprintf("/parties/%d", f.idParty), nil, false).Body.String()
			testhelpers.Assert(t, strings.Contains(body, "Movie Club"), "expected the party page")
			testhelpers.Equals(t, want, strings.Contains(body, pendingEmail))
			testhelpers.Equals(t, want, strings.Contains(body, `id="inviteModal"`))
			for _, text := range []string{"fa-ellipsis", "View Profile", "Remove from"} {
				testhelpers.Assert(t, !strings.Contains(body, text), "watcher %d: expected no menu for the members, got %q", idWatcher, text)
			}
		}
	})

	t.Run("the party page offers the settings to the owner and leaving to the other members", func(t *testing.T) {
		f := seedPartyFixture(ctx, t, connPool)
		settings := fmt.Sprintf(`href="/parties/%d/edit"`, f.idParty)
		leave := []string{
			"Leave Party",
			fmt.Sprintf(`hx-post="/parties/%d/leave"`, f.idParty),
			`hx-confirm="Leave this party? The movies you added that are not watched yet are deleted. You need a new invitation or the invite link to come back."`,
		}
		for idWatcher, isOwner := range map[int]bool{f.idOwner: true, f.idMember: false} {
			rec := app.send(idWatcher, http.MethodGet, fmt.Sprintf("/parties/%d", f.idParty), nil, false)
			testhelpers.Equals(t, http.StatusOK, rec.Code)
			body := rec.Body.String()
			for _, text := range []string{"Party Settings", settings} {
				testhelpers.Assert(t, strings.Contains(body, text) == isOwner, "watcher %d: expected %q to be shown: %t", idWatcher, text, isOwner)
			}
			for _, text := range leave {
				testhelpers.Assert(t, strings.Contains(body, text) != isOwner, "watcher %d: expected %q to be shown: %t", idWatcher, text, !isOwner)
			}
		}
	})

	t.Run("only the owner has a menu on the party card", func(t *testing.T) {
		f := seedPartyFixture(ctx, t, connPool)
		for idWatcher, want := range map[int]bool{f.idOwner: true, f.idMember: false} {
			body := app.send(idWatcher, http.MethodGet, "/parties/", nil, false).Body.String()
			testhelpers.Assert(t, strings.Contains(body, "Movie Club"), "expected the party card")
			for _, text := range []string{
				`aria-label="Menu for Movie Club"`,
				fmt.Sprintf(`href="/parties/%d/edit"`, f.idParty),
				fmt.Sprintf(`href="/parties/%d#inviteModal"`, f.idParty),
			} {
				testhelpers.Assert(t, strings.Contains(body, text) == want, "watcher %d: expected %q to be shown: %t", idWatcher, text, want)
			}
		}
	})

	t.Run("the owner's invitation is saved", func(t *testing.T) {
		f := seedPartyFixture(ctx, t, connPool)
		rec := app.send(f.idOwner, http.MethodPost, "/invitations", url.Values{"email": {"new@example.com"}, "partyID": {fmt.Sprint(f.idParty)}}, true)
		testhelpers.Equals(t, http.StatusOK, rec.Code)
		testhelpers.Assert(t, strings.Contains(rec.Body.String(), ">new@example.com</div>"), "expected the new invitation in the modal")
		testhelpers.Equals(t, 2, countRows(ctx, t, connPool, "invitations", f.idParty))
	})

	t.Run("invalid party IDs are not found", func(t *testing.T) {
		f := seedPartyFixture(ctx, t, connPool)
		for _, id := range []string{"abc", "0", "-1", "99999999999", "99999999999999999999999"} {
			testhelpers.Equals(t, http.StatusNotFound, app.send(f.idMember, http.MethodGet, "/parties/"+id, nil, false).Code)
		}
		testhelpers.Equals(t, http.StatusNotFound, app.send(f.idOwner, http.MethodPost, "/invitations", url.Values{"email": {"a@example.com"}}, true).Code)
	})

	t.Run("a movie outside the party cannot be marked as watched", func(t *testing.T) {
		f, other := seedPartyFixture(ctx, t, connPool), seedPartyFixture(ctx, t, connPool)
		before := databaseState(ctx, t, connPool)
		partyPath := fmt.Sprintf("/parties/%d", f.idParty)
		for _, idMovie := range []int{other.idSelected, f.idOtherMovie, missingPartyID} {
			for _, htmx := range []bool{false, true} {
				app.flash.errors = nil
				rec := app.send(f.idMember, http.MethodPost, fmt.Sprintf("%s/movies/%d", partyPath, idMovie), nil, htmx)
				if htmx {
					testhelpers.Equals(t, http.StatusOK, rec.Code)
					testhelpers.Equals(t, partyPath, rec.Header().Get("HX-Redirect"))
				} else {
					testhelpers.Equals(t, http.StatusSeeOther, rec.Code)
					testhelpers.Equals(t, partyPath, rec.Header().Get("Location"))
				}
				testhelpers.Equals(t, []string{movieGoneMessage}, app.flash.errors)
			}
		}

		app.flash.errors = nil
		for _, id := range []string{"abc", "0", "99999999999"} {
			rec := app.send(f.idMember, http.MethodPost, partyPath+"/movies/"+id, nil, false)
			testhelpers.Equals(t, http.StatusNotFound, rec.Code)
		}
		testhelpers.Equals(t, 0, len(app.flash.errors))
		testhelpers.Equals(t, before, databaseState(ctx, t, connPool))
	})

	t.Run("picking a movie only changes the party", func(t *testing.T) {
		f, other := seedPartyFixture(ctx, t, connPool), seedPartyFixture(ctx, t, connPool)
		rec := app.send(f.idMember, http.MethodPost, fmt.Sprintf("/parties/%d/movies", f.idParty), nil, false)
		testhelpers.Equals(t, http.StatusSeeOther, rec.Code)
		var selected int
		err := connPool.QueryRow(ctx, "select id_movie from party_movies where id_party = $1 and watch_status = 'selected'", other.idParty).Scan(&selected)
		testhelpers.Ok(t, err, "failed to get selected movie")
		testhelpers.Equals(t, other.idSelected, selected)
	})

	t.Run("picking a movie when all are watched shows a message", func(t *testing.T) {
		f := seedPartyFixture(ctx, t, connPool)
		_, err := connPool.Exec(ctx, "update party_movies set watch_status = 'watched' where id_party = $1", f.idParty)
		testhelpers.Ok(t, err, "failed to watch movies")
		before := databaseState(ctx, t, connPool)
		partyPath := fmt.Sprintf("/parties/%d", f.idParty)

		for _, htmx := range []bool{false, true} {
			app.flash.errors = nil
			rec := app.send(f.idMember, http.MethodPost, partyPath+"/movies", nil, htmx)
			if htmx {
				testhelpers.Equals(t, http.StatusOK, rec.Code)
				testhelpers.Equals(t, partyPath, rec.Header().Get("HX-Redirect"))
			} else {
				testhelpers.Equals(t, http.StatusSeeOther, rec.Code)
				testhelpers.Equals(t, partyPath, rec.Header().Get("Location"))
			}
			testhelpers.Equals(t, []string{"There are no unwatched movies left to pick from. Add some movies first."}, app.flash.errors)
		}
		testhelpers.Equals(t, before, databaseState(ctx, t, connPool))
	})

	t.Run("a movie is added to every party of the member", func(t *testing.T) {
		f, second := seedPartyFixture(ctx, t, connPool), seedPartyFixture(ctx, t, connPool)
		testhelpers.Ok(t, store.NewPartyRepository(connPool).CreatePartyMember(ctx, f.idMember, second.idParty), "failed to add member")
		form := url.Values{"movie_id": {fmt.Sprint(f.idOtherMovie)}, "party_ids[]": {fmt.Sprint(f.idParty), fmt.Sprint(second.idParty)}}
		rec := app.send(f.idMember, http.MethodPost, "/party_movies", form, true)
		testhelpers.Equals(t, "MovieAddedToParties", rec.Header().Get("HX-Trigger"))
		for _, idParty := range []int{f.idParty, second.idParty} {
			testhelpers.Equals(t, 3, countRows(ctx, t, connPool, "party_movies", idParty))
		}
	})

	t.Run("one foreign party rejects adding a movie to all of them", func(t *testing.T) {
		f, foreign := seedPartyFixture(ctx, t, connPool), seedPartyFixture(ctx, t, connPool)
		before := databaseState(ctx, t, connPool)
		lookups := app.tmdbMovieLookups.Load()
		for _, id := range []string{fmt.Sprint(foreign.idParty), fmt.Sprint(missingPartyID), "abc"} {
			// The movie is unknown, so it would be created first.
			form := url.Values{"tmdb_id": {"424242"}, "party_ids[]": {fmt.Sprint(f.idParty), id}}
			rec := app.send(f.idMember, http.MethodPost, "/party_movies", form, true)
			testhelpers.Equals(t, http.StatusNotFound, rec.Code)
			testhelpers.Equals(t, "", rec.Header().Get("HX-Trigger"))
		}
		testhelpers.Equals(t, before, databaseState(ctx, t, connPool))
		testhelpers.Equals(t, lookups, app.tmdbMovieLookups.Load())
	})
}

func TestPartyRoutes_RepeatedPartyIDs(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_repeated_party_ids_schema")
	t.Cleanup(connPool.Close)
	app := newPartyApp(t, connPool)
	f, second, foreign := seedPartyFixture(ctx, t, connPool), seedPartyFixture(ctx, t, connPool), seedPartyFixture(ctx, t, connPool)
	testhelpers.Ok(t, store.NewPartyRepository(connPool).CreatePartyMember(ctx, f.idMember, second.idParty), "failed to add member")

	// send returns the spans of the request in the order in which they ended.
	send := func(idParties ...string) (*httptest.ResponseRecorder, tracetest.SpanStubs, trace.SpanID) {
		exporter := tracetest.NewInMemoryExporter()
		provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
		traceCtx, root := provider.Tracer("test").Start(ctx, "request")
		defer root.End()

		form := url.Values{"movie_id": {fmt.Sprint(f.idOtherMovie)}, "party_ids[]": idParties}
		req := httptest.NewRequestWithContext(traceCtx, http.MethodPost, "/party_movies", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		app.handlerFor(f.idMember).ServeHTTP(rec, req)
		return rec, exporter.GetSpans(), root.SpanContext().SpanID()
	}
	countSpans := func(spans tracetest.SpanStubs, name string) int {
		count := 0
		for _, span := range spans {
			if span.Name == name {
				count++
			}
		}
		return count
	}
	first, padded := fmt.Sprint(f.idParty), fmt.Sprintf("0%d", f.idParty)

	// Runs first, because the accepted request changes the parties.
	before := databaseState(ctx, t, connPool)
	rec, spans, _ := send(first, first, padded, fmt.Sprint(foreign.idParty))
	testhelpers.Equals(t, http.StatusNotFound, rec.Code)
	testhelpers.Equals(t, before, databaseState(ctx, t, connPool))
	testhelpers.Equals(t, 2, countSpans(spans, "PartyService.RequireMember"))
	testhelpers.Equals(t, 1, countSpans(spans, "Handlers.authorizeParties"))

	rec, spans, idRoot := send(first, fmt.Sprint(second.idParty), first, padded)
	testhelpers.Equals(t, http.StatusOK, rec.Code)
	wantLog := fmt.Sprintf(`party_ids="[%d %d]"`, f.idParty, second.idParty)
	testhelpers.Assert(t, strings.Contains(app.infoLog.String(), wantLog), "expected the handler to get each party once, got: %s", app.infoLog)
	for _, idParty := range []int{f.idParty, second.idParty} {
		testhelpers.Equals(t, 3, countRows(ctx, t, connPool, "party_movies", idParty))
	}
	testhelpers.Equals(t, 2, countSpans(spans, "PartyService.RequireMember"))

	named := func(name string) func(tracetest.SpanStub) bool {
		return func(span tracetest.SpanStub) bool { return span.Name == name }
	}
	authorized := slices.IndexFunc(spans, named("Handlers.authorizeParties"))
	testhelpers.Assert(t, authorized >= 0, "expected a span for the access check")
	testhelpers.Assert(t, slices.IndexFunc(spans[authorized+1:], named("PartyRepository.AddMovieToParties")) >= 0, "expected the access check to end before the handler runs")
	// Everything after the access check belongs to the handler.
	idHandlerSpans := map[trace.SpanID]bool{idRoot: true}
	for _, span := range spans[authorized+1:] {
		idHandlerSpans[span.SpanContext.SpanID()] = true
	}
	for _, span := range spans[authorized+1:] {
		testhelpers.Assert(t, idHandlerSpans[span.Parent.SpanID()], "expected %s not to be part of the access check", span.Name)
	}
}

func TestPartyRoutes_DatabaseFailureIsNotReportedAsNotFound(t *testing.T) {
	t.Parallel()

	// Every query on a closed pool fails.
	connPool, err := pgxpool.New(context.Background(), "postgres://localhost/unused")
	testhelpers.Ok(t, err, "failed to create pool")
	connPool.Close()
	app := newPartyApp(t, connPool)

	for path, tc := range partyRoutes {
		method, _, _ := strings.Cut(path, " ")
		target, form := tc.request(partyFixture{}, 1)
		rec := app.send(1, method, target, form, false)
		testhelpers.Assert(t, rec.Code == http.StatusInternalServerError, "%s: expected 500, got %d", path, rec.Code)
	}
}

type passthroughMiddlewares struct{}

func (passthroughMiddlewares) AuthenticateMiddleware() func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc { return next }
}

func (passthroughMiddlewares) AuthenticatedMiddleware() func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc { return next }
}

// partyApp serves the registered routes with the real templates.
type partyApp struct {
	// requestCtx is the context of the requests, or nil for one that is never cancelled.
	requestCtx context.Context

	handlerFor       func(idWatcher int) http.Handler
	tmdbMovieLookups *atomic.Int64
	errorLog         *bytes.Buffer
	infoLog          *bytes.Buffer
	flash            *recordingFlash
	// cookieStore reads the session that holds the messages shown on pages. Those in flash are only recorded.
	cookieStore *sessions.CookieStore
}

func newPartyApp(t *testing.T, conn *pgxpool.Pool) partyApp {
	t.Helper()

	lookups := &atomic.Int64{}
	app := newPartyAppWithTMDB(t, conn, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "424242") {
			lookups.Add(1)
		}
		if strings.Contains(r.URL.RequestURI(), fmt.Sprint(brokenTMDBID)) {
			fmt.Fprint(w, "not JSON")
			return
		}
		if strings.Contains(r.URL.Path, fmt.Sprint(missingTMDBID)) {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"success":false,"status_code":34,"status_message":"The resource you requested could not be found."}`)
			return
		}
		fmt.Fprint(w, "{}")
	})
	app.tmdbMovieLookups = lookups
	return app
}

// newPartyAppWithTMDB returns an app whose requests to TMDB are answered by tmdb, except the one for the genres. It does not
// count movie lookups.
func newPartyAppWithTMDB(t *testing.T, conn *pgxpool.Pool, tmdb http.HandlerFunc) partyApp {
	t.Helper()

	errorLog, infoLog := &bytes.Buffer{}, &bytes.Buffer{}
	logger := slog.New(slog.NewMultiHandler(
		slog.NewTextHandler(errorLog, &slog.HandlerOptions{Level: slog.LevelError}),
		slog.NewTextHandler(infoLog, &slog.HandlerOptions{Level: slog.LevelInfo}),
	))
	loader, err := web.NewLoader(fstest.MapFS{"manifest.json": {Data: []byte("{}")}}, "manifest.json")
	testhelpers.Ok(t, err, "failed to create asset loader")
	renderer, err := web.NewRenderer(logger, nil, loader)
	testhelpers.Ok(t, err, "failed to create renderer")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/genre/movie/list" {
			fmt.Fprint(w, `{"genres":[{"id":80,"name":"Crime"}]}`)
			return
		}
		tmdb(w, r)
	}))
	t.Cleanup(server.Close)
	tmdbClient, err := partymgmt.NewTMDBClient(t.Context(), server.URL, "key", logger)
	testhelpers.Ok(t, err, "failed to create TMDB client")

	partyRepo := store.NewPartyRepository(conn)
	flash := &recordingFlash{}
	cookieStore := web.NewCookieStore([]byte("test-key"))
	newBaseTemplateData := web.NewBaseTemplateDataFactory(web.NewSessionAccessor(cookieStore, logger))
	return partyApp{
		flash:       flash,
		cookieStore: cookieStore,
		errorLog:    errorLog,
		infoLog:     infoLog,
		handlerFor: func(idWatcher int) http.Handler {
			handlers := partymgmthttp.NewHandlers(partymgmthttp.Config{
				Renderer:      renderer,
				Logger:        logger,
				FlashMessager: flash,
				SessionStore:  fixedSession{idProfile: idWatcher},
				NewBaseTemplateData: func(r *http.Request, w http.ResponseWriter, path string) web.BaseTemplateData {
					data := newBaseTemplateData(r, w, path)
					data.IsAuthenticated = true
					return data
				},
				MoviesService:        partymgmt.NewMovieService(tmdbClient, store.NewMoviesRepository(conn)),
				NotificationsService: partymgmt.NewNotificationsService(store.NewNotificationsRepository(conn)),
				PartyService:         partymgmt.NewPartyService(partyRepo),
				WatcherService:       partymgmt.NewWatcherService(store.NewWatcherRepository(conn)),
				InvitationsService:   partymgmt.NewInvitationsService(store.NewInvitationsRepository(conn)),
				PartiesRepository:    partyRepo,
				Telemetry:            &countingTelemetry{},
			})
			return web.Routes(logger, fstest.MapFS{}, passthroughMiddlewares{}, handlers)
		},
	}
}

func (a partyApp) send(idWatcher int, method, target string, form url.Values, htmx bool) *httptest.ResponseRecorder {
	return a.sendNamed(idWatcher, "", method, target, form, htmx)
}

// sendNamed is like send, but the request also has the full name of the watcher, unless it is empty.
func (a partyApp) sendNamed(idWatcher int, fullName, method, target string, form url.Values, htmx bool) *httptest.ResponseRecorder {
	ctx := a.requestCtx
	if ctx == nil {
		ctx = context.Background()
	}
	req := httptest.NewRequestWithContext(ctx, method, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	if fullName != "" {
		req = req.WithContext(context.WithValue(req.Context(), web.FullNameContextKey, fullName))
	}
	rec := httptest.NewRecorder()
	a.handlerFor(idWatcher).ServeHTTP(rec, req)
	return rec
}

var cookieExpires = regexp.MustCompile(`; Expires=[^;]+`)

// timelessHeader returns the header of the response without the parts of the session cookie that depend on the current
// time: the value is replaced by the decoded session, and the date in Expires is removed.
func (a partyApp) timelessHeader(t *testing.T, rec *httptest.ResponseRecorder) http.Header {
	t.Helper()

	const sessionName = "moviesWithFriendsCookie"
	header := rec.Header().Clone()
	for i, line := range header["Set-Cookie"] {
		cookie, err := http.ParseSetCookie(line)
		testhelpers.Ok(t, err, "failed to parse cookie")
		if cookie.Name != sessionName {
			continue
		}
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(cookie)
		session, err := a.cookieStore.Get(req, sessionName)
		testhelpers.Ok(t, err, "failed to decode session")
		line = strings.Replace(line, cookie.Value, fmt.Sprintf("%#v", session.Values), 1)
		header["Set-Cookie"][i] = cookieExpires.ReplaceAllString(line, "; Expires")
	}
	return header
}

var partyFixtures, seededMovies atomic.Int64

// nextTMDBID returns a new ID that is higher than those the tests choose themselves.
func nextTMDBID() int64 {
	return 1_000_000 + seededMovies.Add(1)
}

func seedPartyFixture(ctx context.Context, t *testing.T, conn *pgxpool.Pool) partyFixture {
	t.Helper()

	n := partyFixtures.Add(1)
	f := partyFixture{
		idOwner:    insertProfile(ctx, t, conn, "Olive"),
		idMember:   insertProfile(ctx, t, conn, "Mia"),
		idInvited:  insertProfile(ctx, t, conn, "Ingrid"),
		idOutsider: insertProfile(ctx, t, conn, "Sam"),
	}
	insertMovie := func(name string) int {
		var id int
		err := conn.QueryRow(ctx, `insert into movies (title, poster_url, tmdb_id, overview, tagline, runtime)
			values ($1, 'poster.com', $2, '', '', 90) returning id_movie`, fmt.Sprintf("%s %d", name, n), nextTMDBID()).Scan(&id)
		testhelpers.Ok(t, err, "failed to insert movie")
		return id
	}
	f.idSelected, f.idUnwatched, f.idOtherMovie = insertMovie("Selected"), insertMovie("Unwatched"), insertMovie("Other")

	repo := store.NewPartyRepository(conn)
	var err error
	f.idParty, err = repo.CreateParty(ctx, f.idOwner, "Movie Club")
	testhelpers.Ok(t, err, "failed to create party")
	testhelpers.Ok(t, repo.CreatePartyMember(ctx, f.idMember, f.idParty), "failed to add member")
	for _, idMovie := range []int{f.idSelected, f.idUnwatched} {
		testhelpers.Ok(t, repo.AddMovieToParties(ctx, []int{f.idParty}, idMovie, f.idMember), "failed to add movie")
	}
	_, err = conn.Exec(ctx, "update party_movies set watch_status = 'selected' where id_party = $1 and id_movie = $2", f.idParty, f.idSelected)
	testhelpers.Ok(t, err, "failed to select movie")
	f.idInvitation = testhelpers.InsertInvitation(ctx, t, conn, f.idParty, &f.idInvited, pendingEmail)
	return f
}

// databaseState returns the contents of every table a party route could write to.
func databaseState(ctx context.Context, t *testing.T, conn *pgxpool.Pool) map[string]string {
	t.Helper()

	state := map[string]string{}
	for _, table := range []string{"parties", "party_members", "party_movies", "invitations", "movies", "notifications"} {
		var rows string
		err := conn.QueryRow(ctx, fmt.Sprintf("select coalesce(jsonb_agg(to_jsonb(t) order by to_jsonb(t)), '[]')::text from %s t", table)).Scan(&rows)
		testhelpers.Ok(t, err, "failed to read %s", table)
		state[table] = rows
	}
	return state
}

func TestPartyPage_SelectedMovieDetails(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_selected_movie_schema")
	t.Cleanup(connPool.Close)
	app := newPartyApp(t, connPool)

	const complete = `runtime = 170, rating = 7.853, release_date = '1995-06-15', genres = '{Crime,Drama}', tagline = 'A crime saga', trailer_url = 'https://www.youtube.com/watch?v=heat'`
	tests := map[string]struct {
		// set is applied to a movie that has all details.
		set string
		// wantDetails is the line with the release date, genres and runtime.
		wantDetails              string
		wantRating               string
		wantTagline, wantTrailer bool
	}{
		"complete":           {"title = title", "Jun 15, 1995 • Crime, Drama • 2h 50m", "TMDB rating: 7.853", true, true},
		"null":               {"runtime = null, rating = null, release_date = null, genres = null, tagline = '', trailer_url = null", "", "", false, false},
		"empty":              {"runtime = 0, rating = 0, release_date = null, genres = '{}', tagline = '', trailer_url = ''", "", "", false, false},
		"no date":            {"release_date = null", "Crime, Drama • 2h 50m", "TMDB rating: 7.853", true, true},
		"no genres":          {"genres = null", "Jun 15, 1995 • 2h 50m", "TMDB rating: 7.853", true, true},
		"no runtime":         {"runtime = null", "Jun 15, 1995 • Crime, Drama", "TMDB rating: 7.853", true, true},
		"only the date":      {"runtime = 0, genres = '{}'", "Jun 15, 1995", "TMDB rating: 7.853", true, true},
		"only genres":        {"runtime = 0, release_date = null", "Crime, Drama", "TMDB rating: 7.853", true, true},
		"only the runtime":   {"release_date = null, genres = null", "2h 50m", "TMDB rating: 7.853", true, true},
		"script trailer":     {"trailer_url = 'javascript:alert(1)'", "Jun 15, 1995 • Crime, Drama • 2h 50m", "TMDB rating: 7.853", true, false},
		"mail trailer":       {"trailer_url = 'mailto:a@example.com'", "Jun 15, 1995 • Crime, Drama • 2h 50m", "TMDB rating: 7.853", true, false},
		"relative trailer":   {"trailer_url = '/watch'", "Jun 15, 1995 • Crime, Drama • 2h 50m", "TMDB rating: 7.853", true, false},
		"plain http trailer": {"trailer_url = 'http://example.com/heat'", "Jun 15, 1995 • Crime, Drama • 2h 50m", "TMDB rating: 7.853", true, true},
		"whole rating":       {"rating = 8", "Jun 15, 1995 • Crime, Drama • 2h 50m", "TMDB rating: 8", true, true},
	}
	detailsLine := regexp.MustCompile(`(?s)id="selected-movie-details">(.*?)</p>`)
	ratingBadge := regexp.MustCompile(`(?s)id="selected-movie-rating"\s*>(.*?)</span`)
	// The titles also appear in Recent Activity, so these match the title within a row of each list.
	unwatchedRow := regexp.MustCompile(`class="list-group-item unwatched-movie"\s*>\s*<div [^>]*>\s*<div [^>]*>\s*<h6 [^>]*>Unwatched \d+</h6>`)
	watchedRow := regexp.MustCompile(`<h6 [^>]*>Other \d+</h6>\s*<small [^>]*>Watched on Mar 15, 2024</small`)

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			f := seedPartyFixture(ctx, t, connPool)
			for _, set := range []string{complete, tc.set} {
				_, err := connPool.Exec(ctx, "update movies set "+set+" where id_movie = $1", f.idSelected)
				testhelpers.Ok(t, err, "failed to set details")
			}
			testhelpers.Ok(t, store.NewPartyRepository(connPool).AddMovieToParties(ctx, []int{f.idParty}, f.idOtherMovie, f.idMember), "failed to add movie")
			_, err := connPool.Exec(ctx, "update party_movies set watch_status = 'watched', watch_date = '2024-03-15 12:00:00+00' where id_party = $1 and id_movie = $2", f.idParty, f.idOtherMovie)
			testhelpers.Ok(t, err, "failed to mark movie as watched")

			rec := app.send(f.idMember, http.MethodGet, fmt.Sprintf("/parties/%d", f.idParty), nil, false)
			testhelpers.Equals(t, http.StatusOK, rec.Code)
			body := rec.Body.String()

			details := ""
			if match := detailsLine.FindStringSubmatch(body); match != nil {
				details = strings.Join(strings.Fields(match[1]), " ")
				testhelpers.Assert(t, details != "", "expected no empty paragraph")
			}
			testhelpers.Equals(t, tc.wantDetails, details)
			rating := ""
			if match := ratingBadge.FindStringSubmatch(body); match != nil {
				rating = match[1]
			}
			testhelpers.Equals(t, tc.wantRating, rating)
			testhelpers.Equals(t, tc.wantRating != "", strings.Contains(body, "TMDB rating"))
			testhelpers.Equals(t, tc.wantTagline, strings.Contains(body, "A crime saga"))
			testhelpers.Equals(t, tc.wantTrailer, strings.Contains(body, "Watch Trailer"))
			for _, unwanted := range []string{"0h 0m", "Trailer Not Available", `<p class="mb-4"></p>`, "ZgotmplZ"} {
				testhelpers.Assert(t, !strings.Contains(body, unwanted), "unexpected %q", unwanted)
			}
			testhelpers.Assert(t, strings.Contains(body, `alt="Poster of Selected `), "expected the poster to name the movie")
			testhelpers.Assert(t, unwatchedRow.MatchString(body), "expected the movie in the unwatched list")
			testhelpers.Assert(t, watchedRow.MatchString(body), "expected the movie in the watch history")
		})
	}
}

func TestPartyPage_LeavesOutMissingWatchDate(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_missing_watch_date_schema")
	app := newPartyApp(t, connPool)
	f := seedPartyFixture(ctx, t, connPool)
	testhelpers.Ok(t, store.NewPartyRepository(connPool).AddMovieToParties(ctx, []int{f.idParty}, f.idOtherMovie, f.idMember), "failed to add movie")
	_, err := connPool.Exec(ctx, "update party_movies set watch_status = 'watched', watch_date = null where id_party = $1 and id_movie = $2", f.idParty, f.idOtherMovie)
	testhelpers.Ok(t, err, "failed to mark movie as watched")

	rec := app.send(f.idMember, http.MethodGet, fmt.Sprintf("/parties/%d", f.idParty), nil, false)
	testhelpers.Equals(t, http.StatusOK, rec.Code)
	_, history, found := strings.Cut(rec.Body.String(), "Watch History</h3>")
	testhelpers.Assert(t, found, "expected a watch history")
	testhelpers.Assert(t, regexp.MustCompile(`<h6 [^>]*>Other \d+</h6>`).MatchString(history), "expected the movie in the watch history")
	testhelpers.Assert(t, !strings.Contains(history, "Watched on"), "expected no watch date")
}

func TestPartyPage_SaysWhenWatchHistoryIsCut(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_long_watch_history_schema")
	app := newPartyApp(t, connPool)
	watchedRow := regexp.MustCompile(`<h6 [^>]*>Watched \d+</h6>`)
	note := regexp.MustCompile(`Showing the last \d+ of \d+`)

	tests := map[string]struct {
		watched  int
		wantRows int
		wantNote string
	}{
		"nothing watched":   {0, 0, ""},
		"all of them fit":   {10, 10, ""},
		"one is left out":   {11, 10, "Showing the last 10 of 11"},
		"more are left out": {14, 10, "Showing the last 10 of 14"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			f := seedPartyFixture(ctx, t, connPool)
			for i := range tc.watched {
				_, err := connPool.Exec(ctx, `with movie as (
						insert into movies (title, poster_url, tmdb_id, overview, tagline) values ($1, '', $2, '', '') returning id_movie
					)
					insert into party_movies (id_party, id_movie, id_added_by, watch_status, watch_date)
					select $3, id_movie, $4, 'watched', now() from movie`, fmt.Sprintf("Watched %d", i), nextTMDBID(), f.idParty, f.idMember)
				testhelpers.Ok(t, err, "failed to insert watched movie")
			}

			rec := app.send(f.idMember, http.MethodGet, fmt.Sprintf("/parties/%d", f.idParty), nil, false)
			testhelpers.Equals(t, http.StatusOK, rec.Code)
			before, history, found := strings.Cut(rec.Body.String(), "Watch History</h3>")
			testhelpers.Assert(t, found, "expected a watch history")
			testhelpers.Equals(t, tc.wantRows, len(watchedRow.FindAllString(history, -1)))
			testhelpers.Equals(t, tc.wantNote, note.FindString(history))
			testhelpers.Assert(t, !note.MatchString(before), "expected the note only in the watch history")
		})
	}
}

func TestPartyPage_UnwatchedMoviesBehindButton(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_long_watchlist_schema")
	app := newPartyApp(t, connPool)
	row := regexp.MustCompile(`<a\s+href="/movies/(\d+)"\s+class="list-group-item unwatched-movie"\s*>`)
	button := regexp.MustCompile(`<button[^>]*\sdata-bs-target="#older-unwatched-movies"[^>]*>`)

	tests := map[string]struct {
		unwatched  int
		wantHidden int
		wantButton string
	}{
		"all of them fit": {10, 0, ""},
		"one is hidden":   {11, 1, "Show all 11"},
		"more are hidden": {14, 4, "Show all 14"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			f := seedPartyFixture(ctx, t, connPool)
			// The movie added last comes first.
			want := []string{strconv.Itoa(f.idUnwatched)}
			for i := 1; i < tc.unwatched; i++ {
				var idMovie int
				err := connPool.QueryRow(ctx, `insert into movies (title, poster_url, tmdb_id, overview, tagline)
					values ($1, '', $2, '', '') returning id_movie`, fmt.Sprintf("Waiting %d", i), nextTMDBID()).Scan(&idMovie)
				testhelpers.Ok(t, err, "failed to insert movie")
				err = store.NewPartyRepository(connPool).AddMovieToParties(ctx, []int{f.idParty}, idMovie, f.idMember)
				testhelpers.Ok(t, err, "failed to add movie")
				want = append([]string{strconv.Itoa(idMovie)}, want...)
			}

			rec := app.send(f.idMember, http.MethodGet, fmt.Sprintf("/parties/%d", f.idParty), nil, false)
			testhelpers.Equals(t, http.StatusOK, rec.Code)
			body := rec.Body.String()

			movies := func(html string) []string {
				ids := []string{}
				for _, match := range row.FindAllStringSubmatch(html, -1) {
					ids = append(ids, match[1])
				}
				return ids
			}
			testhelpers.Equals(t, want, movies(body))

			visible, hidden, found := strings.Cut(body, `<div class="collapse" id="older-unwatched-movies">`)
			testhelpers.Equals(t, tc.wantHidden > 0, found)
			testhelpers.Equals(t, tc.wantHidden, len(movies(hidden)))
			testhelpers.Equals(t, tc.wantButton, regexp.MustCompile(`Show all \d+`).FindString(visible))
			tag := button.FindString(visible)
			testhelpers.Equals(t, found, tag != "")
			if found {
				testhelpers.Assert(t, strings.Contains(tag, `aria-expanded="false"`) && strings.Contains(tag, `aria-controls="older-unwatched-movies"`), "expected the state and the list in %s", tag)
			}
		})
	}
}
