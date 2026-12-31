package migrations_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/migrations"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestMigrations_GoDownAndUpAgain(t *testing.T) {
	t.Parallel()

	const (
		schema = "migrations_down_and_up"
		// addEmailToInvitations is the version that makes invitations.id_profile nullable.
		addEmailToInvitations = 20250203211832
	)

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, schema)
	t.Cleanup(connPool.Close)

	migrated := schemaObjects(ctx, t, connPool, schema)
	testhelpers.Assert(t, len(migrated) > 0, "expected the migrations to create objects in schema %s", schema)

	// Migrating down to get an empty schema would not show which migration leaves something behind.
	_, err := connPool.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE; CREATE SCHEMA "+schema)
	testhelpers.Ok(t, err, "failed to empty the schema")

	provider := newProvider(t, connPool)
	for _, source := range provider.ListSources() {
		want := schemaObjects(ctx, t, connPool, schema)

		_, err = provider.UpByOne(ctx)
		testhelpers.Ok(t, err, "failed to migrate up to %s", source.Path)
		_, err = provider.Down(ctx)
		testhelpers.Ok(t, err, "failed to migrate down from %s", source.Path)

		if source.Version == addEmailToInvitations {
			// Going down keeps id_profile nullable, because invitations to people without an account have no profile.
			i := slices.Index(want, "column invitations.id_profile integer NOT NULL")
			testhelpers.Assert(t, i >= 0, "expected invitations.id_profile to be required before %s", source.Path)
			want[i] = "column invitations.id_profile integer"
		}

		assertSameObjects(t, want, schemaObjects(ctx, t, connPool, schema), "after migrating down from "+source.Path)

		_, err = provider.UpByOne(ctx)
		testhelpers.Ok(t, err, "failed to migrate up to %s again", source.Path)
	}

	assertSameObjects(t, migrated, schemaObjects(ctx, t, connPool, schema), "after migrating all the way up again")
	assertPublicSchemaEmpty(ctx, t, connPool)
}

// assertSameObjects compares two results of schemaObjects and shows only the differences.
func assertSameObjects(t *testing.T, want, got []string, when string) {
	t.Helper()

	without := func(objects, excluded []string) []string {
		return slices.DeleteFunc(slices.Clone(objects), func(object string) bool {
			return slices.Contains(excluded, object)
		})
	}
	missing, unexpected := without(want, got), without(got, want)
	testhelpers.Assert(t, len(missing) == 0 && len(unexpected) == 0,
		"schema differs %s\nmissing: %q\nunexpected: %q", when, missing, unexpected)
}

func TestMigrations_GoingDownRestoresPartyOwner(t *testing.T) {
	t.Parallel()

	const (
		schema = "migrations_restore_party_owner"
		// addOwnerIDToParties is the version before the one that drops party_members.owner.
		addOwnerIDToParties = 20250216131137
	)

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, schema)
	t.Cleanup(connPool.Close)

	var ownerID, memberID, partyID int
	const insertProfile = "INSERT INTO profiles (first_name, last_name) VALUES ($1, 'Test') RETURNING id_profile"
	err := connPool.QueryRow(ctx, insertProfile, "Owner").Scan(&ownerID)
	testhelpers.Ok(t, err, "failed to insert owner")
	err = connPool.QueryRow(ctx, insertProfile, "Member").Scan(&memberID)
	testhelpers.Ok(t, err, "failed to insert member")
	err = connPool.QueryRow(ctx, "INSERT INTO parties (name, id_owner) VALUES ('Party', $1) RETURNING id_party", ownerID).Scan(&partyID)
	testhelpers.Ok(t, err, "failed to insert party")
	_, err = connPool.Exec(ctx, "INSERT INTO party_members (id_party, id_member) VALUES ($1, $2), ($1, $3)", partyID, ownerID, memberID)
	testhelpers.Ok(t, err, "failed to insert party members")

	_, err = newProvider(t, connPool).DownTo(ctx, addOwnerIDToParties)
	testhelpers.Ok(t, err, "failed to migrate down")

	rows, err := connPool.Query(ctx, "SELECT id_member FROM party_members WHERE owner AND id_party = $1", partyID)
	testhelpers.Ok(t, err, "failed to query owners")
	owners, err := pgx.CollectRows(rows, pgx.RowTo[int])
	testhelpers.Ok(t, err, "failed to read owners")
	testhelpers.Equals(t, []int{ownerID}, owners)
}

