package http_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	iamstore "github.com/jm96441n/movieswithfriends/identityaccess/store"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

const (
	goneMessage         = "This person is no longer in the party."
	goneWithLinkMessage = goneMessage + " The invite link still works, so they could join again with it. To make it stop working, choose Invite on the party page and then Reset Link."
	removedMessage      = "Mia Test was removed from the party."
	removedNotification = "You were removed from Movie Club"
	leftMessage         = "You left Movie Club."
	leftNotification    = "Mia Smith left Movie Club"
	movieGoneMessage    = "This movie is no longer in the party."
)

// afterCommit is called after each successful commit.
type afterCommit func()

func (afterCommit) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (f afterCommit) TraceQueryEnd(_ context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if data.Err == nil && data.CommandTag.String() == "COMMIT" {
		f()
	}
}

// removal is a party that people are removed from or leave. The party has no invite link, and the member no account.
type removal struct {
	partyFixture
	app  partyApp
	pool *pgxpool.Pool
}

func newRemoval(t *testing.T, pool *pgxpool.Pool) removal {
	t.Helper()
	return removal{partyFixture: seedPartyFixture(t.Context(), t, pool), app: newPartyApp(t, pool), pool: pool}
}

// failQueries makes the queries of the app that contain the text fail.
func (r *removal) failQueries(t *testing.T, containing string) {
	t.Helper()
	r.traceQueries(t, cancelQueries{containing: containing})
}

// disconnectAfterCommit cancels the context of the requests when a transaction of the app is committed, as the server does
// when the browser disconnects. It returns that context.
func (r *removal) disconnectAfterCommit(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	r.traceQueries(t, afterCommit(cancel))
	r.app.requestCtx = ctx
	return ctx
}

func (r *removal) traceQueries(t *testing.T, tracer pgx.QueryTracer) {
	t.Helper()
	config := r.pool.Config()
	config.ConnConfig.Tracer = tracer
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	testhelpers.Ok(t, err, "failed to create pool")
	t.Cleanup(pool.Close)
	r.app = newPartyApp(t, pool)
}

func (r removal) settingsPath() string { return fmt.Sprintf("/parties/%d/edit", r.idParty) }

// remove sends the request of the owner. Its flash messages replace those of earlier requests.
func (r removal) remove(idMember any, htmx bool) *httptest.ResponseRecorder {
	r.app.flash.errors, r.app.flash.infos = nil, nil
	return r.app.send(r.idOwner, http.MethodPost, fmt.Sprintf("/parties/%d/members/%v/remove", r.idParty, idMember), nil, htmx)
}

// leave sends the request of the watcher. Its flash messages replace those of earlier requests.
func (r removal) leave(idWatcher int, fullName string, htmx bool) *httptest.ResponseRecorder {
	r.app.flash.errors, r.app.flash.infos = nil, nil
	return r.app.sendNamed(idWatcher, fullName, http.MethodPost, fmt.Sprintf("/parties/%d/leave", r.idParty), nil, htmx)
}

// requireRedirect expects a redirect to the settings page with a single message, which is an error or an info.
func (r removal) requireRedirect(t *testing.T, rec *httptest.ResponseRecorder, idMember int, htmx bool, wantError, wantInfo string) {
	t.Helper()
	r.requireRedirectTo(t, r.settingsPath(), rec, idMember, htmx, wantError, wantInfo)
}

func (r removal) requireRedirectTo(t *testing.T, path string, rec *httptest.ResponseRecorder, idMember int, htmx bool, wantError, wantInfo string) {
	t.Helper()
	wantStatus, wantLocation, wantHXRedirect := http.StatusSeeOther, path, ""
	if htmx {
		wantStatus, wantLocation, wantHXRedirect = http.StatusOK, "", path
	}
	location, hxRedirect := rec.Header().Get("Location"), rec.Header().Get("HX-Redirect")
	testhelpers.Assert(t, rec.Code == wantStatus && location == wantLocation && hxRedirect == wantHXRedirect,
		"%s: member %d, party %d, htmx %t: expected status %d, Location %q and HX-Redirect %q, got %d, %q and %q",
		t.Name(), idMember, r.idParty, htmx, wantStatus, wantLocation, wantHXRedirect, rec.Code, location, hxRedirect)

	gotError, gotInfo := strings.Join(r.app.flash.errors, "|"), strings.Join(r.app.flash.infos, "|")
	testhelpers.Assert(t, gotError == wantError && gotInfo == wantInfo,
		"%s: member %d, party %d, htmx %t: expected error %q and info %q, got %q and %q",
		t.Name(), idMember, r.idParty, htmx, wantError, wantInfo, gotError, gotInfo)
}

