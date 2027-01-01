package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/metrics"
)

type PartyRepository struct {
	db *pgxpool.Pool
	tx pgx.Tx
}

func NewPartyRepository(db *pgxpool.Pool) PartyRepository {
	return PartyRepository{db: db}
}

func (p PartyRepository) RunInTransaction(ctx context.Context, fn func(context.Context, PartyRepository) error) error {
	txnRepo, err := p.withTransaction(ctx, nil)
	if err != nil {
		return err
	}

	defer txnRepo.rollback(ctx)

	err = fn(ctx, txnRepo)
	if err != nil {
		return err
	}

	return txnRepo.commit(ctx)
}

func (p PartyRepository) withTransaction(ctx context.Context, tx pgx.Tx) (PartyRepository, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.WithTransaction")
	defer span.End()

	var err error
	if tx == nil {
		tx, err = p.db.Begin(ctx)
		if err != nil {
			return p, err
		}
	}

	p.tx = tx
	return p, nil
}

func (p PartyRepository) commit(ctx context.Context) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.Commit")
	defer span.End()
	if p.tx == nil {
		return nil
	}
	err := p.tx.Commit(ctx)
	if err != nil {
		return err
	}
	return nil
}

func (p PartyRepository) rollback(ctx context.Context) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.Rollback")
	defer span.End()
	if p.tx == nil {
		return nil
	}
	err := p.tx.Rollback(ctx)
	if err != nil {
		return err
	}
	return nil
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

func (p PartyRepository) getQuerier(ctx context.Context) querier {
	_, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.getQuerier")
	defer span.End()
	if p.tx != nil {
		return p.tx
	}
	return p.db
}

const getPartyByIDQuery = `select id_party, name from parties where id_party = $1`

type GetPartyResult struct {
	ID   int
	Name string
}

// LogValue implements slog.LogValuer so that logging the result never exposes the name of the party.
func (g GetPartyResult) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("partyID", g.ID))
}

func (p PartyRepository) GetPartyByID(ctx context.Context, id int) (GetPartyResult, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.GetPartyByID")
	defer span.End()
	res := GetPartyResult{}
	err := p.db.QueryRow(ctx, getPartyByIDQuery, id).Scan(&res.ID, &res.Name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return GetPartyResult{}, ErrNoRecord
		}
		return GetPartyResult{}, err
	}
	return res, nil
}

const getPartyByIDWithStatsQuery = `
select
    parties.id_party,
    parties.name,
    parties.id_owner,
    count(distinct party_members.id_member) as member_count,
    count(distinct party_movies.id_movie) as movie_count,
	  count(distinct case when party_movies.watch_status = 'watched' then party_movies.id_movie end) as watched_count
  from parties
  join party_members on party_members.id_party = parties.id_party
  left join party_movies on party_movies.id_party = parties.id_party
  where parties.id_party = $1
  group by parties.id_party;
`

type getAssignFn func(id int, name string, idOwner int, memberCount, movieCount, watchedCount int)

func (p PartyRepository) GetPartyByIDWithStats(ctx context.Context, partyID int, assignFn getAssignFn) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.GetPartyByIDWithStats")
	defer span.End()

	var (
		id           int
		name         string
		memberCount  int
		movieCount   int
		watchedCount int
		idOwner      int
	)

	err := p.db.QueryRow(ctx, getPartyByIDWithStatsQuery, partyID).
		Scan(
			&id,
			&name,
			&idOwner,
			&memberCount,
			&movieCount,
			&watchedCount,
		)
	if err != nil {
		return err
	}

	assignFn(id, name, idOwner, memberCount, movieCount, watchedCount)
	return nil
}

const (
	createPartyQuery = `INSERT INTO parties (name, id_owner) VALUES ($1, $2) returning id_party;`
)

