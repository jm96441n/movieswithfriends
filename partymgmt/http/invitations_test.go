package http_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	partymgmthttp "github.com/jm96441n/movieswithfriends/partymgmt/http"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

// countingTelemetry only supports counting declined invitations.
type countingTelemetry struct {
	metrics.TelemetryProvider
	declined int
}

func (c *countingTelemetry) IncreaseInvitationDeclinedCounter(context.Context, *slog.Logger) {
	c.declined++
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

func TestDeclineInviteHandler(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_decline_invite_schema")
	t.Cleanup(connPool.Close)

	idOwner := insertProfile(ctx, t, connPool, "Olive")
	idInvited := insertProfile(ctx, t, connPool, "Ingrid")
	idStranger := insertProfile(ctx, t, connPool, "Sam")

	partyRepo := store.NewPartyRepository(connPool)
	idParty, err := partyRepo.CreateParty(ctx, idOwner, "Movie Club", "abcdef")
	testhelpers.Ok(t, err, "failed to create party")
	err = store.NewInvitationsRepository(connPool).CreateInviteForWatcher(ctx, idParty, idInvited, "ingrid@example.com")
	testhelpers.Ok(t, err, "failed to create invitation")

	logger := slog.New(slog.DiscardHandler)
	telemetry := &countingTelemetry{}
	notifications := partymgmt.NewNotificationsService(store.NewNotificationsRepository(connPool))

	decline := func(t *testing.T, idProfile int) partymgmthttp.PartiesIndexTemplateData {
		t.Helper()

		renderer := &recordingRenderer{}
		handlers := partymgmthttp.NewHandlers(partymgmthttp.Config{
			Renderer:     renderer,
			Logger:       logger,
			SessionStore: fixedSession{idProfile: idProfile},
			NewBaseTemplateData: func(*http.Request, http.ResponseWriter, string) web.BaseTemplateData {
				return web.BaseTemplateData{}
			},
			PartyService:         partymgmt.NewPartyService(logger, partyRepo),
			WatcherService:       partymgmt.NewWatcherService(store.NewWatcherRepository(connPool)),
			NotificationsService: notifications,
			PartiesRepository:    partyRepo,
			Telemetry:            telemetry,
		})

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

	ownerNotifications := func(t *testing.T) []string {
		t.Helper()
		recent, err := notifications.GetRecentNotifications(ctx, idOwner, 10)
		testhelpers.Ok(t, err, "failed to get notifications")
		messages := make([]string, 0, len(recent))
		for _, n := range recent {
			messages = append(messages, n.Message)
		}
		return messages
	}

	countInvitations := func(t *testing.T) int {
		t.Helper()
		var count int
		err := connPool.QueryRow(ctx, "select count(*) from invitations where id_party = $1", idParty).Scan(&count)
		testhelpers.Ok(t, err, "failed to count invitations")
		return count
	}

	// The steps depend on each other, so they run in order.
	t.Run("someone without an invitation changes nothing", func(t *testing.T) {
		decline(t, idStranger)
		testhelpers.Equals(t, 1, countInvitations(t))
		testhelpers.Equals(t, []string{}, ownerNotifications(t))
		testhelpers.Equals(t, 0, telemetry.declined)
	})

	want := []string{"Ingrid Test declined your invitation to Movie Club"}
	for _, name := range []string{"the invited person declines", "declining again changes nothing"} {
		t.Run(name, func(t *testing.T) {
			data := decline(t, idInvited)
			testhelpers.Equals(t, 0, len(data.InvitedParties))
			testhelpers.Equals(t, 0, len(data.Parties))
			testhelpers.Equals(t, 0, countInvitations(t))
			testhelpers.Equals(t, want, ownerNotifications(t))
			testhelpers.Equals(t, 1, telemetry.declined)
		})
	}
}

func insertProfile(ctx context.Context, t *testing.T, conn *pgxpool.Pool, firstName string) int {
	t.Helper()

	var id int
	err := conn.QueryRow(ctx, "insert into profiles (first_name, last_name) values ($1, 'Test') returning id_profile", firstName).Scan(&id)
	testhelpers.Ok(t, err, "failed to insert profile")
	return id
}