// requireRemoved removes the member and expects it to work.
func (r removal) requireRemoved(t *testing.T, htmx bool, wantInfo string) {
	t.Helper()
	r.requireRedirect(t, r.remove(r.idMember, htmx), r.idMember, htmx, "", wantInfo)
	testhelpers.Assert(t, !r.isMember(t), "%s: expected member %d to be removed from party %d", t.Name(), r.idMember, r.idParty)
}

// requireLeft lets the member leave as Mia Smith and expects it to work.
func (r removal) requireLeft(t *testing.T, htmx bool) {
	t.Helper()
	r.requireRedirectTo(t, "/parties", r.leave(r.idMember, "Mia Smith", htmx), r.idMember, htmx, "", leftMessage)
	testhelpers.Assert(t, !r.isMember(t), "%s: expected member %d to have left party %d", t.Name(), r.idMember, r.idParty)
}

// departures are the ways in which the member can get out of the party.
var departures = map[string]func(t *testing.T, r removal){
	"removed": func(t *testing.T, r removal) { r.requireRemoved(t, true, removedMessage) },
	"left":    func(t *testing.T, r removal) { r.requireLeft(t, true) },
}

func (r removal) requireUnchanged(t *testing.T, before map[string]string, idMember any) {
	t.Helper()
	for table, rows := range databaseState(t.Context(), t, r.pool) {
		testhelpers.Assert(t, rows == before[table], "%s: the request for %v in party %d changed %s", t.Name(), idMember, r.idParty, table)
	}
}

// requireRecord expects exactly one record of the level, with the IDs of the party and the person.
func (r removal) requireRecord(t *testing.T, level string, idMember int) {
	t.Helper()
	logs := r.app.infoLog.String()
	ids := fmt.Sprintf("party_id=%d watcher_id=%d", r.idParty, idMember)
	testhelpers.Assert(t, strings.Count(logs, "level="+level) == 1 && strings.Contains(logs, ids), "%s: expected one %s record with %s, got %s", t.Name(), level, ids, logs)
	for _, name := range []string{"Mia", "Movie Club"} {
		testhelpers.Assert(t, !strings.Contains(logs, name), "%s: expected %q not to be logged, got %s", t.Name(), name, logs)
	}
}

func (r removal) markWatched(t *testing.T, idMovie int) {
	t.Helper()
	_, err := r.pool.Exec(t.Context(), "update party_movies set watch_status = 'watched', watch_date = now() where id_party = $1 and id_movie = $2", r.idParty, idMovie)
	testhelpers.Ok(t, err, "failed to mark movie as watched")
}

func (r removal) isMember(t *testing.T) bool {
	t.Helper()
	isMember, err := store.NewPartyRepository(r.pool).IsPartyMember(t.Context(), r.idMember, r.idParty)
	testhelpers.Ok(t, err, "failed to check membership")
	return isMember
}

// createLink returns the path of the party's invite link, after creating it if there is none.
func (r removal) createLink(t *testing.T) string {
	t.Helper()
	rec := r.app.send(r.idOwner, http.MethodPost, fmt.Sprintf("/parties/%d/invite_link", r.idParty), nil, true)
	link := inviteLink(rec.Body.String())
	testhelpers.Assert(t, strings.HasPrefix(link, "/join?token=") && len(link) > 30, "%s: expected an invite link of party %d, got status %d", t.Name(), r.idParty, rec.Code)
	return link
}

// createAccount gives the member an account and returns its email.
func (r removal) createAccount(t *testing.T) string {
	t.Helper()
	email := fmt.Sprintf("mia-%d@example.com", r.idMember)
	_, err := r.pool.Exec(t.Context(), `with account as (insert into accounts (email, password) values ($1, 'hash') returning id_account)
		update profiles set id_account = account.id_account from account where id_profile = $2`, email, r.idMember)
	testhelpers.Ok(t, err, "failed to insert account")
	return email
}

// get returns the body of a page, which has to have the status.
func (r removal) get(t *testing.T, idWatcher int, path string, wantStatus int) string {
	t.Helper()
	rec := r.app.send(idWatcher, http.MethodGet, path, nil, false)
	// The path can contain the token of an invite link.
	path, _, _ = strings.Cut(path, "?")
	testhelpers.Assert(t, rec.Code == wantStatus, "%s: party %d, watcher %d: expected status %d for %s, got %d", t.Name(), r.idParty, idWatcher, wantStatus, path, rec.Code)
	return rec.Body.String()
}