func (p PartyRepository) CreateParty(ctx context.Context, idWatcher int, name string) (int, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.CreateParty")
	defer span.End()
	txn, err := p.db.Begin(ctx)
	if err != nil {
		return 0, err
	}

	defer txn.Rollback(ctx)

	var id int

	err = txn.QueryRow(ctx, createPartyQuery, name, idWatcher).Scan(&id)
	if err != nil {
		return 0, err
	}

	_, err = txn.Exec(ctx, createPartyMemberQuery, idWatcher, id)
	if err != nil {
		return 0, err
	}

	err = txn.Commit(ctx)
	if err != nil {
		return 0, err
	}
	return id, nil
}

const renamePartyQuery = `UPDATE parties SET name = $2, updated_at = now() WHERE id_party = $1`

// RenameParty returns ErrNoRecord when the party does not exist.
func (p PartyRepository) RenameParty(ctx context.Context, idParty int, name string) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.RenameParty")
	defer span.End()
	tag, err := p.getQuerier(ctx).Exec(ctx, renamePartyQuery, idParty, name)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNoRecord
	}
	return nil
}

// MarkPartyMovieAsWatched returns ErrNoRecord when the movie is not in the party.
func (p PartyRepository) MarkPartyMovieAsWatched(ctx context.Context, idParty, idMovie int) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.MarkPartyMovieAsWatched")
	defer span.End()
	curTime := time.Now().UTC()
	return p.RunInTransaction(ctx, func(ctx context.Context, tx PartyRepository) error {
		// Otherwise a concurrent pick could select the movie again after it was watched.
		err := tx.lockParty(ctx, idParty)
		if err != nil {
			return err
		}
		return tx.updatePartyMovieStatus(ctx, idParty, idMovie, WatchStatusWatched, &curTime)
	})
}

// NO KEY still allows movies and members to be added in the meantime.
const lockPartyQuery = `SELECT 1 FROM parties WHERE id_party = $1 FOR NO KEY UPDATE`

// lockParty makes other transactions that change the watch status of the party's movies, or that remove a member, wait
// until this one is done.
// It has to be a statement of its own, so that the next one sees what the previous holder of the lock committed.
func (p PartyRepository) lockParty(ctx context.Context, idParty int) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.lockParty")
	defer span.End()
	tag, err := p.getQuerier(ctx).Exec(ctx, lockPartyQuery, idParty)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNoRecord
	}
	return nil
}

// The member is picked first, so that adding many movies does not improve anyone's chances. The selected movie is only
// a candidate when nothing else is left. Movies without a member are not shown on the party page, so they are skipped.
const selectMovieForPartyQuery = `
WITH open_movies AS (
  SELECT id_movie, id_added_by, watch_status
  FROM party_movies
  WHERE id_party = $1
  AND watch_status <> 'watched'
  AND id_added_by IS NOT NULL
), candidates AS (
  SELECT id_movie, id_added_by
  FROM open_movies
  WHERE watch_status = 'unwatched'
  OR NOT EXISTS (SELECT 1 FROM open_movies WHERE watch_status = 'unwatched')
), picked_member AS (
  SELECT id_added_by
  FROM (SELECT DISTINCT id_added_by FROM candidates) members
  ORDER BY random()
  LIMIT 1
), picked_movie AS (
  SELECT id_movie
  FROM candidates
  WHERE id_added_by = (SELECT id_added_by FROM picked_member)
  ORDER BY random()
  LIMIT 1
)
UPDATE party_movies
SET watch_status = (CASE WHEN party_movies.id_movie = picked_movie.id_movie THEN 'selected' ELSE 'unwatched' END)::watch_status
FROM picked_movie
WHERE party_movies.id_party = $1
AND (party_movies.id_movie = picked_movie.id_movie OR party_movies.watch_status = 'selected');
`

// SelectMovieForParty replaces the selected movie of the party with a random unwatched one. It returns ErrNoMovieToPick
// and changes nothing when the party has no unwatched or selected movie that can be picked.
func (p PartyRepository) SelectMovieForParty(ctx context.Context, idParty int) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.SelectMovieForParty")
	defer span.End()
	return p.RunInTransaction(ctx, func(ctx context.Context, tx PartyRepository) error {
		err := tx.lockParty(ctx, idParty)
		if err != nil {
			return err
		}
		tag, err := tx.getQuerier(ctx).Exec(ctx, selectMovieForPartyQuery, idParty)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNoMovieToPick
		}
		return nil
	})
}