const (
	// beforeNormalizeEmails is the version before the one that normalizes emails.
	beforeNormalizeEmails = 20261227150000

	insertAccount = "INSERT INTO accounts (email, password) VALUES ($1, 'hash') RETURNING id_account"
)

func TestMigrations_NormalizeEmails(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "migrations_normalize_emails")
	t.Cleanup(connPool.Close)
	provider := newProvider(t, connPool)
	_, err := provider.DownTo(ctx, beforeNormalizeEmails)
	testhelpers.Ok(t, err, "failed to migrate down")

	emails := []string{
		"jane@example.com", " Sam@Example.com ", "\t\n\v\f\rTABS@example.com\r\f\v\n\t", "JOSÉ.İK@Example.com", "José.İk@example.com", "\u00a0Nbsp@example.com",
		" \t\v",
	}
	var normalized []string
	for _, email := range emails {
		normalized = append(normalized, identityaccess.NormalizeEmail(email))
		_, err = connPool.Exec(ctx, insertAccount, email)
		testhelpers.Ok(t, err, "failed to insert account")
	}
	_, err = connPool.Exec(ctx, `
		WITH owner AS (INSERT INTO profiles (first_name, last_name) VALUES ('Olive', 'Test') RETURNING id_profile),
		party AS (INSERT INTO parties (name, id_owner) SELECT 'Party', id_profile FROM owner RETURNING id_party)
		INSERT INTO invitations (id_party, email) SELECT id_party, unnest($1::text[]) FROM party`, append(emails, "sam@example.com"))
	testhelpers.Ok(t, err, "failed to insert invitations")

	_, err = provider.Up(ctx)
	testhelpers.Ok(t, err, "failed to migrate up")
	const accountEmails, invitationEmails = "SELECT email FROM accounts ORDER BY id_account", "SELECT email FROM invitations ORDER BY id_invitation"
	testhelpers.Equals(t, normalized, queryStrings(ctx, t, connPool, accountEmails))
	testhelpers.Equals(t, append(normalized, "sam@example.com"), queryStrings(ctx, t, connPool, invitationEmails))

	assertViolates := func(email, constraint string) {
		t.Helper()
		_, err := connPool.Exec(ctx, insertAccount, email)
		var pgErr *pgconn.PgError
		testhelpers.Assert(t, errors.As(err, &pgErr), "expected a database error, got %v", err)
		testhelpers.Equals(t, constraint, pgErr.ConstraintName)
	}
	for _, email := range []string{"Sam@example.com", "sam@example.com ", "\vnew@example.com"} {
		assertViolates(email, "accounts_email_normalized")
	}
	assertViolates("sam@example.com", "unique_email_addresses")

	// Going down allows other spellings again, but does not bring back the original ones.
	_, err = provider.DownTo(ctx, beforeNormalizeEmails)
	testhelpers.Ok(t, err, "failed to migrate down again")
	testhelpers.Equals(t, normalized, queryStrings(ctx, t, connPool, accountEmails))
	assertViolates("sam@example.com", "unique_email_addresses")
	_, err = connPool.Exec(ctx, insertAccount, "Sam@example.com")
	testhelpers.Ok(t, err, "expected another case to be allowed")
}

