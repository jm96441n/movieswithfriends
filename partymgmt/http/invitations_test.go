package http_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	partymgmthttp "github.com/jm96441n/movieswithfriends/partymgmt/http"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

// countingTelemetry only supports counting accepted and declined invitations.
type countingTelemetry struct {
	metrics.TelemetryProvider
	accepted, declined atomic.Int64
}

func (c *countingTelemetry) IncreaseInvitationAcceptedCounter(context.Context, *slog.Logger) {
	c.accepted.Add(1)
}

func (c *countingTelemetry) IncreaseInvitationDeclinedCounter(context.Context, *slog.Logger) {
	c.declined.Add(1)
}

// recordingFlash keeps the error messages shown to the user.
type recordingFlash struct{ errors, infos []string }

func (f *recordingFlash) SetErrorFlashMessage(_ http.ResponseWriter, _ *http.Request, msg string) {
	f.errors = append(f.errors, msg)
}
func (f *recordingFlash) SetInfoFlashMessage(_ http.ResponseWriter, _ *http.Request, msg string) {
	f.infos = append(f.infos, msg)
}

// recordingRenderer keeps the data passed to the last partial.
type recordingRenderer struct {
	page string
	data any
}

func (r *recordingRenderer) Render(http.ResponseWriter, *http.Request, int, string, any) {}
func (r *recordingRenderer) RenderPartial(w http.ResponseWriter, _ *http.Request, status int, page string, data any) {
	r.page, r.data = page, data
	w.WriteHeader(status)
}
func (r *recordingRenderer) ServerError(w http.ResponseWriter, _ *http.Request, err error) {
	http.Error(w, err.Error(), http.StatusInternalServerError)
}
func (r *recordingRenderer) ClientError(w http.ResponseWriter, _ *http.Request, status int, message string) {
	http.Error(w, message, status)
}

type fixedSession struct{ idProfile int }

func (s fixedSession) GetProfileIDFromSession(context.Context, *http.Request) (int, error) {
	return s.idProfile, nil
}
func (fixedSession) Logout(http.ResponseWriter, *http.Request) error { return nil }
func (fixedSession) SetReturnPath(http.ResponseWriter, *http.Request, string) error {
	return nil
}

func TestDeclineInviteHandler(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_decline_invite_schema")
	t.Cleanup(connPool.Close)

	idOwner := insertProfile(ctx, t, connPool, "Olive")
	idInvited := insertProfile(ctx, t, connPool, "Ingrid")
	idStranger := insertProfile(ctx, t, connPool, "Sam")

	partyRepo := store.NewPartyRepository(connPool)
	idParty, err := partyRepo.CreateParty(ctx, idOwner, "Movie Club")
	testhelpers.Ok(t, err, "failed to create party")
	testhelpers.InsertInvitation(ctx, t, connPool, idParty, &idInvited, "ingrid@example.com")

	telemetry := &countingTelemetry{}

	decline := func(t *testing.T, idProfile int) partymgmthttp.PartiesIndexTemplateData {
		t.Helper()

		renderer := &recordingRenderer{}
		handlers := newInvitationHandlers(connPool, idProfile, renderer, &recordingFlash{}, telemetry)

		req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/invitations?partyID=%d", idParty), nil)
		req = req.WithContext(context.WithValue(req.Context(), web.FullNameContextKey, "Ingrid Test"))
		rec := httptest.NewRecorder()
		handlers.DeclineInviteHandler(rec, req)

		testhelpers.Equals(t, http.StatusOK, rec.Code)
		testhelpers.Equals(t, "partials/party_list.gohtml", renderer.page)
		data, ok := renderer.data.(partymgmthttp.PartiesIndexTemplateData)
		testhelpers.Assert(t, ok, "unexpected template data %T", renderer.data)
		return data
	}

	// The steps depend on each other, so they run in order.
	t.Run("someone without an invitation changes nothing", func(t *testing.T) {
		decline(t, idStranger)
		testhelpers.Equals(t, 1, countRows(ctx, t, connPool, "invitations", idParty))
		testhelpers.Equals(t, []string{}, ownerNotifications(ctx, t, connPool, idOwner))
		testhelpers.Equals(t, int64(0), telemetry.declined.Load())
	})

	want := []string{"Ingrid Test declined your invitation to Movie Club"}
	for _, name := range []string{"the invited person declines", "declining again changes nothing"} {
		t.Run(name, func(t *testing.T) {
			data := decline(t, idInvited)
			testhelpers.Equals(t, 0, len(data.InvitedParties))
			testhelpers.Equals(t, 0, len(data.Parties))
			testhelpers.Equals(t, 0, countRows(ctx, t, connPool, "invitations", idParty))
			testhelpers.Equals(t, want, ownerNotifications(ctx, t, connPool, idOwner))
			testhelpers.Equals(t, int64(1), telemetry.declined.Load())
		})
	}
}