const updateWatchStatusQuery = `
  update party_movies
  set watch_status = $1, watch_date = $4
  where id_party = $2 and id_movie = $3
`

func (p PartyRepository) updatePartyMovieStatus(ctx context.Context, idParty, idMovie int, status WatchStatusEnum, watchDate *time.Time) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.updatePartyMovieStatus")
	defer span.End()
	tag, err := p.getQuerier(ctx).Exec(ctx, updateWatchStatusQuery, status, idParty, idMovie, watchDate)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNoRecord
	}
	return nil
}

// A unique violation would abort the surrounding transaction, so existing members are skipped instead.
const createPartyMemberQuery = `
  INSERT INTO party_members (id_member, id_party) VALUES ($1, $2)
  ON CONFLICT (id_party, id_member) DO NOTHING`

// CreatePartyMember adds the watcher to the party. It returns ErrMemberPartyCombinationNotUnique when they already
// are a member, which leaves a surrounding transaction usable.
func (p PartyRepository) CreatePartyMember(ctx context.Context, idWatcher, idParty int) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.CreatePartyMember")
	defer span.End()

	tag, err := p.getQuerier(ctx).Exec(ctx, createPartyMemberQuery, idWatcher, idParty)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrMemberPartyCombinationNotUnique
	}
	return nil
}

// An invitation that belongs to no profile can still have the email of the member. The email is looked up here, so that it
// cannot get into logs, spans or errors. Without an account there is no email, and only the linked invitations match.
const deleteInvitationsOfMemberQuery = `
  DELETE FROM invitations
  WHERE id_party = $1
  AND (
    id_profile = $2
    OR (id_profile IS NULL AND email = (
      SELECT accounts.email
      FROM accounts
      JOIN profiles ON profiles.id_account = accounts.id_account
      WHERE profiles.id_profile = $2
    ))
  )`

const deletePartyMemberQuery = `
  DELETE FROM party_members
  USING profiles
  WHERE party_members.id_party = $1
  AND party_members.id_member = $2
  AND profiles.id_profile = party_members.id_member
  RETURNING profiles.first_name, profiles.last_name`

const deleteOpenMoviesOfMemberQuery = `
  DELETE FROM party_movies
  WHERE id_party = $1 AND id_added_by = $2 AND watch_status <> 'watched'`

const disableInviteLinkQuery = `
  UPDATE parties
  SET invite_token = NULL
  WHERE id_party = $1 AND invite_token IS NOT NULL`

// RemovedMember is the result of RemoveMember.
type RemovedMember struct {
	FirstName string
	LastName  string
	PartyName string
	// InviteLinkDisabled is false when the party had no invite link.
	InviteLinkDisabled bool
}

// LogValue implements slog.LogValuer so that logging the result never exposes the names of the person and the party.
func (r RemovedMember) LogValue() slog.Value {
	return slog.GroupValue(slog.Bool("inviteLinkDisabled", r.InviteLinkDisabled))
}