func TestRemoveMemberHandler(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	pool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_remove_member_schema")

	tests := map[string]func(t *testing.T, r removal, htmx bool){
		"party without a link": func(t *testing.T, r removal, htmx bool) {
			r.requireRemoved(t, htmx, removedMessage)

			testhelpers.Equals(t, []string{removedNotification}, ownerNotifications(ctx, t, pool, r.idMember))
			testhelpers.Equals(t, []string{}, ownerNotifications(ctx, t, pool, r.idOwner))
			testhelpers.Equals(t, 0, countRows(ctx, t, pool, "party_movies", r.idParty))
			r.requireRecord(t, "INFO", r.idMember)
			testhelpers.Equals(t, "", r.app.errorLog.String())
		},
		"party with a link": func(t *testing.T, r removal, htmx bool) {
			link := r.createLink(t)
			r.get(t, r.idOutsider, link, http.StatusOK)

			r.requireRemoved(t, htmx, removedMessage+" The old invite link no longer works.")

			body := r.get(t, r.idMember, link, http.StatusNotFound)
			testhelpers.Assert(t, strings.Contains(body, "This invite link doesn't work"), "expected the friendly page")
			newLink := r.createLink(t)
			testhelpers.Assert(t, newLink != link, "party %d: expected a new link", r.idParty)
			r.get(t, r.idOutsider, newLink, http.StatusOK)
			r.get(t, r.idOutsider, link, http.StatusNotFound)
		},
		"the notification fails": func(t *testing.T, r removal, htmx bool) {
			r.failQueries(t, "INSERT INTO notifications")

			r.requireRemoved(t, htmx, removedMessage)

			testhelpers.Equals(t, []string{}, ownerNotifications(ctx, t, pool, r.idMember))
			r.requireRecord(t, "ERROR", r.idMember)
			r.requireRecord(t, "INFO", r.idMember)
		},
		"the browser disconnects after the commit": func(t *testing.T, r removal, htmx bool) {
			requestCtx := r.disconnectAfterCommit(t)

			r.requireRemoved(t, htmx, removedMessage)

			testhelpers.Assert(t, requestCtx.Err() != nil, "expected the request to be cancelled")
			testhelpers.Equals(t, []string{removedNotification}, ownerNotifications(ctx, t, pool, r.idMember))
			testhelpers.Equals(t, []string{}, ownerNotifications(ctx, t, pool, r.idOwner))
			r.requireRecord(t, "INFO", r.idMember)
			testhelpers.Equals(t, "", r.app.errorLog.String())
		},
		"already removed": func(t *testing.T, r removal, htmx bool) {
			r.createLink(t)
			r.remove(r.idMember, false)
			before := databaseState(ctx, t, pool)

			r.requireRedirect(t, r.remove(r.idMember, htmx), r.idMember, htmx, goneMessage, "")

			r.requireUnchanged(t, before, r.idMember)
			testhelpers.Equals(t, []string{removedNotification}, ownerNotifications(ctx, t, pool, r.idMember))
			r.requireRecord(t, "WARN", r.idMember)
			testhelpers.Equals(t, "", r.app.errorLog.String())
		},
		"already removed, new link": func(t *testing.T, r removal, htmx bool) {
			r.createLink(t)
			r.remove(r.idMember, false)
			requireGoneWithLink(t, r, htmx, r.createLink(t))
		},
		"already gone, old link": func(t *testing.T, r removal, htmx bool) {
			link := r.createLink(t)
			_, err := pool.Exec(ctx, "delete from party_members where id_party = $1 and id_member = $2", r.idParty, r.idMember)
			testhelpers.Ok(t, err, "failed to delete membership")
			requireGoneWithLink(t, r, htmx, link)
		},
		"already gone, the lookup of the link fails": func(t *testing.T, r removal, htmx bool) {
			r.createLink(t)
			r.failQueries(t, "coalesce(invite_token, '')")
			before := databaseState(ctx, t, pool)

			r.requireRedirect(t, r.remove(r.idOutsider, htmx), r.idOutsider, htmx, goneMessage, "")

			r.requireUnchanged(t, before, r.idOutsider)
			r.requireRecord(t, "ERROR", r.idOutsider)
		},
		"owner": func(t *testing.T, r removal, htmx bool) {
			r.createLink(t)
			before := databaseState(ctx, t, pool)

			rec := r.remove(r.idOwner, htmx)

			testhelpers.Assert(t, rec.Code == http.StatusForbidden, "%s: removing owner %d from party %d: expected 403, got %d", t.Name(), r.idOwner, r.idParty, rec.Code)
			testhelpers.Equals(t, 0, len(r.app.flash.errors)+len(r.app.flash.infos))
			r.requireUnchanged(t, before, r.idOwner)
			r.requireRecord(t, "WARN", r.idOwner)
		},
		"member of another party": func(t *testing.T, r removal, htmx bool) {
			other := seedPartyFixture(ctx, t, pool)
			before := databaseState(ctx, t, pool)
			for _, id := range []int{other.idMember, other.idOwner, missingPartyID} {
				r.requireRedirect(t, r.remove(id, htmx), id, htmx, goneMessage, "")
				r.requireUnchanged(t, before, id)
			}
		},
		"invalid IDs": func(t *testing.T, r removal, htmx bool) {
			before := databaseState(ctx, t, pool)
			for _, id := range []string{"abc", "0", "-1", "2147483648", "99999999999999999999999"} {
				rec := r.remove(id, htmx)
				testhelpers.Assert(t, rec.Code == http.StatusNotFound, "%s: removing %s from party %d: expected 404, got %d", t.Name(), id, r.idParty, rec.Code)
				testhelpers.Equals(t, 0, len(r.app.flash.errors)+len(r.app.flash.infos))
				r.requireUnchanged(t, before, id)
			}
			testhelpers.Equals(t, "", r.app.errorLog.String())
		},
	}
	// Not parallel, because some of them compare the whole database.
	for name, test := range tests {
		for _, htmx := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, htmx %t", name, htmx), func(t *testing.T) {
				test(t, newRemoval(t, pool), htmx)
			})
		}
	}
}