func TestMigrations_NormalizeEmailsStopsOnConflicts(t *testing.T) {
	t.Parallel()

	const schema = "migrations_normalize_emails_conflict"

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, schema)
	t.Cleanup(connPool.Close)
	provider := newProvider(t, connPool)
	_, err := provider.DownTo(ctx, beforeNormalizeEmails)
	testhelpers.Ok(t, err, "failed to migrate down")

	var ids []any
	for _, email := range []string{"jane@example.com", "Sam@example.com", "Jane@Example.com", "Alone@example.com", "sam@example.com\t", " jane@example.com", " ", "\t\v"} {
		var id int
		err = connPool.QueryRow(ctx, insertAccount, email).Scan(&id)
		testhelpers.Ok(t, err, "failed to insert account")
		ids = append(ids, id)
	}
	_, err = connPool.Exec(ctx, `
		WITH owner AS (INSERT INTO profiles (first_name, last_name) VALUES ('Olive', 'Test') RETURNING id_profile),
		party AS (INSERT INTO parties (name, id_owner) SELECT 'Party', id_profile FROM owner RETURNING id_party)
		INSERT INTO invitations (id_party, email) SELECT id_party, 'Invited@Example.com' FROM party`)
	testhelpers.Ok(t, err, "failed to insert invitation")

	const rows = "SELECT row_to_json(a)::text FROM accounts a UNION ALL SELECT row_to_json(i)::text FROM invitations i ORDER BY 1"
	rowsBefore, objectsBefore := queryStrings(ctx, t, connPool, rows), schemaObjects(ctx, t, connPool, schema)

	_, err = provider.Up(ctx)
	var pgErr *pgconn.PgError
	testhelpers.Assert(t, errors.As(err, &pgErr), "expected a database error, got %v", err)
	wantIDs := fmt.Sprintf(": %d, %d, %d; %d, %d; %d, %d", ids[0], ids[2], ids[5], ids[1], ids[4], ids[6], ids[7])
	testhelpers.Assert(t, strings.HasSuffix(pgErr.Message, wantIDs), "expected the message to end in %q, got %q", wantIDs, pgErr.Message)
	// This covers the fields that are not part of the error's text, such as the detail.
	logged := strings.ToLower(fmt.Sprintf("%v %+v", err, *pgErr))
	testhelpers.Assert(t, !strings.Contains(logged, "example.com"), "expected no addresses in %s", logged)

	testhelpers.Equals(t, rowsBefore, queryStrings(ctx, t, connPool, rows))
	assertSameObjects(t, objectsBefore, schemaObjects(ctx, t, connPool, schema), "after the failed migration")
	version, err := provider.GetDBVersion(ctx)
	testhelpers.Ok(t, err, "failed to get version")
	testhelpers.Equals(t, int64(beforeNormalizeEmails), version)

	// Once the conflicts are resolved, migrating again works.
	_, err = connPool.Exec(ctx, "DELETE FROM accounts WHERE id_account IN ($1, $2, $3, $4)", ids[2], ids[5], ids[1], ids[6])
	testhelpers.Ok(t, err, "failed to delete accounts")
	_, err = provider.Up(ctx)
	testhelpers.Ok(t, err, "failed to migrate up")
	testhelpers.Equals(t, []string{"", "alone@example.com", "jane@example.com", "sam@example.com"},
		queryStrings(ctx, t, connPool, `SELECT email FROM accounts ORDER BY email COLLATE "C"`))
}

func TestMigrations_EnforceNormalizedInvitationEmails(t *testing.T) {
	t.Parallel()

	// beforeEnforceInvitationEmails is the version before the one that adds the constraint.
	const beforeEnforceInvitationEmails = 20261228060000

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "migrations_normalize_invitation_emails")
	provider := newProvider(t, connPool)
	_, err := provider.DownTo(ctx, beforeEnforceInvitationEmails)
	testhelpers.Ok(t, err, "failed to migrate down")

	var idParty int
	err = connPool.QueryRow(ctx, "INSERT INTO parties (name) VALUES ('Party') RETURNING id_party").Scan(&idParty)
	testhelpers.Ok(t, err, "failed to insert party")

	// The first two become duplicates, which are allowed.
	emails := []string{
		"sam@example.com", " Sam@Example.com ", "\t\n\v\f\rTABS@example.com\r\f\v\n\t", "JOSÉ.İK@Example.com", "\u00a0Nbsp@example.com",
		" \t\v",
	}
	var normalized []string
	for _, email := range emails {
		normalized = append(normalized, identityaccess.NormalizeEmail(email))
		testhelpers.InsertInvitation(ctx, t, connPool, idParty, nil, email)
	}

	_, err = provider.Up(ctx)
	testhelpers.Ok(t, err, "failed to migrate up")
	const invitationEmails = "SELECT email FROM invitations ORDER BY id_invitation"
	testhelpers.Equals(t, normalized, queryStrings(ctx, t, connPool, invitationEmails))

	for _, email := range []string{"Sam@example.com", "sam@example.com ", "\vnew@example.com"} {
		_, err = connPool.Exec(ctx, "INSERT INTO invitations (id_party, email) VALUES ($1, $2)", idParty, email)
		var pgErr *pgconn.PgError
		testhelpers.Assert(t, errors.As(err, &pgErr), "expected a database error for %q, got %v", email, err)
		testhelpers.Equals(t, "invitations_email_normalized", pgErr.ConstraintName)
	}

	// Going down allows other spellings again, but does not bring back the original ones.
	_, err = provider.DownTo(ctx, beforeEnforceInvitationEmails)
	testhelpers.Ok(t, err, "failed to migrate down again")
	testhelpers.InsertInvitation(ctx, t, connPool, idParty, nil, "Sam@example.com")
	testhelpers.Equals(t, append(normalized, "Sam@example.com"), queryStrings(ctx, t, connPool, invitationEmails))
}

