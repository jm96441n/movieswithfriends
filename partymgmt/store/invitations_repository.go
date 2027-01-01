package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/metrics"
)

// TODO: this should be in the party repository
type InvitationsRepository struct {
	db *pgxpool.Pool
}

func NewInvitationsRepository(db *pgxpool.Pool) InvitationsRepository {
	return InvitationsRepository{db: db}
}

type invitationAssignFunc func(id int, email string, invitedAt time.Time)

// notOfMemberCondition leaves out leftover invitations of members, including those that belong to no profile but have the
// email of a member.
const notOfMemberCondition = `
  NOT EXISTS (
    SELECT 1 FROM party_members
    WHERE party_members.id_party = invitations.id_party
    AND party_members.id_member = COALESCE(invitations.id_profile, (
      SELECT profiles.id_profile
      FROM profiles
      JOIN accounts ON accounts.id_account = profiles.id_account
      WHERE accounts.email = invitations.email
    ))
  )`

const getInvitationsForPartyQuery = `
  SELECT min(id_invitation), email, min(created_at) AS invited_at
  FROM invitations
  WHERE id_party = $1 AND ` + notOfMemberCondition + `
  GROUP BY email
  ORDER BY invited_at, email`

// GetInvitationsForParty passes each invited email to assignFn once, with the ID and the date of its first invitation. An
// email can have several invitations, see CreateInvite. RevokeInvitation takes the ID and revokes all of them. Leftover
// invitations of members are left out.
func (i InvitationsRepository) GetInvitationsForParty(ctx context.Context, idParty int, assignFn invitationAssignFunc) error {
	rows, err := i.db.Query(ctx, getInvitationsForPartyQuery, idParty)
	if err != nil {
		return err
	}

	defer rows.Close()
	for rows.Next() {
		var (
			id        int
			email     string
			invitedAt time.Time
		)
		err = rows.Scan(&id, &email, &invitedAt)
		if err != nil {
			return err
		}

		assignFn(id, email, invitedAt)
	}

	if err := rows.Err(); err != nil {
		return err
	}

	return nil
}

// invitedEmailLockClass is the first key of the advisory locks on invited emails. It keeps them apart from other advisory
// locks with two keys. Those with a single key, like goose's, never conflict with them.
const invitedEmailLockClass = 1

const lockInvitedEmailQuery = `SELECT pg_advisory_xact_lock($1::int, hashtext($2::text))`

// lockInvitedEmail makes inviting the email and linking its invitations wait for each other until the transaction ends.
// Without it, an invitation could miss the account that is getting the email, while that account misses the invitation.
// It has to be a statement of its own in a read committed transaction, so that the next one sees what the previous holder
// of the lock committed. Emails with the same hash only wait for each other needlessly.
func lockInvitedEmail(ctx context.Context, txn pgx.Tx, email string) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "InvitationsRepository.lockInvitedEmail")
	defer span.End()
	_, err := txn.Exec(ctx, lockInvitedEmailQuery, invitedEmailLockClass, email)
	if err != nil {
		return fmt.Errorf("failed to lock the invited email: %w", err)
	}
	return nil
}

const createInviteQuery = `
  WITH invited AS (
    SELECT (
      SELECT profiles.id_profile
      FROM profiles
      JOIN accounts ON accounts.id_account = profiles.id_account
      WHERE accounts.email = $2::text
    ) AS id_profile
  ), member AS (
    SELECT 1
    FROM party_members
    JOIN invited ON invited.id_profile = party_members.id_member
    WHERE party_members.id_party = $1
  ), created AS (
    INSERT INTO invitations (id_party, email, id_profile)
    SELECT $1, $2::text, invited.id_profile
    FROM invited
    WHERE NOT EXISTS (SELECT 1 FROM member)
    AND NOT EXISTS (
      SELECT 1 FROM invitations
      WHERE invitations.id_party = $1 AND invitations.email = $2::text
      AND invitations.id_profile IS NOT DISTINCT FROM invited.id_profile
    )
  )
  -- This does not see the row inserted above.
  SELECT
    EXISTS (SELECT 1 FROM member),
    EXISTS (SELECT 1 FROM invitations WHERE id_party = $1 AND email = $2::text)`