// requireGoneWithLink expects that removing the member, who is already gone, only tells the owner about the link.
func requireGoneWithLink(t *testing.T, r removal, htmx bool, link string) {
	t.Helper()
	before := databaseState(t.Context(), t, r.pool)

	rec := r.remove(r.idMember, htmx)

	r.requireRedirect(t, rec, r.idMember, htmx, goneWithLinkMessage, "")
	token := strings.TrimPrefix(link, "/join?token=")
	for _, text := range []string{rec.Body.String(), fmt.Sprint(rec.Header()), r.app.infoLog.String()} {
		testhelpers.Assert(t, !strings.Contains(text, token), "%s: party %d: expected no token in the response and the log", t.Name(), r.idParty)
	}
	r.requireUnchanged(t, before, r.idMember)
	r.requireRecord(t, "WARN", r.idMember)
	r.get(t, r.idOutsider, link, http.StatusOK)
}

func TestLeavePartyHandler(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	pool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_leave_party_schema")

	requireNotifications := func(t *testing.T, r removal, wantOwner ...string) {
		t.Helper()
		testhelpers.Equals(t, append([]string{}, wantOwner...), ownerNotifications(ctx, t, pool, r.idOwner))
		testhelpers.Equals(t, []string{}, ownerNotifications(ctx, t, pool, r.idMember))
	}

	tests := map[string]func(t *testing.T, r removal, htmx bool){
		"member": func(t *testing.T, r removal, htmx bool) {
			r.requireLeft(t, htmx)

			requireNotifications(t, r, leftNotification)
			r.requireRecord(t, "INFO", r.idMember)
			testhelpers.Equals(t, "", r.app.errorLog.String())
		},
		"member without a name": func(t *testing.T, r removal, htmx bool) {
			r.requireRedirectTo(t, "/parties", r.leave(r.idMember, "", htmx), r.idMember, htmx, "", leftMessage)

			requireNotifications(t, r, "Someone left Movie Club")
		},
		"the notification fails": func(t *testing.T, r removal, htmx bool) {
			r.failQueries(t, "INSERT INTO notifications")

			r.requireLeft(t, htmx)

			requireNotifications(t, r)
			r.requireRecord(t, "ERROR", r.idMember)
			r.requireRecord(t, "INFO", r.idMember)
		},
		"the browser disconnects after the commit": func(t *testing.T, r removal, htmx bool) {
			requestCtx := r.disconnectAfterCommit(t)

			r.requireLeft(t, htmx)

			testhelpers.Assert(t, requestCtx.Err() != nil, "expected the request to be cancelled")
			requireNotifications(t, r, leftNotification)
			r.requireRecord(t, "INFO", r.idMember)
			testhelpers.Equals(t, "", r.app.errorLog.String())
		},
		"only open movies of the member are deleted": func(t *testing.T, r removal, htmx bool) {
			idWatched := r.idOtherMovie
			// A movie of another fixture, which is in no party.
			idOwners := seedPartyFixture(ctx, t, pool).idOtherMovie
			repo := store.NewPartyRepository(pool)
			testhelpers.Ok(t, repo.AddMovieToParties(ctx, []int{r.idParty}, idWatched, r.idMember), "failed to add movie")
			r.markWatched(t, idWatched)
			testhelpers.Ok(t, repo.AddMovieToParties(ctx, []int{r.idParty}, idOwners, r.idOwner), "failed to add movie")

			r.requireLeft(t, htmx)

			var kept []int
			err := pool.QueryRow(ctx, "select array_agg(id_movie order by id_movie) from party_movies where id_party = $1", r.idParty).Scan(&kept)
			testhelpers.Ok(t, err, "failed to get movies")
			testhelpers.Equals(t, []int{idWatched, idOwners}, kept)
		},
		"the invite link still works": func(t *testing.T, r removal, htmx bool) {
			link := r.createLink(t)

			r.requireLeft(t, htmx)

			r.get(t, r.idOutsider, link, http.StatusOK)
			r.get(t, r.idMember, link, http.StatusOK)
		},
		"owner": func(t *testing.T, r removal, htmx bool) {
			r.createLink(t)
			before := databaseState(ctx, t, pool)

			rec := r.leave(r.idOwner, "Olive Test", htmx)

			testhelpers.Assert(t, rec.Code == http.StatusForbidden, "%s: owner %d leaving party %d: expected 403, got %d", t.Name(), r.idOwner, r.idParty, rec.Code)
			testhelpers.Equals(t, 0, len(r.app.flash.errors)+len(r.app.flash.infos))
			r.requireUnchanged(t, before, r.idOwner)
			r.requireRecord(t, "WARN", r.idOwner)
		},
		"already left": func(t *testing.T, r removal, htmx bool) {
			r.requireLeft(t, htmx)
			before := databaseState(ctx, t, pool)

			rec := r.leave(r.idMember, "Mia Smith", htmx)

			testhelpers.Assert(t, rec.Code == http.StatusNotFound, "%s: member %d leaving party %d again: expected 404, got %d", t.Name(), r.idMember, r.idParty, rec.Code)
			r.requireUnchanged(t, before, r.idMember)
		},
		"removed after the access check": func(t *testing.T, r removal, htmx bool) {
			tx, err := pool.Begin(ctx)
			testhelpers.Ok(t, err, "failed to begin transaction")
			t.Cleanup(func() { tx.Rollback(context.WithoutCancel(ctx)) })
			_, err = tx.Exec(ctx, "select 1 from parties where id_party = $1 for no key update", r.idParty)
			testhelpers.Ok(t, err, "failed to lock party")
			response := make(chan *httptest.ResponseRecorder, 1)
			go func() { response <- r.leave(r.idMember, "Mia Smith", htmx) }()
			testhelpers.WaitForBlockedBy(ctx, t, pool, tx.Conn().PgConn().PID())
			_, err = tx.Exec(ctx, "delete from party_members where id_party = $1 and id_member = $2", r.idParty, r.idMember)
			testhelpers.Ok(t, err, "failed to delete membership")
			testhelpers.Ok(t, tx.Commit(ctx), "failed to commit")

			r.requireRedirectTo(t, "/parties", <-response, r.idMember, htmx, "", "")

			requireNotifications(t, r)
			r.requireRecord(t, "WARN", r.idMember)
			testhelpers.Equals(t, "", r.app.errorLog.String())
		},
		"the owner then removes them, with a link": func(t *testing.T, r removal, htmx bool) {
			link := r.createLink(t)
			r.requireLeft(t, htmx)

			requireGoneWithLink(t, r, htmx, link)

			requireNotifications(t, r, leftNotification)
		},
		"the owner then removes them, without a link": func(t *testing.T, r removal, htmx bool) {
			r.requireLeft(t, htmx)
			before := databaseState(ctx, t, pool)

			r.requireRedirect(t, r.remove(r.idMember, htmx), r.idMember, htmx, goneMessage, "")

			r.requireUnchanged(t, before, r.idMember)
			requireNotifications(t, r, leftNotification)
		},
	}
	// Not parallel, because some of them compare the whole database.
	for name, test := range tests {
		for _, htmx := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, htmx %t", name, htmx), func(t *testing.T) {
				test(t, newRemoval(t, pool), htmx)
			})
		}
	}
}