// RemoveMember removes the member from the party, with their invitations to it and the movies they added that are not
// watched, so that nothing of theirs shows up again later. Watched movies stay. If disableInviteLink is set, the invite
// link of the party stops working.
//
// It returns ErrMemberIsOwner for the owner, and ErrNoRecord when the party does not exist or the person is not a member.
// Then it changes nothing. In particular, the invite link stays on when the member is already gone: the request may come
// from an outdated page, and could turn off a newer link by accident.
//
// The order of the steps matters, and each has to be a statement of its own:
//   - The invitations go before the membership, as when an invitation is accepted, so that the two cannot deadlock.
//   - The movies go after the membership. Deleting the membership waits for a movie that is being added if that transaction
//     locks the membership, and the next statement then sees the movie. That needs read committed, and would not work in a
//     single query with CTEs, because all of its parts share one snapshot.
//   - The invite link goes last. Changing a column with a unique constraint takes the strongest lock on the party, which
//     conflicts with the locks of foreign key checks. Any earlier, it could deadlock with a movie that is being added.
func (p PartyRepository) RemoveMember(ctx context.Context, idParty, idMember int, disableInviteLink bool) (RemovedMember, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.RemoveMember")
	defer span.End()

	var removed RemovedMember
	err := p.RunInTransaction(ctx, func(ctx context.Context, tx PartyRepository) error {
		err := tx.lockParty(ctx, idParty)
		if err != nil {
			return fmt.Errorf("failed to lock party: %w", err)
		}

		// Nothing changes the owner of a party yet. Checking it after the lock stays right if something does.
		idOwner, partyName, err := tx.GetPartyOwnerAndName(ctx, idParty)
		if err != nil {
			return fmt.Errorf("failed to get owner of party: %w", err)
		}
		if idOwner == idMember {
			return ErrMemberIsOwner
		}
		removed.PartyName = partyName

		_, err = tx.getQuerier(ctx).Exec(ctx, deleteInvitationsOfMemberQuery, idParty, idMember)
		if err != nil {
			return fmt.Errorf("failed to delete invitations of member: %w", err)
		}

		err = tx.getQuerier(ctx).QueryRow(ctx, deletePartyMemberQuery, idParty, idMember).Scan(&removed.FirstName, &removed.LastName)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoRecord
		}
		if err != nil {
			return fmt.Errorf("failed to delete member: %w", err)
		}

		_, err = tx.getQuerier(ctx).Exec(ctx, deleteOpenMoviesOfMemberQuery, idParty, idMember)
		if err != nil {
			return fmt.Errorf("failed to delete movies of member: %w", err)
		}

		if !disableInviteLink {
			return nil
		}
		tag, err := tx.getQuerier(ctx).Exec(ctx, disableInviteLinkQuery, idParty)
		if err != nil {
			return fmt.Errorf("failed to disable invite link: %w", err)
		}
		removed.InviteLinkDisabled = tag.RowsAffected() > 0
		return nil
	})
	if err != nil {
		return RemovedMember{}, err
	}
	return removed, nil
}

const isPartyMemberQuery = `
  SELECT EXISTS (SELECT 1 FROM party_members WHERE id_member = $1 AND id_party = $2)`

// IsPartyMember reports whether the watcher is a member of the party.
func (p PartyRepository) IsPartyMember(ctx context.Context, idWatcher, idParty int) (bool, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.IsPartyMember")
	defer span.End()

	var isMember bool
	err := p.getQuerier(ctx).QueryRow(ctx, isPartyMemberQuery, idWatcher, idParty).Scan(&isMember)
	return isMember, err
}

// All unwatched movies, but at most 10 of each other status. The watched ones are in the order of the profile's watch
// history, and the others start with the one added last.
const getMoviesForPartyQuery = `
SELECT watch_status, jsonb_agg(
  jsonb_build_object(
        'id_movie', id_movie,
        'title', title,
        'poster_url', poster_url,
        'added_by', jsonb_build_object(
            'first_name', first_name,
            'last_name', last_name
        ),
        'watch_date', watch_date,
        'genres', genres,
        'runtime', runtime,
        'rating', rating,
        'release_date', release_date,
        'tagline', tagline,
        'trailer_url', trailer_url,
        'created_at', created_at
    ) ORDER BY rn
) as movies
FROM (
    SELECT *
    FROM (
        SELECT 
          movies.id_movie,
          movies.title,
          movies.poster_url,
          movies.genres,
          movies.runtime,
          movies.rating,
          to_char(movies.release_date, 'YYYY-MM-DD') as release_date,
          movies.tagline,
          movies.trailer_url,
          profiles.first_name,
          profiles.last_name,
          party_movies.watch_status,
          party_movies.watch_date,
          party_movies.created_at,
          ROW_NUMBER() OVER (
            PARTITION BY party_movies.watch_status
            ORDER BY
              CASE WHEN party_movies.watch_status = 'watched' THEN party_movies.watch_date END DESC NULLS LAST,
              CASE WHEN party_movies.watch_status <> 'watched' THEN party_movies.created_at END DESC,
              party_movies.id DESC
          ) as rn
        FROM movies
        INNER JOIN party_movies ON movies.id_movie = party_movies.id_movie
        JOIN profiles ON party_movies.id_added_by = profiles.id_profile
        WHERE party_movies.id_party = $1
    ) t
    WHERE rn <= 10 OR watch_status = 'unwatched'
) movie_data
GROUP BY watch_status;
`