func TestMigrations_GoingDownFitsMoviesIntoLengthLimits(t *testing.T) {
	t.Parallel()

	// beforeRemoveMovieLengthLimits is the version before the one that removes the limits.
	const beforeRemoveMovieLengthLimits = 20261227160000

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "migrations_movie_length_limits")
	t.Cleanup(connPool.Close)
	provider := newProvider(t, connPool)

	// The limits count characters, not bytes.
	atLimit, trailerAtLimit := strings.Repeat("é", 100), strings.Repeat("é", 255)
	_, err := connPool.Exec(ctx, `
		INSERT INTO movies (title, poster_url, trailer_url, tmdb_id, overview, tagline)
		VALUES ($1, $1, $2, 1, '', ''), ($1 || 'x', $1 || 'x', $2 || 'x', 2, '', '')`, atLimit, trailerAtLimit)
	testhelpers.Ok(t, err, "failed to insert movies")

	// Without the cast the result type changes with the columns, which the statements cached by pgx do not survive.
	const movieText = "SELECT unnest(ARRAY[title, poster_url, trailer_url]::text[]) FROM movies ORDER BY id_movie"
	want := []string{
		atLimit, atLimit, trailerAtLimit,
		atLimit, "https://placehold.co/270x400?text=No+Poster+Available", "",
	}

	_, err = provider.DownTo(ctx, beforeRemoveMovieLengthLimits)
	testhelpers.Ok(t, err, "failed to migrate down")
	testhelpers.Equals(t, want, queryStrings(ctx, t, connPool, movieText))

	_, err = connPool.Exec(ctx, "UPDATE movies SET title = title || 'x'")
	var pgErr *pgconn.PgError
	testhelpers.Assert(t, errors.As(err, &pgErr) && pgErr.Code == "22001", "expected the limit to be back, got %v", err)

	_, err = provider.Up(ctx)
	testhelpers.Ok(t, err, "failed to migrate up again")
	testhelpers.Equals(t, want, queryStrings(ctx, t, connPool, movieText))
}

func TestMigrations_ClearMissingReleaseDates(t *testing.T) {
	t.Parallel()

	// beforeClearMissingReleaseDates is the version before the one that clears them.
	const beforeClearMissingReleaseDates = 20261227170000

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "migrations_missing_release_dates")
	t.Cleanup(connPool.Close)
	provider := newProvider(t, connPool)
	_, err := provider.DownTo(ctx, beforeClearMissingReleaseDates)
	testhelpers.Ok(t, err, "failed to migrate down")

	// The first movie has Go's zero time, which is how a missing date was saved.
	_, err = connPool.Exec(ctx, `
		INSERT INTO movies (title, poster_url, tmdb_id, overview, tagline, release_date)
		VALUES ('Missing', '', 1, '', '', $1), ('Known', '', 2, '', '', '1999-03-31'), ('Null', '', 3, '', '', NULL)`, time.Time{})
	testhelpers.Ok(t, err, "failed to insert movies")

	const releaseDates = "SELECT coalesce(release_date::text, 'null') FROM movies ORDER BY id_movie"
	testhelpers.Equals(t, []string{"0001-01-01 00:00:00", "1999-03-31 00:00:00", "null"}, queryStrings(ctx, t, connPool, releaseDates))

	want := []string{"null", "1999-03-31 00:00:00", "null"}
	_, err = provider.Up(ctx)
	testhelpers.Ok(t, err, "failed to migrate up")
	testhelpers.Equals(t, want, queryStrings(ctx, t, connPool, releaseDates))

	_, err = provider.DownTo(ctx, beforeClearMissingReleaseDates)
	testhelpers.Ok(t, err, "failed to migrate down again")
	testhelpers.Equals(t, want, queryStrings(ctx, t, connPool, releaseDates))
}

