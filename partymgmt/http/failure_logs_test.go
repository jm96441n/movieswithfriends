package http_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jm96441n/movieswithfriends/testhelpers"
)

// cancelQueries makes the queries that contain a text fail.
type cancelQueries struct{ containing string }

func (c cancelQueries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if !strings.Contains(data.SQL, c.containing) {
		return ctx
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	return ctx
}

func (cancelQueries) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestHandlers_LogServerErrorsOnce(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_http_failure_logs_schema")

	const (
		membership = "SELECT 1 FROM party_members"
		// lists is only in the query for the parties of a watcher.
		lists = "where party_members.id_member = $1"
	)
	form := url.Values{"partyID": {"{party}"}, "partyName": {"Secret Club"}}

	// {owner}, {member}, {invited}, {party}, {movie} and {invitation} stand for the IDs of the fixture. The invited person makes the requests to
	// /party_members and /invitations, and the owner all others.
	tests := map[string]struct {
		method, target string
		// failing is a part of the query that fails. Without it, the party has a movie that cannot be decoded.
		failing string
		// wantMsg is the start of the message.
		wantMsg string
	}{
		"party access, membership":  {http.MethodGet, "/parties/{party}", membership, "failed to check access to party: failed to check membership of watcher {owner} in party {party}: "},
		"party access, ownership":   {http.MethodGet, "/parties/{party}/edit", "SELECT id_owner", "failed to check access to party: failed to get owner of party {party} for watcher {owner}: "},
		"party":                     {http.MethodGet, "/parties/{party}", "member_count", "failed to get party {party}: failed to get party by id: "},
		"party, members":            {http.MethodGet, "/parties/{party}", "from party_members pm", "failed to get party {party}: failed to get party members: "},
		"party, movies":             {http.MethodGet, "/parties/{party}", "jsonb_agg", "failed to get party {party}: failed to get movies for party: "},
		"party, undecodable movie":  {http.MethodGet, "/parties/{party}", "", "failed to get party {party}: failed to get movies for party: failed to unmarshal unwatchedMovies: "},
		"party, invitations":        {http.MethodGet, "/parties/{party}", "FROM invitations", "failed to get invitations for party {party}: "},
		"party, invite link":        {http.MethodGet, "/parties/{party}", "invite_token", "failed to get invite link of party {party}: "},
		"edit party":                {http.MethodGet, "/parties/{party}/edit", "name from parties", "failed to get party {party}: "},
		"edit party, members":       {http.MethodGet, "/parties/{party}/edit", "from party_members pm", "failed to get members of party {party}: "},
		"invalid rename, members":   {http.MethodPost, "/parties/{party}/edit", "from party_members pm", "failed to get members of party {party}: "},
		"rename party":              {http.MethodPost, "/parties/{party}/edit", "UPDATE parties", "failed to rename party {party}: "},
		"remove member":             {http.MethodPost, "/parties/{party}/members/{member}/remove", "FOR NO KEY UPDATE", "failed to remove member {member} from party {party}: failed to lock party: "},
		"leave party":               {http.MethodPost, "/parties/{party}/leave", "FOR NO KEY UPDATE", "failed to remove member {owner} from party {party}: failed to lock party: "},
		"revoke invitation":         {http.MethodPost, "/parties/{party}/invitations/{invitation}/revoke", "DELETE FROM invitations", "failed to revoke invitation {invitation} of party {party}: failed to delete invitations: "},
		"parties":                   {http.MethodGet, "/parties/", lists, "failed to get parties and invites of watcher {owner}: "},
		"pick movie":                {http.MethodPost, "/parties/{party}/movies", "FOR NO KEY UPDATE", "failed to select movie for party {party}: "},
		"movie":                     {http.MethodGet, "/movies/{movie}", "id_movie", "failed to retrieve movie {movie} from db: "},
		"add to party dialog":       {http.MethodGet, "/movies/{movie}/modal?type=id", "party_movies", "failed to get parties of watcher {owner} to add movie: "},
		"accept invitation":         {http.MethodPost, "/party_members", "DELETE FROM invitations", "failed to add member {invited} to party {party}: failed to delete invite: "},
		"accept invitation, lists":  {http.MethodPost, "/party_members", lists, "failed to get parties and invites of watcher {invited}: "},
		"decline invitation":        {http.MethodDelete, "/invitations?partyID={party}", "DELETE FROM invitations", "failed to decline invite of watcher {invited} to party {party}: "},
		"decline invitation, lists": {http.MethodDelete, "/invitations?partyID={party}", lists, "failed to get parties and invites of watcher {invited}: "},
		"notifications":             {http.MethodGet, "/notifications", "SELECT message", "failed to get notifications of watcher {owner}: "},
		"notifications, mark read":  {http.MethodGet, "/notifications", "UPDATE notifications", "failed to mark notifications of watcher {owner} read: "},
		"notification count":        {http.MethodGet, "/notifications/count", "read_at IS NULL", "failed to get unread notification count of watcher {owner}: "},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := seedPartyFixture(ctx, t, connPool)
			replacer := strings.NewReplacer("{owner}", strconv.Itoa(f.idOwner), "{member}", strconv.Itoa(f.idMember), "{invited}", strconv.Itoa(f.idInvited),
				"{party}", strconv.Itoa(f.idParty), "{movie}", strconv.Itoa(f.idUnwatched), "{invitation}", strconv.Itoa(f.idInvitation))

			pool := connPool
			if tc.failing == "" {
				// JSON has no NaN, so the database sends it as a string.
				_, err := connPool.Exec(ctx, "update movies set rating = 'NaN' where id_movie = $1", f.idUnwatched)
				testhelpers.Ok(t, err, "failed to update movie")
			} else {
				config := connPool.Config()
				config.ConnConfig.Tracer = cancelQueries{containing: tc.failing}
				var err error
				pool, err = pgxpool.NewWithConfig(ctx, config)
				testhelpers.Ok(t, err, "failed to create pool")
				t.Cleanup(pool.Close)
			}

			idWatcher := f.idOwner
			if tc.target == "/party_members" || strings.HasPrefix(tc.target, "/invitations") {
				idWatcher = f.idInvited
			}
			body := url.Values{}
			for key, values := range form {
				body.Set(key, replacer.Replace(values[0]))
			}
			if name == "invalid rename, members" {
				body.Set("partyName", "")
			}
			app := newPartyApp(t, pool)
			rec := app.send(idWatcher, tc.method, replacer.Replace(tc.target), body, true)

			testhelpers.Equals(t, http.StatusInternalServerError, rec.Code)
			testhelpers.Equals(t, "Internal Server Error\n", rec.Body.String())
			logs := app.errorLog.String()
			testhelpers.Assert(t, strings.Count(logs, "\n") == 1, "expected one record of the failure, got %s", logs)
			for _, want := range []string{`msg="` + replacer.Replace(tc.wantMsg), " method=" + tc.method, " path=/"} {
				testhelpers.Assert(t, strings.Contains(logs, want), "expected a record with %s, got %s", want, logs)
			}
			for _, secret := range []string{"Secret", "Movie Club", pendingEmail, "Olive", "Mia", "Ingrid"} {
				testhelpers.Assert(t, !strings.Contains(app.infoLog.String(), secret), "expected %q not to be logged, got %s", secret, app.infoLog)
			}
		})
	}
}
