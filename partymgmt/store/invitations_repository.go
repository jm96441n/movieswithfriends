package store

import (
	"context"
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

const createInviteQuery = `
INSERT INTO invitations (id_party, email) VALUES ($1, $2)
`

func (i InvitationsRepository) CreateInviteWatcherDoesNotExist(ctx context.Context, idParty int, email string) error {
	_, err := i.db.Exec(ctx, createInviteQuery, idParty, email)
	return err
}

const createInviteForWatcherQuery = `  
INSERT INTO invitations (id_party, id_profile, email) VALUES ($1, $2, $3)
`

func (i InvitationsRepository) CreateInviteForWatcher(ctx context.Context, idParty, idWatcher int, email string) error {
	_, err := i.db.Exec(ctx, createInviteForWatcherQuery, idParty, idWatcher, email)
	return err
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
// the transaction that gives the profile the email.
func (i InvitationsRepository) LinkInvitations(ctx context.Context, txn pgx.Tx, idProfile int, email string) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "InvitationsRepository.LinkInvitations")
	defer span.End()
	_, err := txn.Exec(ctx, linkInvitationsQuery, idProfile, email)
	return err
}