func TestMigrations_MergeMoviesWithSameTMDBID(t *testing.T) {
	t.Parallel()

	const (
		schema = "migrations_merge_movies"
		// beforeUniqueTMDBID is the version before the one that merges movies and adds the constraint.
		beforeUniqueTMDBID = 20261227180000
	)

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, schema)
	provider := newProvider(t, connPool)

	// The migration has to handle every table that refers to movies.
	testhelpers.Equals(t, []string{"party_movies.fk_party_movies_movies"}, queryStrings(ctx, t, connPool, `
		SELECT relname || '.' || conname FROM pg_constraint JOIN pg_class ON pg_class.oid = conrelid
		WHERE contype = 'f' AND confrelid = 'movies'::regclass`))

	_, err := provider.DownTo(ctx, beforeUniqueTMDBID)
	testhelpers.Ok(t, err, "failed to migrate down")

	const insertMovie = "INSERT INTO movies (title, poster_url, tmdb_id, overview, tagline) VALUES ($1, '', $2, '', '')"
	for _, movie := range []struct {
		title  string
		tmdbID int
	}{{"heat 1", 949}, {"alien", 348}, {"heat 2", 949}, {"heat 3", 949}} {
		_, err := connPool.Exec(ctx, insertMovie, movie.title, movie.tmdbID)
		testhelpers.Ok(t, err, "failed to insert movie")
	}

	// Each party is named after what should be left of its copies. The last rows belong to no party.
	for _, row := range []struct{ party, movie, status, watchDate string }{
		{"only removed copy", "heat 3", "unwatched", ""},
		{"selected beats unwatched", "heat 1", "unwatched", ""},
		{"selected beats unwatched", "heat 2", "selected", ""},
		{"three copies", "heat 1", "selected", ""},
		{"three copies", "heat 2", "watched", ""},
		{"three copies", "heat 3", "watched", "2026-03-05"},
		{"three copies", "alien", "selected", ""},
		{"untouched", "alien", "watched", "2026-03-01"},
		{"", "heat 1", "unwatched", ""},
		{"", "heat 2", "unwatched", ""},
		{"", "heat 3", "unwatched", ""},
	} {
		_, err := connPool.Exec(ctx, "INSERT INTO parties (name) SELECT $1::text WHERE $1 <> '' AND NOT EXISTS (SELECT 1 FROM parties WHERE name = $1)", row.party)
		testhelpers.Ok(t, err, "failed to insert party")
		_, err = connPool.Exec(ctx, `
			INSERT INTO party_movies (id_party, id_movie, watch_status, watch_date)
			SELECT (SELECT id_party FROM parties WHERE name = $1), id_movie, $3::text::watch_status, nullif($4, '')::date
			FROM movies WHERE title = $2`, row.party, row.movie, row.status, row.watchDate)
		testhelpers.Ok(t, err, "failed to add movie to party")
	}

	_, err = provider.Up(ctx)
	testhelpers.Ok(t, err, "failed to migrate up")

	const movies = "SELECT title FROM movies ORDER BY id_movie"
	testhelpers.Equals(t, []string{"heat 1", "alien"}, queryStrings(ctx, t, connPool, movies))
	testhelpers.Equals(t, []string{
		"none: heat 1 unwatched",
		"none: heat 1 unwatched",
		"none: heat 1 unwatched",
		"only removed copy: heat 1 unwatched",
		"selected beats unwatched: heat 1 selected",
		"three copies: alien selected",
		"three copies: heat 1 watched 2026-03-05",
		"untouched: alien watched 2026-03-01",
	}, queryStrings(ctx, t, connPool, `
		SELECT concat_ws(' ', coalesce(name, 'none') || ':', title, watch_status, to_char(watch_date, 'YYYY-MM-DD')) COLLATE "C" AS row
		FROM party_movies JOIN movies USING (id_movie) LEFT JOIN parties USING (id_party) ORDER BY row`))

	_, err = connPool.Exec(ctx, insertMovie, "heat 4", 949)
	var pgErr *pgconn.PgError
	testhelpers.Assert(t, errors.As(err, &pgErr) && pgErr.ConstraintName == "unique_movies_tmdb_id", "expected a unique violation, got %v", err)

	_, err = provider.DownTo(ctx, beforeUniqueTMDBID)
	testhelpers.Ok(t, err, "failed to migrate down again")
	_, err = connPool.Exec(ctx, insertMovie, "heat 5", 949)
	testhelpers.Ok(t, err, "failed to insert a duplicate after migrating down")
	testhelpers.Equals(t, []string{"heat 1", "alien", "heat 5"}, queryStrings(ctx, t, connPool, movies))
}

