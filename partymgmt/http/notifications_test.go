package http_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestGetNotificationsHandler_ShowsTimeInNewYork(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_notification_time_schema")
	app := newPartyApp(t, connPool)
	f := seedPartyFixture(ctx, t, connPool)
	_, err := connPool.Exec(ctx, "insert into notifications (id_profile, message, created_at) values ($1, 'Hello', '2026-01-01 04:30:00+00')", f.idMember)
	testhelpers.Ok(t, err, "failed to insert notification")

	rec := app.send(f.idMember, http.MethodGet, "/notifications", nil, true)
	testhelpers.Equals(t, http.StatusOK, rec.Code)
	testhelpers.Assert(t, strings.Contains(rec.Body.String(), ">Dec 31, 2025 11:30 PM EST<"), "expected the time in New York, got: %s", rec.Body.String())
}