func TestDeparture_PersonLosesAccess(t *testing.T) {
	t.Parallel()

	pool := testhelpers.SetupConnPool(t.Context(), t, "partymgmt_http_removed_access_schema")
	for name, depart := range departures {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			requireLosesAccess(t, newRemoval(t, pool), depart)
		})
	}
}

// requireLosesAccess expects that the person sees nothing of the party after the departure, not even what they watched.
func requireLosesAccess(t *testing.T, r removal, depart func(t *testing.T, r removal)) {
	t.Helper()
	ctx, pool := t.Context(), r.pool
	r.markWatched(t, r.idSelected)
	watcher, err := partymgmt.NewWatcherService(store.NewWatcherRepository(pool)).NewWatcher(ctx, r.idMember)
	testhelpers.Ok(t, err, "failed to get watcher")

	// seen counts what the person sees of the party.
	type seen struct {
		parties, history, watched int
		stats                     iamstore.GetProfileStatsResult
	}
	look := func() seen {
		parties, err := watcher.GetParties(ctx, partymgmt.NewPartyService(store.NewPartyRepository(pool)))
		testhelpers.Ok(t, err, "failed to get parties")
		history, err := watcher.GetWatchHistory(ctx, 0)
		testhelpers.Ok(t, err, "failed to get watch history")
		watched, err := watcher.CountWatchedMovies(ctx)
		testhelpers.Ok(t, err, "failed to count watched movies")
		stats, err := iamstore.NewProfileRepository(pool).GetProfileStats(ctx, r.idMember)
		testhelpers.Ok(t, err, "failed to get stats")
		return seen{len(parties), len(history), watched, stats}
	}
	partyPath := fmt.Sprintf("/parties/%d", r.idParty)

	r.get(t, r.idMember, partyPath, http.StatusOK)
	testhelpers.Equals(t, seen{1, 1, 1, iamstore.GetProfileStatsResult{NumParties: 1, WatchTime: 90, MoviesWatched: 1}}, look())

	depart(t, r)

	r.get(t, r.idMember, partyPath, http.StatusNotFound)
	testhelpers.Equals(t, seen{}, look())
	testhelpers.Equals(t, 1, countRows(ctx, t, pool, "party_movies", r.idParty))
}