func TestMigrations_TimeDefaultsDoNotDependOnSessionTimeZone(t *testing.T) {
	t.Parallel()

	const schema = "migrations_time_defaults"

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, schema)
	conn, err := connPool.Acquire(ctx)
	testhelpers.Ok(t, err, "failed to acquire a connection")
	defer conn.Release()
	_, err = conn.Exec(ctx, "SET TIME ZONE 'America/New_York'")
	testhelpers.Ok(t, err, "failed to set the time zone")

	rows, err := conn.Query(ctx, `
		SELECT relname || '.' || attname, pg_get_expr(adbin, adrelid)
		FROM pg_attrdef
		JOIN pg_class ON pg_class.oid = adrelid
		JOIN pg_attribute ON attrelid = adrelid AND attnum = adnum
		WHERE relnamespace = to_regnamespace($1) AND atttypid = 'timestamptz'::regtype
		ORDER BY 1`, schema)
	testhelpers.Ok(t, err, "failed to query defaults")
	type columnDefault struct{ Column, Expression string }
	defaults, err := pgx.CollectRows(rows, pgx.RowToStructByPos[columnDefault])
	testhelpers.Ok(t, err, "failed to read defaults")
	testhelpers.Assert(t, len(defaults) > 0, "expected columns with a default time")

	for _, d := range defaults {
		// The cast is the one that Postgres applies when it stores the default in the column.
		var offset float64
		err = conn.QueryRow(ctx, "SELECT extract(epoch FROM ("+d.Expression+")::timestamptz - clock_timestamp())::float8").Scan(&offset)
		testhelpers.Ok(t, err, "failed to evaluate the default of %s", d.Column)
		if math.Abs(offset) > 60 {
			t.Errorf("default of %s is %.0f seconds off: %s", d.Column, offset, d.Expression)
		}
	}
}

func TestMigrations_GoingDownGivesPartiesUniqueShortIDs(t *testing.T) {
	t.Parallel()

	const (
		// beforeDropShortID is the version before the one that drops parties.short_id.
		beforeDropShortID = 20261229033240
		// The old default of 7 hex digits would almost certainly repeat itself among this many parties.
		partyCount = 100_000
	)

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "migrations_party_short_ids")
	provider := newProvider(t, connPool)

	_, err := connPool.Exec(ctx, "INSERT INTO parties (name, invite_token) SELECT 'Party ' || i, 'token' || i FROM generate_series(1, $1::int) i", partyCount)
	testhelpers.Ok(t, err, "failed to insert parties")
	const otherColumns = "SELECT md5(string_agg((to_jsonb(p) - 'short_id')::text, ',' ORDER BY id_party)) FROM parties p"
	want := queryStrings(ctx, t, connPool, otherColumns)

	_, err = provider.DownTo(ctx, beforeDropShortID)
	testhelpers.Ok(t, err, "failed to migrate down")
	testhelpers.Equals(t, want, queryStrings(ctx, t, connPool, otherColumns))
	testhelpers.Equals(t, []string{fmt.Sprint(partyCount)}, queryStrings(ctx, t, connPool, "SELECT count(DISTINCT short_id)::text FROM parties"))

	// New parties get the old default again.
	testhelpers.Equals(t, []string{"7"}, queryStrings(ctx, t, connPool, "INSERT INTO parties (name) VALUES ('New') RETURNING length(short_id)::text"))
	_, err = connPool.Exec(ctx, "DELETE FROM parties WHERE name = 'New'")
	testhelpers.Ok(t, err, "failed to delete party")

	_, err = provider.Up(ctx)
	testhelpers.Ok(t, err, "failed to migrate up again")
	testhelpers.Equals(t, want, queryStrings(ctx, t, connPool, otherColumns))
}

func queryStrings(ctx context.Context, t *testing.T, connPool *pgxpool.Pool, query string) []string {
	t.Helper()

	rows, err := connPool.Query(ctx, query)
	testhelpers.Ok(t, err, "failed to query")
	values, err := pgx.CollectRows(rows, pgx.RowTo[string])
	testhelpers.Ok(t, err, "failed to read rows")
	return values
}

