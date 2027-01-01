package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jm96441n/movieswithfriends/metrics"
)

const getInviteTokenQuery = `SELECT coalesce(invite_token, '') FROM parties WHERE id_party = $1`

// GetInviteToken returns an empty token when the party has no invite link, and ErrNoRecord when it does not exist.
func (p PartyRepository) GetInviteToken(ctx context.Context, idParty int) (string, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.GetInviteToken")
	defer span.End()
	return p.queryInviteToken(ctx, getInviteTokenQuery, idParty)
}

const createInviteTokenQuery = `
  UPDATE parties
  SET invite_token = coalesce(invite_token, $2)
  WHERE id_party = $1
  RETURNING invite_token`

// CreateInviteToken gives the party the token unless it already has one. It returns the token that the party has now, or
// ErrNoRecord when the party does not exist.
func (p PartyRepository) CreateInviteToken(ctx context.Context, idParty int, token string) (string, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.CreateInviteToken")
	defer span.End()
	return p.queryInviteToken(ctx, createInviteTokenQuery, idParty, token)
}

const replaceInviteTokenQuery = `
  UPDATE parties
  SET invite_token = $2
  WHERE id_party = $1
  RETURNING invite_token`

// ReplaceInviteToken gives the party the token, so that the one it had stops working. It returns ErrNoRecord when the party
// does not exist.
func (p PartyRepository) ReplaceInviteToken(ctx context.Context, idParty int, token string) (string, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.ReplaceInviteToken")
	defer span.End()
	return p.queryInviteToken(ctx, replaceInviteTokenQuery, idParty, token)
}

func (p PartyRepository) queryInviteToken(ctx context.Context, query string, args ...any) (string, error) {
	var token string
	err := p.getQuerier(ctx).QueryRow(ctx, query, args...).Scan(&token)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNoRecord
	}
	return token, err
}

const getPartyByInviteTokenQuery = `SELECT id_party, name FROM parties WHERE invite_token = $1`

// GetPartyByInviteToken returns ErrNoRecord when no party has the token.
func (p PartyRepository) GetPartyByInviteToken(ctx context.Context, token string) (GetPartyResult, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.GetPartyByInviteToken")
	defer span.End()
	return p.queryPartyByInviteToken(ctx, getPartyByInviteTokenQuery, token)
}

// SHARE lets several people join at once, but not while the token is being replaced or turned off.
const lockPartyByInviteTokenQuery = getPartyByInviteTokenQuery + ` FOR SHARE`

// LockPartyByInviteToken is like GetPartyByInviteToken, but the party also keeps the token until the transaction ends. If
// the token is being replaced or turned off, it waits and then returns ErrNoRecord.
func (p PartyRepository) LockPartyByInviteToken(ctx context.Context, token string) (GetPartyResult, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyRepository.LockPartyByInviteToken")
	defer span.End()
	return p.queryPartyByInviteToken(ctx, lockPartyByInviteTokenQuery, token)
}

func (p PartyRepository) queryPartyByInviteToken(ctx context.Context, query, token string) (GetPartyResult, error) {
	var party GetPartyResult
	err := p.getQuerier(ctx).QueryRow(ctx, query, token).Scan(&party.ID, &party.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return GetPartyResult{}, ErrNoRecord
	}
	return party, err
}
