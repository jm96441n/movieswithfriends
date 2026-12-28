package partymgmt

import (
	"context"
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

// CreateInvite invites the email to the party, whether or not it has an account. It returns the errors of
// identityaccess.ValidateEmail for an email that no new account may use, because nobody could sign up to accept it.
func (i InvitationsService) CreateInvite(ctx context.Context, idParty int, email string) error {
	email = identityaccess.NormalizeEmail(email)
	err := identityaccess.ValidateEmail(email)
	if err != nil {
		return err
	}

	return i.db.CreateInvite(ctx, idParty, email)
}