// The departure deletes the selected movie, but the owner may still have the old page open.
func TestDeparture_MarkMovieAsWatchedOnOldPage(t *testing.T) {
	t.Parallel()

	pool := testhelpers.SetupConnPool(t.Context(), t, "partymgmt_http_departure_old_page_schema")
	for name, depart := range departures {
		t.Run(name, func(t *testing.T) {
			r := newRemoval(t, pool)
			path := fmt.Sprintf("/parties/%d", r.idParty)
			depart(t, r)
			before := databaseState(t.Context(), t, pool)

			for _, htmx := range []bool{false, true} {
				r.app.flash.errors, r.app.flash.infos = nil, nil
				rec := r.app.send(r.idOwner, http.MethodPost, fmt.Sprintf("%s/movies/%d", path, r.idSelected), nil, htmx)
				r.requireRedirectTo(t, path, rec, r.idOwner, htmx, movieGoneMessage, "")
			}
			r.requireUnchanged(t, before, r.idOwner)
			r.get(t, r.idOwner, path, http.StatusOK)
		})
	}
}

func TestDeparture_Invitations(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	pool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_removed_invitations_schema")
	const offer = "Invitation Pending"

	for name, linked := range map[string]bool{"leftover invitation with a profile": true, "leftover invitation without a profile": false} {
		for departure, depart := range departures {
			t.Run(departure+", "+name, func(t *testing.T) {
				t.Parallel()
				r := newRemoval(t, pool)
				email := r.createAccount(t)
				var idProfile *int
				if linked {
					idProfile = &r.idMember
				}
				testhelpers.InsertInvitation(ctx, t, pool, r.idParty, idProfile, email)

				// The pages hide invitations of members, so a leftover one would only show up after the departure.
				depart(t, r)

				list := r.get(t, r.idMember, "/parties/", http.StatusOK)
				testhelpers.Assert(t, !strings.Contains(list, offer), "expected no invitation to party %d for %d", r.idParty, r.idMember)
				dialog := r.get(t, r.idOwner, fmt.Sprintf("/parties/%d", r.idParty), http.StatusOK)
				testhelpers.Assert(t, !strings.Contains(dialog, email), "party %d: expected no invitation of %d in the dialog", r.idParty, r.idMember)
				testhelpers.Assert(t, strings.Contains(dialog, pendingEmail), "party %d: expected the other invitation to stay", r.idParty)
			})
		}
	}

	t.Run("the person can be invited again", func(t *testing.T) {
		t.Parallel()
		r := newRemoval(t, pool)
		email := r.createAccount(t)
		r.requireRemoved(t, true, removedMessage)

		form := url.Values{"email": {email}, "partyID": {fmt.Sprint(r.idParty)}}
		invited := r.app.send(r.idOwner, http.MethodPost, "/invitations", form, true)
		testhelpers.Equals(t, http.StatusOK, invited.Code)
		list := r.get(t, r.idMember, "/parties/", http.StatusOK)
		testhelpers.Assert(t, strings.Contains(list, offer), "expected an invitation to party %d for %d", r.idParty, r.idMember)
		accepted := r.app.send(r.idMember, http.MethodPost, "/party_members", url.Values{"partyID": {fmt.Sprint(r.idParty)}}, true)
		testhelpers.Equals(t, http.StatusOK, accepted.Code)

		testhelpers.Assert(t, r.isMember(t), "expected %d to be in party %d again", r.idMember, r.idParty)
		r.get(t, r.idMember, fmt.Sprintf("/parties/%d", r.idParty), http.StatusOK)
		testhelpers.Equals(t, 0, countRows(ctx, t, pool, "party_movies", r.idParty))
	})
}

