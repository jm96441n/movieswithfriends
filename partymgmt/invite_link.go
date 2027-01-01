package partymgmt

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
)

// ErrInviteLinkNotFound covers links that never existed, links that were reset and links that were turned off when a
// member was removed, so that callers cannot tell them apart.
var ErrInviteLinkNotFound = errors.New("invite link not found")

// Anyone with the token of an invite link can join the party, so tokens must not be logged or added to spans. The methods
// that return the token of a party do not check who is asking, see RequireOwner.

// GetInviteToken returns the token of the party's invite link, or an empty string when it has none.
func (s PartyService) GetInviteToken(ctx context.Context, idParty int) (string, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyService.GetInviteToken")
	defer span.End()

	token, err := s.db.GetInviteToken(ctx, idParty)
	return token, inviteTokenError("get", err)
}

// CreateInviteToken returns the token of the party's invite link, which it only creates when there is none.
func (s PartyService) CreateInviteToken(ctx context.Context, idParty int) (string, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyService.CreateInviteToken")
	defer span.End()

	token, err := s.db.CreateInviteToken(ctx, idParty, rand.Text())
	return token, inviteTokenError("create", err)
}

// ResetInviteToken replaces the party's invite link and returns the new token. The old link stops working.
func (s PartyService) ResetInviteToken(ctx context.Context, idParty int) (string, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyService.ResetInviteToken")
	defer span.End()

	token, err := s.db.ReplaceInviteToken(ctx, idParty, rand.Text())
	return token, inviteTokenError("reset", err)
}

func inviteTokenError(action string, err error) error {
	if errors.Is(err, store.ErrNoRecord) {
		return ErrPartyNotFound
	}
	if err != nil {
		return fmt.Errorf("failed to %s invite link: %w", action, err)
	}
	return nil
}

// GetPartyByInviteToken returns ErrInviteLinkNotFound when no party has the token.
func (s PartyService) GetPartyByInviteToken(ctx context.Context, token string) (Party, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyService.GetPartyByInviteToken")
	defer span.End()

	res, err := s.db.GetPartyByInviteToken(ctx, token)
	if errors.Is(err, store.ErrNoRecord) {
		return Party{}, ErrInviteLinkNotFound
	}
	if err != nil {
		return Party{}, fmt.Errorf("failed to get party by invite link: %w", err)
	}
	return Party{ID: res.ID, Name: res.Name, db: s.db}, nil
}

// JoinByInviteToken makes the watcher a member of the party with the token and removes their invitation to it, if any. It
// reports false when they already were a member, and returns ErrInviteLinkNotFound when no party has the token.
func (s PartyService) JoinByInviteToken(ctx context.Context, idWatcher int, token string) (Party, bool, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyService.JoinByInviteToken")
	defer span.End()

	var party Party
	joined := false
	err := s.db.RunInTransaction(ctx, func(ctx context.Context, db store.PartyRepository) error {
		res, err := db.LockPartyByInviteToken(ctx, token)
		if errors.Is(err, store.ErrNoRecord) {
			return ErrInviteLinkNotFound
		}
		if err != nil {
			return err
		}
		party = Party{ID: res.ID, Name: res.Name, db: s.db}

		_, err = db.DeleteInvite(ctx, idWatcher, party.ID)
		if err != nil {
			return err
		}

		err = db.CreatePartyMember(ctx, idWatcher, party.ID)
		if errors.Is(err, store.ErrMemberPartyCombinationNotUnique) {
			// Still commit, to remove a leftover invitation.
			return nil
		}
		joined = err == nil
		return err
	})
	if err != nil {
		return Party{}, false, fmt.Errorf("failed to join by invite link: %w", err)
	}
	return party, joined, nil
}