func TestAcceptInviteHandler(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_accept_invite_schema")
	t.Cleanup(connPool.Close)

	partyRepo := store.NewPartyRepository(connPool)

	type fixture struct {
		idOwner, idWatcher, idParty int
		telemetry                   *countingTelemetry
	}

	setup := func(t *testing.T) fixture {
		t.Helper()
		f := fixture{
			idOwner:   insertProfile(ctx, t, connPool, "Olive"),
			idWatcher: insertProfile(ctx, t, connPool, "Ingrid"),
			telemetry: &countingTelemetry{},
		}
		var err error
		f.idParty, err = partyRepo.CreateParty(ctx, f.idOwner, "Movie Club")
		testhelpers.Ok(t, err, "failed to create party")
		return f
	}
	invite := func(t *testing.T, f fixture) {
		t.Helper()
		testhelpers.InsertInvitation(ctx, t, connPool, f.idParty, &f.idWatcher, "ingrid@example.com")
	}

	type response struct {
		rec      *httptest.ResponseRecorder
		renderer *recordingRenderer
		flash    *recordingFlash
	}
	accept := func(f fixture, idParty int, htmx bool) response {
		res := response{rec: httptest.NewRecorder(), renderer: &recordingRenderer{}, flash: &recordingFlash{}}
		handlers := newInvitationHandlers(connPool, f.idWatcher, res.renderer, res.flash, f.telemetry)

		req := httptest.NewRequest(http.MethodPost, "/party_members", strings.NewReader(fmt.Sprintf("partyID=%d", idParty)))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if htmx {
			req.Header.Set("HX-Request", "true")
		}
		req = req.WithContext(context.WithValue(req.Context(), web.FullNameContextKey, "Ingrid Test"))
		handlers.AcceptInviteHandler(res.rec, req)
		return res
	}

	assertAccepted := func(t *testing.T, res response) {
		t.Helper()
		testhelpers.Equals(t, http.StatusOK, res.rec.Code)
		testhelpers.Equals(t, 0, len(res.flash.errors))
		testhelpers.Equals(t, "InvitationAccepted", res.rec.Header().Get("HX-Trigger-After-Swap"))
		testhelpers.Equals(t, "partials/party_list.gohtml", res.renderer.page)
		data, ok := res.renderer.data.(partymgmthttp.PartiesIndexTemplateData)
		testhelpers.Assert(t, ok, "unexpected template data %T", res.renderer.data)
		testhelpers.Equals(t, 1, len(data.Parties))
		testhelpers.Equals(t, 0, len(data.InvitedParties))
	}
	// assertState expects the owner to have been told about every counted accept.
	assertState := func(t *testing.T, f fixture, members, accepted int) {
		t.Helper()
		want := []string{}
		for range accepted {
			want = append(want, "Ingrid Test accepted your invitation to Movie Club")
		}
		testhelpers.Equals(t, members, countRows(ctx, t, connPool, "party_members", f.idParty))
		testhelpers.Equals(t, 0, countRows(ctx, t, connPool, "invitations", f.idParty))
		testhelpers.Equals(t, want, ownerNotifications(ctx, t, connPool, f.idOwner))
		testhelpers.Equals(t, int64(accepted), f.telemetry.accepted.Load())
	}

	tests := map[string]func(t *testing.T){
		"without an invitation the request is rejected": func(t *testing.T) {
			f := setup(t)
			for _, idParty := range []int{f.idParty, 999999} {
				for _, htmx := range []bool{true, false} {
					res := accept(f, idParty, htmx)
					wantStatus, wantLocation, wantHXRedirect := http.StatusSeeOther, "/parties", ""
					if htmx {
						wantStatus, wantLocation, wantHXRedirect = http.StatusOK, "", "/parties"
						testhelpers.Equals(t, "", res.rec.Body.String())
					}
					testhelpers.Equals(t, wantStatus, res.rec.Code)
					testhelpers.Equals(t, wantLocation, res.rec.Header().Get("Location"))
					testhelpers.Equals(t, wantHXRedirect, res.rec.Header().Get("HX-Redirect"))
					testhelpers.Equals(t, "", res.rec.Header().Get("HX-Trigger-After-Swap"))
					testhelpers.Equals(t, "", res.renderer.page)
					testhelpers.Equals(t, []string{"This invitation is no longer available."}, res.flash.errors)
				}
			}
			assertState(t, f, 1, 0)
		},
		"an invitation to another party does not help": func(t *testing.T) {
			f := setup(t)
			invited := setup(t)
			invited.idWatcher = f.idWatcher
			invite(t, invited)

			testhelpers.Equals(t, "/parties", accept(f, f.idParty, true).rec.Header().Get("HX-Redirect"))
			assertState(t, f, 1, 0)
			testhelpers.Equals(t, 1, countRows(ctx, t, connPool, "invitations", invited.idParty))
		},
		"the invited person joins once, even when accepting again": func(t *testing.T) {
			f := setup(t)
			invite(t, f)
			for range 2 {
				assertAccepted(t, accept(f, f.idParty, true))
				assertState(t, f, 2, 1)
			}
		},
		"a member's leftover invitation is removed": func(t *testing.T) {
			f := setup(t)
			testhelpers.Ok(t, partyRepo.CreatePartyMember(ctx, f.idWatcher, f.idParty), "failed to add member")
			invite(t, f)
			assertAccepted(t, accept(f, f.idParty, true))
			assertState(t, f, 2, 0)
		},
		"concurrent accepts join once": func(t *testing.T) {
			f := setup(t)
			invite(t, f)

			responses := make([]response, 4)
			var wg sync.WaitGroup
			for i := range responses {
				wg.Go(func() { responses[i] = accept(f, f.idParty, true) })
			}
			wg.Wait()

			for _, res := range responses {
				assertAccepted(t, res)
			}
			assertState(t, f, 2, 1)
		},
	}

	for name, test := range tests {
		t.Run(name, test)
	}
}