func TestRemoveMember_PrivateDataIsNotRecorded(t *testing.T) {
	t.Parallel()

	app := newFullApp(t, "partymgmt_http_remove_member_secret_schema")
	ctx := context.Background()
	party := app.newLinkedParty(t, "Secret")
	member, idMember := app.newMember(t, "secret-member@example.com")
	_, err := app.connPool.Exec(ctx, "update profiles set first_name = 'Miranda', last_name = 'Hidden' where id_profile = $1", idMember)
	testhelpers.Ok(t, err, "failed to rename member")
	testhelpers.Equals(t, party.path, member.send(t, http.MethodPost, "/join", url.Values{"token": {party.token}}).location())
	_, err = app.connPool.Exec(ctx, `with movie as (
			insert into movies (title, poster_url, tmdb_id, overview, tagline) values ('Heat', '', $1, '', '') returning id_movie
		)
		insert into party_movies (id_party, id_movie, id_added_by) select $2, id_movie, $3 from movie`, nextTMDBID(), party.id, idMember)
	testhelpers.Ok(t, err, "failed to insert movie")

	remove := func(wantStatus int) {
		t.Helper()
		got := party.owner.send(t, http.MethodPost, fmt.Sprintf("%s/members/%d/remove", party.path, idMember), nil)
		testhelpers.Assert(t, got.status == wantStatus, "removing %d from party %d: expected status %d, got %d with redirect %q", idMember, party.id, wantStatus, got.status, got.location())
	}
	requireMessage := func(want string) {
		t.Helper()
		testhelpers.Assert(t, strings.Contains(party.owner.get(t, party.path+"/edit").body, want), "party %d: expected the message %q", party.id, want)
	}

	remove(http.StatusSeeOther)
	requireMessage("Miranda Hidden was removed from the party. The old invite link no longer works.")
	testhelpers.Equals(t, 0, countRows(ctx, t, app.connPool, "party_movies", party.id))

	newLink := inviteLink(party.owner.send(t, http.MethodPost, party.path+"/invite_link", nil).body)
	newToken := strings.TrimPrefix(newLink, "/join?token=")
	remove(http.StatusSeeOther)
	requireMessage(goneWithLinkMessage)

	_, err = app.connPool.Exec(ctx, "alter table invitations rename to invitations_gone")
	testhelpers.Ok(t, err, "failed to rename table")
	remove(http.StatusInternalServerError)

	testhelpers.Assert(t, strings.Contains(app.log.String(), fmt.Sprintf("failed to remove member %d from party %d: ", idMember, party.id)), "expected the failure to be logged")
	app.requireRecorded(t, "removed member from party", party.id, idMember, "PartyService.RemoveMember", "PartyRepository.RemoveMember", "PartyService.GetInviteToken")
	app.requireNotRecorded(t, map[string]string{
		"first name": "Miranda", "last name": "Hidden", "party name": "Secret Club", "email of the member": "secret-member@example.com",
		"email of the owner": "secret-owner@example.com", "old token": party.token, "new token": newToken,
	})
}

// requireRecorded expects one info record with the message and the IDs, and the spans.
func (a *fullApp) requireRecorded(t *testing.T, msg string, idParty, idMember int, spans ...string) {
	t.Helper()
	successes := 0
	for line := range strings.Lines(a.log.String()) {
		var record struct {
			Level     string `json:"level"`
			Msg       string `json:"msg"`
			IDParty   int    `json:"party_id"`
			IDWatcher int    `json:"watcher_id"`
		}
		testhelpers.Ok(t, json.Unmarshal([]byte(line), &record), "failed to read a log record")
		if record.Msg != msg {
			continue
		}
		successes++
		testhelpers.Equals(t, "INFO", record.Level)
		testhelpers.Equals(t, [2]int{idParty, idMember}, [2]int{record.IDParty, record.IDWatcher})
	}
	testhelpers.Equals(t, 1, successes)

	names := map[string]bool{}
	for _, span := range a.spans.GetSpans() {
		names[span.Name] = true
	}
	for _, name := range spans {
		testhelpers.Assert(t, names[name], "expected a span %q", name)
	}
}

