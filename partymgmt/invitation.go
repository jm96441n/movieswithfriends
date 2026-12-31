package partymgmt

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
)

type InvitationsService struct {
	db store.InvitationsRepository
}

func NewInvitationsService(db store.InvitationsRepository) InvitationsService {
	return InvitationsService{db: db}
}

type Invite struct {
	Email      string
	InviteDate time.Time
}

// LogValue implements slog.LogValuer so that logging the invite never exposes the email. That does not cover a slice of
// invites or a struct that holds one, because slog does not call LogValue on elements and fields.
func (i Invite) LogValue() slog.Value {
	return slog.GroupValue(slog.Time("inviteDate", i.InviteDate))
}

func (i InvitationsService) GetInvitationsForParty(ctx context.Context, idParty int) ([]Invite, error) {
	var invites []Invite
	err := i.db.GetInvitationsForParty(ctx, idParty, func(email string, inviteDate time.Time) {
		invites = append(invites, Invite{
			Email:      email,
			InviteDate: inviteDate,
		})
	})
	if err != nil {
		return nil, err
	}

	return invites, nil
}

// CreateInvite invites the email to the party, whether or not it has an account, and reports whether the party had already
// invited it, which is not an error. It returns the errors of identityaccess.ValidateEmail for an email that no new account
// may use, because nobody could sign up to accept it, and ErrAlreadyMember for the email of a member. Only tell the owner of the
// party about the latter, because it reveals that the email belongs to a member.
func (i InvitationsService) CreateInvite(ctx context.Context, idParty int, email string) (alreadyInvited bool, err error) {
	email = identityaccess.NormalizeEmail(email)
	err = identityaccess.ValidateEmail(email)
	if err != nil {
		return false, err
	}

	alreadyInvited, err = i.db.CreateInvite(ctx, idParty, email)
	if errors.Is(err, store.ErrAlreadyMember) {
		return false, ErrAlreadyMember
	}
	return alreadyInvited, err
}