func newInvitationHandlers(conn *pgxpool.Pool, idProfile int, renderer *recordingRenderer, flash *recordingFlash, telemetry *countingTelemetry) *partymgmthttp.Handlers {
	logger := slog.New(slog.DiscardHandler)
	partyRepo := store.NewPartyRepository(conn)
	return partymgmthttp.NewHandlers(partymgmthttp.Config{
		Renderer:      renderer,
		Logger:        logger,
		FlashMessager: flash,
		SessionStore:  fixedSession{idProfile: idProfile},
		NewBaseTemplateData: func(*http.Request, http.ResponseWriter, string) web.BaseTemplateData {
			return web.BaseTemplateData{}
		},
		PartyService:         partymgmt.NewPartyService(partyRepo),
		WatcherService:       partymgmt.NewWatcherService(store.NewWatcherRepository(conn)),
		NotificationsService: partymgmt.NewNotificationsService(store.NewNotificationsRepository(conn)),
		PartiesRepository:    partyRepo,
		Telemetry:            telemetry,
	})
}

func ownerNotifications(ctx context.Context, t *testing.T, conn *pgxpool.Pool, idOwner int) []string {
	t.Helper()

	notifications := partymgmt.NewNotificationsService(store.NewNotificationsRepository(conn))
	recent, err := notifications.GetRecentNotifications(ctx, idOwner, 10)
	testhelpers.Ok(t, err, "failed to get notifications")
	messages := make([]string, 0, len(recent))
	for _, n := range recent {
		messages = append(messages, n.Message)
	}
	return messages
}