// requireNotRecorded expects none of the values, which are listed by what they are, in the log and the spans.
func (a *fullApp) requireNotRecorded(t *testing.T, private map[string]string) {
	t.Helper()
	log := a.log.String()
	var recorded strings.Builder
	for _, span := range a.spans.GetSpans() {
		fmt.Fprintf(&recorded, "%s %v %v %v\n", span.Name, span.Attributes, span.Events, span.Status)
	}
	testhelpers.Assert(t, strings.Contains(recorded.String(), "invite_token"), "expected the queries to be recorded")
	for what, value := range private {
		testhelpers.Assert(t, len(value) >= 6, "expected a value for the %s", what)
		testhelpers.Assert(t, !strings.Contains(log, value), "expected no %s in the log", what)
		testhelpers.Assert(t, !strings.Contains(recorded.String(), value), "expected no %s in the spans", what)
	}
}

func TestLeaveParty_JoinAgain(t *testing.T) {
	t.Parallel()

	app := newFullApp(t, "partymgmt_http_leave_party_rejoin_schema")
	ctx := t.Context()
	party := app.newLinkedParty(t, "Rejoin")
	member, idMember := app.newMember(t, "rejoin-member@example.com")
	join := func() {
		t.Helper()
		joined := member.send(t, http.MethodPost, "/join", url.Values{"token": {party.token}})
		testhelpers.Equals(t, party.path, joined.location())
		testhelpers.Equals(t, http.StatusOK, member.get(t, party.path).status)
	}
	join()
	_, err := app.connPool.Exec(ctx, `with movie as (
			insert into movies (title, poster_url, tmdb_id, overview, tagline) values ('Heat', '', $1, '', '') returning id_movie
		)
		insert into party_movies (id_party, id_movie, id_added_by) select $2, id_movie, $3 from movie`, nextTMDBID(), party.id, idMember)
	testhelpers.Ok(t, err, "failed to insert movie")

	testhelpers.Equals(t, "/parties", member.send(t, http.MethodPost, party.path+"/leave", nil).location())
	testhelpers.Equals(t, http.StatusNotFound, member.get(t, party.path).status)
	join()

	testhelpers.Equals(t, 2, countRows(ctx, t, app.connPool, "party_members", party.id))
	testhelpers.Equals(t, 0, countRows(ctx, t, app.connPool, "party_movies", party.id))
}

func TestLeaveParty_PrivateDataIsNotRecorded(t *testing.T) {
	t.Parallel()

	app := newFullApp(t, "partymgmt_http_leave_party_secret_schema")
	ctx := t.Context()
	party := app.newLinkedParty(t, "Secret")
	member, idMember := app.newMember(t, "secret-member@example.com")
	_, err := app.connPool.Exec(ctx, "update profiles set first_name = 'Miranda', last_name = 'Hidden' where id_profile = $1", idMember)
	testhelpers.Ok(t, err, "failed to rename member")
	testhelpers.Equals(t, party.path, member.send(t, http.MethodPost, "/join", url.Values{"token": {party.token}}).location())

	_, err = app.connPool.Exec(ctx, "alter table invitations rename to invitations_gone")
	testhelpers.Ok(t, err, "failed to rename table")
	testhelpers.Equals(t, http.StatusInternalServerError, member.send(t, http.MethodPost, party.path+"/leave", nil).status)
	_, err = app.connPool.Exec(ctx, "alter table invitations_gone rename to invitations")
	testhelpers.Ok(t, err, "failed to rename table back")

	left := member.send(t, http.MethodPost, party.path+"/leave", nil)
	testhelpers.Equals(t, http.StatusSeeOther, left.status)
	testhelpers.Equals(t, "/parties", left.location())
	testhelpers.Assert(t, strings.Contains(member.get(t, "/parties/").body, "You left Secret Club."), "party %d: expected the message on the party list", party.id)
	testhelpers.Equals(t, http.StatusNotFound, member.send(t, http.MethodPost, party.path+"/leave", nil).status)
	testhelpers.Equals(t, []string{"Miranda Hidden left Secret Club", "Miranda Hidden used your invite link to join Secret Club"}, ownerNotifications(ctx, t, app.connPool, party.idOwner))

	testhelpers.Assert(t, strings.Contains(app.log.String(), fmt.Sprintf("failed to remove member %d from party %d: ", idMember, party.id)), "expected the failure to be logged")
	app.requireRecorded(t, "member left party", party.id, idMember, "PartyService.LeaveParty", "PartyRepository.RemoveMember")
	app.requireNotRecorded(t, map[string]string{
		"first name": "Miranda", "last name": "Hidden", "party name": "Secret Club", "email of the member": "secret-member@example.com",
		"email of the owner": "secret-owner@example.com", "token": party.token,
	})
}