// CreateInvite invites the email to the party. The invitation belongs to the profile that has the email or, if there is
// none, to no profile until LinkInvitations assigns it. The email has to be normalized, which is how accounts store it.
//
// It reports whether the party had already invited the email. Then it only adds an invitation if the existing ones belong to
// others: a profile keeps its invitation when it changes its email, and whoever has the email now or gets it later needs
// their own. That is why the table has no unique constraint on the party and email. The lock keeps simultaneous invites from
// adding the same invitation twice. LinkInvitations can still give a profile a second one if it gets a former email back.
//
// If the email is that of a member, it returns ErrAlreadyMember and adds nothing. Somebody who joins at the same time can
// still end up with an invitation, so whatever lists invitations has to leave out those of members.
func (i InvitationsRepository) CreateInvite(ctx context.Context, idParty int, email string) (alreadyInvited bool, err error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "InvitationsRepository.CreateInvite")
	defer span.End()
	txn, err := i.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return false, fmt.Errorf("failed to begin transaction: %w", err)
	}

	defer txn.Rollback(ctx)

	err = lockInvitedEmail(ctx, txn, email)
	if err != nil {
		return false, err
	}

	var isMember bool
	err = txn.QueryRow(ctx, createInviteQuery, idParty, email).Scan(&isMember, &alreadyInvited)
	if err != nil {
		return false, fmt.Errorf("failed to insert invitation: %w", err)
	}
	if isMember {
		return false, ErrAlreadyMember
	}

	err = txn.Commit(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to commit invitation: %w", err)
	}
	return alreadyInvited, nil
}

const getInvitedEmailQuery = `SELECT email FROM invitations WHERE id_party = $1 AND id_invitation = $2`

// The rows are locked in the same order as in deleteInviteQuery.
const revokeInvitationsQuery = `
  DELETE FROM invitations
  WHERE id_invitation IN (
    SELECT id_invitation
    FROM invitations
    WHERE id_party = $1
    AND (email = $2 OR id_profile IN (SELECT id_profile FROM invitations WHERE id_party = $1 AND email = $2))
    AND ` + notOfMemberCondition + `
    ORDER BY id_invitation
    FOR UPDATE
  )
  RETURNING id_invitation`

// RevokeInvitation deletes the invitation and all others of the party to the same email, and returns the email. The people
// these belong to could still accept an invitation to another email of theirs, so it deletes those too.
//
// It returns ErrNoRecord and changes nothing if the invitation is not pending in the party, for example because it was
// accepted in the meantime. Accepting deletes the invitations before it adds the member, so one of the two waits for the
// other and then finds nothing. Revoking does not need the membership after that, so they cannot deadlock.
func (i InvitationsRepository) RevokeInvitation(ctx context.Context, idParty, idInvitation int) (email string, err error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "InvitationsRepository.RevokeInvitation")
	defer span.End()
	txn, err := i.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return "", fmt.Errorf("failed to begin transaction: %w", err)
	}

	defer txn.Rollback(ctx)

	err = txn.QueryRow(ctx, getInvitedEmailQuery, idParty, idInvitation).Scan(&email)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNoRecord
	}
	if err != nil {
		return "", fmt.Errorf("failed to get the invited email: %w", err)
	}

	// Otherwise somebody who is getting the email could keep an invitation to their former one.
	err = lockInvitedEmail(ctx, txn, email)
	if err != nil {
		return "", err
	}

	rows, err := txn.Query(ctx, revokeInvitationsQuery, idParty, email)
	if err != nil {
		return "", fmt.Errorf("failed to delete invitations: %w", err)
	}
	revoked, err := pgx.CollectRows(rows, pgx.RowTo[int])
	if err != nil {
		return "", fmt.Errorf("failed to delete invitations: %w", err)
	}
	if !slices.Contains(revoked, idInvitation) {
		return "", ErrNoRecord
	}

	err = txn.Commit(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to commit revoking the invitation: %w", err)
	}
	return email, nil
}

const linkInvitationsQuery = `
  UPDATE invitations
  SET id_profile = $1
  WHERE id_profile IS NULL AND email = $2
  AND NOT EXISTS (
    SELECT 1 FROM party_members
    WHERE party_members.id_party = invitations.id_party AND party_members.id_member = $1
  )`

// LinkInvitations assigns the invitations sent to the email before it had an account to the profile, except those for
// parties the profile is already in. Invitations store normalized emails, so the email has to be normalized too. It runs in
// the transaction that gives the profile the email, which has to be read committed.
func (i InvitationsRepository) LinkInvitations(ctx context.Context, txn pgx.Tx, idProfile int, email string) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "InvitationsRepository.LinkInvitations")
	defer span.End()
	err := lockInvitedEmail(ctx, txn, email)
	if err != nil {
		return err
	}

	_, err = txn.Exec(ctx, linkInvitationsQuery, idProfile, email)
	return err
}
