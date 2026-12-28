package store

import (
	"context"
	"fmt"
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

type invitationAssignFunc func(string, time.Time)

const getInvitationsForPartyQuery = `
  SELECT email, created_at
  FROM invitations
  WHERE id_party = $1`

func (i InvitationsRepository) GetInvitationsForParty(ctx context.Context, idParty int, assignFn invitationAssignFunc) error {
	rows, err := i.db.Query(ctx, getInvitationsForPartyQuery, idParty)
	if err != nil {
		return err
	}

	defer rows.Close()
	for rows.Next() {
		var (
			email     string
			invitedAt time.Time
		)
		err = rows.Scan(&email, &invitedAt)
		if err != nil {
			return err
		}

		assignFn(email, invitedAt)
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
  INSERT INTO invitations (id_party, email, id_profile)
  VALUES ($1, $2::text, (
    SELECT profiles.id_profile
    FROM profiles
    JOIN accounts ON accounts.id_account = profiles.id_account
    WHERE accounts.email = $2::text
  ))`

// CreateInvite invites the email to the party. The invitation belongs to the profile that has the email or, if there is
// none, to no profile until LinkInvitations assigns it. The email has to be normalized, which is how accounts store it.
func (i InvitationsRepository) CreateInvite(ctx context.Context, idParty int, email string) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "InvitationsRepository.CreateInvite")
	defer span.End()
	txn, err := i.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}

	defer txn.Rollback(ctx)

	err = lockInvitedEmail(ctx, txn, email)
	if err != nil {
		return err
	}

	_, err = txn.Exec(ctx, createInviteQuery, idParty, email)
	if err != nil {
		return fmt.Errorf("failed to insert invitation: %w", err)
	}

	err = txn.Commit(ctx)
	if err != nil {
		return fmt.Errorf("failed to commit invitation: %w", err)
	}
	return nil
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