// assertPublicSchemaEmpty checks that every migration stays in the schema it runs in. Otherwise tests running in parallel
// would affect each other.
func assertPublicSchemaEmpty(ctx context.Context, t *testing.T, connPool *pgxpool.Pool) {
	t.Helper()

	objects := schemaObjects(ctx, t, connPool, "public")
	testhelpers.Assert(t, len(objects) == 0, "expected nothing in the public schema, got %v", objects)
}

func newProvider(t *testing.T, connPool *pgxpool.Pool) *goose.Provider {
	t.Helper()

	db := stdlib.OpenDBFromPool(connPool)
	t.Cleanup(func() { _ = db.Close() })

	migrationsFS, err := fs.Sub(migrations.MigrationsFS, "migrations")
	testhelpers.Ok(t, err, "failed to open migrations")

	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrationsFS)
	testhelpers.Ok(t, err, "failed to create goose provider")

	return provider
}

// schemaObjects lists the columns, constraints, indexes, triggers, enums and functions in the schema with their
// definitions, and other relations and types by name. It leaves out goose's version table, and the order of columns,
// because a column that is dropped and added again always ends up last.
func schemaObjects(ctx context.Context, t *testing.T, connPool *pgxpool.Pool, schema string) []string {
	t.Helper()

	rows, err := connPool.Query(ctx, `
		SELECT object FROM (
			SELECT 'relation ' || relname AS object FROM pg_class WHERE relnamespace = to_regnamespace($1)
			UNION ALL
			SELECT 'type ' || typname FROM pg_type WHERE typnamespace = to_regnamespace($1)
			UNION ALL
			SELECT 'function ' || CASE WHEN prokind = 'a' THEN proname ELSE pg_get_functiondef(oid) END
			FROM pg_proc
			WHERE pronamespace = to_regnamespace($1)
			UNION ALL
			SELECT concat_ws(' ', 'column', relname || '.' || attname, format_type(atttypid, atttypmod),
				CASE WHEN attnotnull THEN 'NOT NULL' END,
				CASE attidentity WHEN 'a' THEN 'GENERATED ALWAYS AS IDENTITY' WHEN 'd' THEN 'GENERATED BY DEFAULT AS IDENTITY' END,
				CASE WHEN attgenerated = '' THEN 'DEFAULT ' ELSE 'GENERATED ALWAYS AS ' END || pg_get_expr(adbin, adrelid))
			FROM pg_attribute
			JOIN pg_class ON pg_class.oid = attrelid
			LEFT JOIN pg_attrdef ON adrelid = attrelid AND adnum = attnum
			WHERE relnamespace = to_regnamespace($1) AND relkind IN ('r', 'p') AND attnum > 0 AND NOT attisdropped
			UNION ALL
			-- Postgres 18 also lists NOT NULL here, which is already part of the columns.
			SELECT concat_ws(' ', 'constraint', relname || '.' || conname, pg_get_constraintdef(pg_constraint.oid))
			FROM pg_constraint
			JOIN pg_class ON pg_class.oid = conrelid
			WHERE relnamespace = to_regnamespace($1) AND contype <> 'n'
			UNION ALL
			SELECT 'index ' || pg_get_indexdef(indexrelid)
			FROM pg_index
			JOIN pg_class ON pg_class.oid = indexrelid
			WHERE relnamespace = to_regnamespace($1)
			UNION ALL
			SELECT 'trigger ' || pg_get_triggerdef(pg_trigger.oid)
			FROM pg_trigger
			JOIN pg_class ON pg_class.oid = tgrelid
			WHERE relnamespace = to_regnamespace($1) AND NOT tgisinternal
			UNION ALL
			SELECT concat_ws(' ', 'enum', typname, string_agg(enumlabel, ', ' ORDER BY enumsortorder))
			FROM pg_enum
			JOIN pg_type ON pg_type.oid = enumtypid
			WHERE typnamespace = to_regnamespace($1)
			GROUP BY typname
		) objects
		WHERE object NOT LIKE '%goose\_db\_version%'
		ORDER BY object`, schema)
	testhelpers.Ok(t, err, "failed to query schema objects")

	objects, err := pgx.CollectRows(rows, pgx.RowTo[string])
	testhelpers.Ok(t, err, "failed to read schema objects")

	return objects
}