// countRows counts the rows of a table that belong to the party.
func countRows(ctx context.Context, t *testing.T, conn *pgxpool.Pool, table string, idParty int) int {
	t.Helper()

	var count int
	err := conn.QueryRow(ctx, fmt.Sprintf("select count(*) from %s where id_party = $1", table), idParty).Scan(&count)
	testhelpers.Ok(t, err, "failed to count rows")
	return count
}

func insertProfile(ctx context.Context, t *testing.T, conn *pgxpool.Pool, firstName string) int {
	t.Helper()

	var id int
	err := conn.QueryRow(ctx, "insert into profiles (first_name, last_name) values ($1, 'Test') returning id_profile", firstName).Scan(&id)
	testhelpers.Ok(t, err, "failed to insert profile")
	return id
}

func TestCreateInviteHandler(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_create_invite_schema")
	t.Cleanup(connPool.Close)
	app := newPartyApp(t, connPool)

	idOwner := insertProfile(ctx, t, connPool, "Olive")
	idRegistered := insertProfile(ctx, t, connPool, "Ingrid")
	_, err := connPool.Exec(ctx, `with account as (insert into accounts (email, password) values ('ingrid@example.com', 'hash') returning id_account)
		update profiles set id_account = account.id_account from account where id_profile = $1`, idRegistered)
	testhelpers.Ok(t, err, "failed to insert account")

	invite := func(t *testing.T, email string) (body string, idProfile *int) {
		t.Helper()
		idParty, err := store.NewPartyRepository(connPool).CreateParty(ctx, idOwner, "Movie Club")
		testhelpers.Ok(t, err, "failed to create party")

		rec := app.send(idOwner, http.MethodPost, "/invitations", url.Values{"email": {email}, "partyID": {fmt.Sprint(idParty)}}, true)
		testhelpers.Equals(t, http.StatusOK, rec.Code)

		var stored string
		var idInvitation int
		err = connPool.QueryRow(ctx, "select id_invitation, email, id_profile from invitations where id_party = $1", idParty).Scan(&idInvitation, &stored, &idProfile)
		testhelpers.Ok(t, err, "failed to get invitation")
		testhelpers.Equals(t, strings.ToLower(strings.TrimSpace(email)), stored)

		// Only the address and the IDs of the party and the invitation may differ between responses.
		body = strings.ReplaceAll(rec.Body.String(), stored, "EMAIL")
		body = strings.ReplaceAll(body, fmt.Sprintf("/parties/%d/invitations/%d/", idParty, idInvitation), "REVOKE")
		return strings.ReplaceAll(body, fmt.Sprintf(`value="%d"`, idParty), "PARTY"), idProfile
	}

	registeredBody, idProfile := invite(t, " Ingrid@Example.com ")
	testhelpers.Equals(t, &idRegistered, idProfile)
	unregisteredBody, idProfile := invite(t, "sam@example.com")
	testhelpers.Equals(t, (*int)(nil), idProfile)

	testhelpers.Assert(t, strings.Contains(registeredBody, ">EMAIL</div>"), "expected the pending invitation in the response")
	testhelpers.Equals(t, registeredBody, unregisteredBody)
}