// GetMoviesForParty passes the movies of each watch status to assignFn, as a JSON array in the order to show them.
func (p PartyRepository) GetMoviesForParty(ctx context.Context, idParty, offset int, assignFn func(WatchStatusEnum, []byte) error) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.GetMoviesForParty")
	defer span.End()
	rows, err := p.db.Query(ctx, getMoviesForPartyQuery, idParty)
	if err != nil {
		return err
	}

	defer rows.Close()
	for rows.Next() {
		var (
			status    WatchStatusEnum
			movieJSON []byte
		)
		err := rows.Scan(&status, &movieJSON)
		if err != nil {
			return fmt.Errorf("failed to scan movies of party: %w", err)
		}

		err = assignFn(status, movieJSON)
		if err != nil {
			return err
		}

	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("failed to read movies of party: %w", err)
	}

	return nil
}

// KEY SHARE conflicts with deleting the membership, but not with other transactions that lock it in the same way. The order
// only makes it predictable which removal is waited for first.
const lockMembershipsQuery = `
  SELECT 1
  FROM party_members
  WHERE id_member = $1 AND id_party = ANY($2::int[])
  ORDER BY id_party
  FOR KEY SHARE`

// LockMemberships keeps the watcher from being removed from the parties until the transaction ends, and returns how many
// of the parties they are a member of. If they are being removed from one, it waits and then does not count that party.
func (p PartyRepository) LockMemberships(ctx context.Context, idWatcher int, idParties []int) (int, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.LockMemberships")
	defer span.End()
	tag, err := p.getQuerier(ctx).Exec(ctx, lockMembershipsQuery, idWatcher, idParties)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// The parties are sorted so that overlapping requests wait for each other instead of deadlocking.
const addMovieToPartiesQuery = `
  INSERT INTO party_movies (id_party, id_movie, id_added_by)
  SELECT id_party, $2, $3
  FROM unnest($1::int[]) AS id_party
  ORDER BY id_party
  ON CONFLICT ON CONSTRAINT unique_movie_per_party DO NOTHING`

// AddMovieToParties adds the movie to all of the parties or, when it fails, to none. Parties that already have the movie
// are left as they are. It returns ErrNoRecord when the movie does not exist.
func (p PartyRepository) AddMovieToParties(ctx context.Context, idParties []int, idMovie, idAddedBy int) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.AddMovieToParties")
	defer span.End()
	_, err := p.getQuerier(ctx).Exec(ctx, addMovieToPartiesQuery, idParties, idMovie, idAddedBy)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgForeignKeyViolationCode && pgErr.ConstraintName == "fk_party_movies_movies" {
		return ErrNoRecord
	}
	return err
}

const getPartiesByMembersQuery = `
select 
    pm.id_member,
    pm.created_at,
    p.first_name,
    p.last_name,
    p.id_profile
from party_members pm
join profiles p on p.id_profile = pm.id_member
where pm.id_party = $1
order by pm.created_at asc;
`

type getMembersAssignFn func(string, string, int, time.Time, int)

