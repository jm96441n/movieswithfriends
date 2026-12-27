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

func TestInvitationsService_CreateInvite_EmailTooLong(t *testing.T) {
	t.Parallel()

	svc := partymgmt.NewInvitationsService(store.NewInvitationsRepository(nil))
	watchers := partymgmt.NewWatcherService(store.NewWatcherRepository(nil))
	email := strings.Repeat("a", identityaccess.MaxEmailLength+1)
	if err := svc.CreateInvite(t.Context(), watchers, 1, email); !errors.Is(err, identityaccess.ErrEmailTooLong) {
		t.Errorf("expected %v, got %v", identityaccess.ErrEmailTooLong, err)
	}
}
