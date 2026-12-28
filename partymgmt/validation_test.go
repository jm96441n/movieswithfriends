package partymgmt_test

import (
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
)

// These services have no database, so a query would panic.

func TestPartyService_CreateParty_InvalidName(t *testing.T) {
	t.Parallel()

	svc := partymgmt.NewPartyService(slog.New(slog.DiscardHandler), store.NewPartyRepository(nil))
	tests := map[string]struct {
		name    string
		wantErr error
	}{
		"empty":           {"", partymgmt.ErrPartyNameRequired},
		"only whitespace": {" \t\n", partymgmt.ErrPartyNameRequired},
		"too long":        {strings.Repeat("é", partymgmt.MaxPartyNameLength+1), partymgmt.ErrPartyNameTooLong},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := svc.CreateParty(t.Context(), 1, tc.name)
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("expected %v, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestInvitationsService_CreateInvite_InvalidEmail(t *testing.T) {
	t.Parallel()

	svc := partymgmt.NewInvitationsService(store.NewInvitationsRepository(nil))
	tests := map[string]struct {
		email   string
		wantErr error
	}{
		"empty":           {"", identityaccess.ErrEmptyEmail},
		"only whitespace": {" \t\n", identityaccess.ErrEmptyEmail},
		"too long":        {strings.Repeat("a", identityaccess.MaxEmailLength+1), identityaccess.ErrEmailTooLong},
		"malformed":       {"jane", identityaccess.ErrEmailMalformed},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := svc.CreateInvite(t.Context(), 1, tc.email); !errors.Is(err, tc.wantErr) {
				t.Errorf("expected %v, got %v", tc.wantErr, err)
			}
		})
	}
}