func (p PartyRepository) GetPartyMembers(ctx context.Context, idParty int, assignFn getMembersAssignFn) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.GetPartyMembers")
	defer span.End()

	rows, err := p.db.Query(ctx, getPartiesByMembersQuery, idParty)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			firstName string
			lastName  string
			id        int
			idProfile int
			joinDate  time.Time
		)
		err = rows.Scan(&id, &joinDate, &firstName, &lastName, &idProfile)
		if err != nil {
			return err
		}
		assignFn(firstName, lastName, id, joinDate, idProfile)
	}

	return rows.Err()
}

// There is no event log, so the activity is derived from the dates on the members and movies of the party.
// Who marked a movie as watched is not recorded.
const getRecentActivityQuery = `
  SELECT kind, occurred_at, first_name, last_name, id_movie, title
  FROM (
    SELECT
      CASE WHEN party_members.id_member = parties.id_owner THEN 'created' ELSE 'joined' END AS kind,
      party_members.created_at AS occurred_at,
      profiles.first_name,
      profiles.last_name,
      0 AS id_movie,
      '' AS title
    FROM party_members
    JOIN parties ON parties.id_party = party_members.id_party
    JOIN profiles ON profiles.id_profile = party_members.id_member
    WHERE party_members.id_party = $1

    UNION ALL

    SELECT 'added', party_movies.created_at, profiles.first_name, profiles.last_name, movies.id_movie, movies.title
    FROM party_movies
    JOIN movies ON movies.id_movie = party_movies.id_movie
    JOIN profiles ON profiles.id_profile = party_movies.id_added_by
    WHERE party_movies.id_party = $1

    UNION ALL

    SELECT 'watched', party_movies.watch_date, '', '', movies.id_movie, movies.title
    FROM party_movies
    JOIN movies ON movies.id_movie = party_movies.id_movie
    WHERE party_movies.id_party = $1
    AND party_movies.watch_status = 'watched'
    AND party_movies.watch_date IS NOT NULL
  ) activity
  ORDER BY occurred_at DESC
  LIMIT $2`

type activityAssignFn func(kind ActivityKind, occurredAt time.Time, firstName, lastName string, idMovie int, title string)

// GetRecentActivity passes the latest events of a party to assignFn, newest first.
func (p PartyRepository) GetRecentActivity(ctx context.Context, idParty, limit int, assignFn activityAssignFn) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.GetRecentActivity")
	defer span.End()

	rows, err := p.db.Query(ctx, getRecentActivityQuery, idParty, limit)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			kind                       ActivityKind
			occurredAt                 time.Time
			firstName, lastName, title string
			idMovie                    int
		)
		err = rows.Scan(&kind, &occurredAt, &firstName, &lastName, &idMovie, &title)
		if err != nil {
			return err
		}
		assignFn(kind, occurredAt, firstName, lastName, idMovie, title)
	}

	return rows.Err()
}

const getPartyOwnerAndNameQuery = `
  SELECT id_owner, name
  FROM parties
  WHERE id_party = $1`

func (p PartyRepository) GetPartyOwnerAndName(ctx context.Context, idParty int) (idOwner int, name string, err error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.GetPartyOwnerAndName")
	defer span.End()
	err = p.getQuerier(ctx).QueryRow(ctx, getPartyOwnerAndNameQuery, idParty).Scan(&idOwner, &name)
	return idOwner, name, err
}

// The rows are locked in the order of their IDs, as in revokeInvitationsQuery, so that the two cannot deadlock if the
// watcher has several invitations to the same email.
const deleteInviteQuery = `
  DELETE FROM invitations
  WHERE id_invitation IN (
    SELECT id_invitation
    FROM invitations
    WHERE id_profile = $1 AND id_party = $2
    ORDER BY id_invitation
    FOR UPDATE
  )`

// DeleteInvite deletes the watcher's invitation to the party and reports whether there was one.
func (p PartyRepository) DeleteInvite(ctx context.Context, idWatcher, idParty int) (bool, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.DeleteInvite")
	defer span.End()
	tag, err := p.getQuerier(ctx).Exec(ctx, deleteInviteQuery, idWatcher, idParty)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}