func TestCreateInviteHandler_InvitedAgain(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_invited_again_schema")
	app, f := newPartyApp(t, connPool), seedPartyFixture(ctx, t, connPool)

	for i, email := range []string{"sam@example.com", " Sam@Example.com "} {
		rec := app.send(f.idOwner, http.MethodPost, "/invitations", url.Values{"email": {email}, "partyID": {fmt.Sprint(f.idParty)}}, true)
		testhelpers.Equals(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		testhelpers.Equals(t, 1, strings.Count(body, ">sam@example.com</div>"))
		testhelpers.Equals(t, i == 0, strings.Contains(body, `<span class="visually-hidden">Invited sam@example.com</span>`))
		testhelpers.Equals(t, i == 1, strings.Contains(body, `<div class="alert alert-info text-break m-3 mb-0">sam@example.com is already invited</div>`))
		testhelpers.Assert(t, strings.Contains(body, `value=""`), "expected an empty field")
		testhelpers.Assert(t, !strings.Contains(body, "is-invalid"), "expected no error")
	}
}

// Without the pending invites, no new row shows that the invite worked.
func TestCreateInviteHandler_PendingInvitesFail(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_pending_invites_fail_schema")
	f := seedPartyFixture(ctx, t, connPool)
	config := connPool.Config()
	// Only in the query for the pending invites, unlike "FROM invitations", which creating an invite needs too.
	config.ConnConfig.Tracer = cancelQueries{containing: "AS invited_at"}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	testhelpers.Ok(t, err, "failed to create pool")
	t.Cleanup(pool.Close)

	for _, want := range []string{"Invited tom&amp;sam@example.com", "tom&amp;sam@example.com is already invited"} {
		app := newPartyApp(t, pool)
		rec := app.send(f.idOwner, http.MethodPost, "/invitations", url.Values{"email": {"tom&sam@example.com"}, "partyID": {fmt.Sprint(f.idParty)}}, true)
		testhelpers.Equals(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		testhelpers.Assert(t, strings.Contains(body, `<div class="alert alert-info text-break m-3 mb-0">`+want+`</div>`), "expected %q on the screen, got %s", want, body)
		testhelpers.Equals(t, 1, strings.Count(body, "sam@example.com"))
		testhelpers.Equals(t, 1, strings.Count(body, "There was an error loading pending invites."))
		logs := app.errorLog.String()
		testhelpers.Assert(t, strings.Count(logs, "\n") == 1 && strings.Contains(logs, "Failed to get invitations"), "expected one record of the failure, got %s", logs)
	}
}

func TestCreateInviteHandler_Member(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_invite_member_schema")
	app, f := newPartyApp(t, connPool), seedPartyFixture(ctx, t, connPool)
	for email, idProfile := range map[string]int{"olive@example.com": f.idOwner, "mia@example.com": f.idMember} {
		_, err := connPool.Exec(ctx, `with account as (insert into accounts (email, password) values ($1, 'hash') returning id_account)
			update profiles set id_account = account.id_account from account where id_profile = $2`, email, idProfile)
		testhelpers.Ok(t, err, "failed to insert account")
	}

	before := databaseState(ctx, t, connPool)
	for name, email := range map[string]string{"owner": "olive@example.com", "member": "Mia@Example.com"} {
		t.Run(name, func(t *testing.T) {
			rec := app.send(f.idOwner, http.MethodPost, "/invitations", url.Values{"email": {email}, "partyID": {fmt.Sprint(f.idParty)}}, true)
			testhelpers.Equals(t, http.StatusOK, rec.Code)
			body := rec.Body.String()
			for _, want := range []string{
				"This person is already in the party",
				fmt.Sprintf(`value="%s"`, email),
				"is-invalid",
				`aria-invalid="true" aria-describedby="inviteEmailFeedback"`,
				pendingEmail,
			} {
				testhelpers.Assert(t, strings.Contains(body, want), "expected %q", want)
			}
			testhelpers.Assert(t, !strings.Contains(body, "Invited "+strings.ToLower(email)), "expected no success message")
			testhelpers.Equals(t, before, databaseState(ctx, t, connPool))
			testhelpers.Equals(t, "", app.errorLog.String())
			testhelpers.Assert(t, !strings.Contains(app.infoLog.String(), "successfully invited user"), "expected no success to be logged")
		})
	}
}

func TestCreateInviteHandler_InvalidEmail(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_invalid_invite_schema")
	t.Cleanup(connPool.Close)

	const (
		tooLong    = "Email must be 100 characters or fewer"
		required   = "Email is required"
		malformed  = "Enter a valid email address, like name@example.com"
		generic    = "There was an error inviting this member, try again."
		successLog = "successfully invited user"
	)
	send := func(t *testing.T, app partyApp, f partyFixture, email string) string {
		t.Helper()
		rec := app.send(f.idOwner, http.MethodPost, "/invitations", url.Values{"email": {email}, "partyID": {fmt.Sprint(f.idParty)}}, true)
		testhelpers.Equals(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		testhelpers.Assert(t, strings.Contains(body, `maxlength="100"`), "expected the maximum length")
		return body
	}
	longest := strings.Repeat("é", 88) + "@example.com"

	t.Run("the longest email is invited and the form is emptied", func(t *testing.T) {
		app, f := newPartyApp(t, connPool), seedPartyFixture(ctx, t, connPool)
		body := send(t, app, f, " "+longest+" ")
		testhelpers.Assert(t, strings.Contains(body, ">"+longest+"</div>"), "expected the pending invitation")
		testhelpers.Assert(t, strings.Contains(body, `value=""`), "expected an empty field")
		testhelpers.Assert(t, !strings.Contains(body, "is-invalid") && !strings.Contains(body, tooLong), "expected no error")
		testhelpers.Assert(t, strings.Contains(app.infoLog.String(), successLog), "expected the invitation to be logged")
	})

	t.Run("a domain without a dot is invited", func(t *testing.T) {
		app, f := newPartyApp(t, connPool), seedPartyFixture(ctx, t, connPool)
		body := send(t, app, f, "sam@localhost")
		testhelpers.Assert(t, strings.Contains(body, ">sam@localhost</div>"), "expected the pending invitation")
		testhelpers.Assert(t, !strings.Contains(body, "is-invalid"), "expected no error")
	})

	for name, tc := range map[string]struct{ email, want string }{
		"too long":        {"É" + longest, tooLong},
		"empty":           {"", required},
		"only whitespace": {"  ", required},
		"malformed":       {"Sam.example.com", malformed},
	} {
		t.Run(name+" is rejected and kept in the form", func(t *testing.T) {
			app, f := newPartyApp(t, connPool), seedPartyFixture(ctx, t, connPool)
			before := databaseState(ctx, t, connPool)
			body := send(t, app, f, tc.email)
			for _, want := range []string{
				fmt.Sprintf(`value="%s"`, tc.email),
				"is-invalid",
				`aria-invalid="true" aria-describedby="inviteEmailFeedback"`,
				pendingEmail,
			} {
				testhelpers.Assert(t, strings.Contains(body, want), "expected %q", want)
			}
			for _, message := range []string{tooLong, required, malformed} {
				testhelpers.Equals(t, message == tc.want, strings.Contains(body, message))
			}
			testhelpers.Assert(t, !strings.Contains(body, generic), "unexpected generic error")
			testhelpers.Equals(t, before, databaseState(ctx, t, connPool))
			testhelpers.Equals(t, "", app.errorLog.String())
			testhelpers.Assert(t, !strings.Contains(app.infoLog.String(), successLog), "expected no success to be logged")
			if strings.TrimSpace(tc.email) != "" {
				testhelpers.Assert(t, !strings.Contains(app.infoLog.String(), tc.email), "expected the email not to be logged")
			}
		})
	}

	t.Run("other failures keep the email too", func(t *testing.T) {
		app, f := newPartyApp(t, connPool), seedPartyFixture(ctx, t, connPool)
		_, err := connPool.Exec(ctx, "alter table invitations add constraint no_sam check (email <> 'sam@example.com')")
		testhelpers.Ok(t, err, "failed to add constraint")
		body := send(t, app, f, "sam@example.com")
		testhelpers.Assert(t, strings.Contains(body, generic), "expected the generic error")
		testhelpers.Assert(t, strings.Contains(body, `value="sam@example.com"`), "expected the email in the form")
		testhelpers.Assert(t, !strings.Contains(body, "is-invalid"), "expected the field not to be marked")
		testhelpers.Assert(t, strings.Contains(app.errorLog.String(), "Failed to create invite"), "expected the error to be logged")
		testhelpers.Assert(t, !strings.Contains(app.infoLog.String(), successLog), "expected no success to be logged")
	})
}

const invitationGoneMessage = "This invitation was already gone. It may have been accepted, declined or revoked."

func TestRevokeInviteHandler(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_revoke_invite_schema")
	revoke := func(t *testing.T, app partyApp, f partyFixture, idInvitation string) string {
		t.Helper()
		rec := app.send(f.idOwner, http.MethodPost, fmt.Sprintf("/parties/%d/invitations/%s/revoke", f.idParty, idInvitation), nil, true)
		testhelpers.Equals(t, http.StatusOK, rec.Code)
		testhelpers.Equals(t, "", app.errorLog.String())
		return rec.Body.String()
	}
	requireContains := func(t *testing.T, body string, wanted ...string) {
		t.Helper()
		for _, want := range wanted {
			testhelpers.Assert(t, strings.Contains(body, want), "expected %q in %s", want, body)
		}
	}

	t.Run("the button names the address", func(t *testing.T) {
		app, f := newPartyApp(t, connPool), seedPartyFixture(ctx, t, connPool)
		body := app.send(f.idOwner, http.MethodGet, fmt.Sprintf("/parties/%d", f.idParty), nil, false).Body.String()
		requireContains(t, body,
			fmt.Sprintf(`hx-post="/parties/%d/invitations/%d/revoke"`, f.idParty, f.idInvitation),
			`aria-label="Revoke invitation for `+pendingEmail+`"`,
			`hx-confirm="Revoke the invitation for `+pendingEmail+`?`,
		)
		testhelpers.Assert(t, !strings.Contains(body, "autofocus"), "expected the focus to stay when the page loads")
	})

	t.Run("revoking the only one", func(t *testing.T) {
		app, f := newPartyApp(t, connPool), seedPartyFixture(ctx, t, connPool)
		body := revoke(t, app, f, fmt.Sprint(f.idInvitation))
		requireContains(t, body, `<span class="visually-hidden">Revoked the invitation for `+pendingEmail+`</span>`, "No pending invites.", "autofocus")
		testhelpers.Equals(t, 1, strings.Count(body, pendingEmail))
		testhelpers.Equals(t, 0, countRows(ctx, t, connPool, "invitations", f.idParty))
		testhelpers.Equals(t, []string{}, ownerNotifications(ctx, t, connPool, f.idInvited))
		testhelpers.Assert(t, !strings.Contains(app.infoLog.String(), pendingEmail), "expected the email not to be logged")

		rec := app.send(f.idInvited, http.MethodPost, "/party_members", url.Values{"partyID": {fmt.Sprint(f.idParty)}}, true)
		testhelpers.Equals(t, "/parties", rec.Header().Get("HX-Redirect"))
		testhelpers.Equals(t, []string{"This invitation is no longer available."}, app.flash.errors)
		testhelpers.Equals(t, 2, countRows(ctx, t, connPool, "party_members", f.idParty))

		rec = app.send(f.idOwner, http.MethodPost, "/invitations", url.Values{"email": {pendingEmail}, "partyID": {fmt.Sprint(f.idParty)}}, true)
		requireContains(t, rec.Body.String(), "Invited "+pendingEmail, ">"+pendingEmail+"</div>")
	})

	t.Run("the others stay listed", func(t *testing.T) {
		app, f := newPartyApp(t, connPool), seedPartyFixture(ctx, t, connPool)
		testhelpers.InsertInvitation(ctx, t, connPool, f.idParty, nil, "other@example.com")
		body := revoke(t, app, f, fmt.Sprint(f.idInvitation))
		requireContains(t, body, ">other@example.com</div>")
		testhelpers.Assert(t, !strings.Contains(body, "No pending invites."), "expected the other invitation")
	})

	t.Run("an invitation that is not pending in the party", func(t *testing.T) {
		f, other := seedPartyFixture(ctx, t, connPool), seedPartyFixture(ctx, t, connPool)
		before := databaseState(ctx, t, connPool)
		for _, id := range []string{fmt.Sprint(other.idInvitation), "999999", "0", "-1", "abc", "99999999999"} {
			body := revoke(t, newPartyApp(t, connPool), f, id)
			requireContains(t, body, invitationGoneMessage, ">"+pendingEmail+"</div>", "autofocus")
			testhelpers.Assert(t, !strings.Contains(body, "Revoked the invitation"), "expected no success message")
		}
		testhelpers.Equals(t, before, databaseState(ctx, t, connPool))
	})

	t.Run("accepted in the meantime", func(t *testing.T) {
		app, f := newPartyApp(t, connPool), seedPartyFixture(ctx, t, connPool)
		app.send(f.idInvited, http.MethodPost, "/party_members", url.Values{"partyID": {fmt.Sprint(f.idParty)}}, true)
		body := revoke(t, app, f, fmt.Sprint(f.idInvitation))
		requireContains(t, body, invitationGoneMessage, "No pending invites.")
		testhelpers.Assert(t, !strings.Contains(body, "Revoked the invitation"), "expected no success message")
		testhelpers.Equals(t, 3, countRows(ctx, t, connPool, "party_members", f.idParty))
	})

	t.Run("the pending invites cannot be loaded", func(t *testing.T) {
		f := seedPartyFixture(ctx, t, connPool)
		config := connPool.Config()
		config.ConnConfig.Tracer = cancelQueries{containing: "AS invited_at"}
		pool, err := pgxpool.NewWithConfig(ctx, config)
		testhelpers.Ok(t, err, "failed to create pool")
		t.Cleanup(pool.Close)
		rec := newPartyApp(t, pool).send(f.idOwner, http.MethodPost, fmt.Sprintf("/parties/%d/invitations/%d/revoke", f.idParty, f.idInvitation), nil, true)
		testhelpers.Equals(t, http.StatusOK, rec.Code)
		body := rec.Body.String()
		requireContains(t, body, `<div class="alert alert-info text-break m-3 mb-0">Revoked the invitation for `+pendingEmail+`</div>`, "There was an error loading pending invites.")
		testhelpers.Assert(t, !strings.Contains(body, "No pending invites."), "expected no claim about the other invitations")
	})
}

func TestRevokeInvite_PrivateDataIsNotRecorded(t *testing.T) {
	t.Parallel()

	app := newFullApp(t, "partymgmt_http_revoke_invite_secret_schema")
	ctx := t.Context()
	party := app.newLinkedParty(t, "Secret")
	idInvitation := testhelpers.InsertInvitation(ctx, t, app.connPool, party.id, nil, "secret-invited@example.com")
	path := fmt.Sprintf("%s/invitations/%d/revoke", party.path, idInvitation)

	testhelpers.Equals(t, http.StatusOK, party.owner.send(t, http.MethodPost, path, nil).status)
	testhelpers.Equals(t, 0, countRows(ctx, t, app.connPool, "invitations", party.id))
	testhelpers.Equals(t, "/join?token="+party.token, inviteLink(party.owner.send(t, http.MethodPost, party.path+"/invite_link", nil).body))
	_, err := app.connPool.Exec(ctx, "alter table invitations rename to invitations_gone")
	testhelpers.Ok(t, err, "failed to rename table")
	testhelpers.Equals(t, http.StatusInternalServerError, party.owner.send(t, http.MethodPost, path, nil).status)

	log := app.log.String()
	for _, want := range []string{"revoked invitation", fmt.Sprintf("failed to revoke invitation %d of party %d: ", idInvitation, party.id)} {
		testhelpers.Assert(t, strings.Contains(log, want), "expected %q in the log", want)
	}
	app.requireNotRecorded(t, map[string]string{"invited email": "secret-invited@example.com"})
}
