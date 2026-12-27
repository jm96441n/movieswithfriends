package partymgmt_test

import (
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestPartyService_RenameParty(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	connPool := testhelpers.SetupConnPool(ctx, t, "partymgmt_rename_party_schema")
	t.Cleanup(connPool.Close)
	svc := partymgmt.NewPartyService(slog.New(slog.DiscardHandler), store.NewPartyRepository(connPool))

	var idParty int
	err := connPool.QueryRow(ctx, "insert into parties (name, short_id) values ('Old Name', 'abcdef') returning id_party").Scan(&idParty)
	testhelpers.Ok(t, err, "failed to insert party")

	longest := strings.Repeat("é", partymgmt.MaxPartyNameLength)
	tests := map[string]struct {
		idParty int
		name    string
		// wantName is the name of the party afterwards.
		wantName string
		wantErr  error
	}{
		"valid":                      {idParty, "New Name", "New Name", nil},
		"surrounding whitespace":     {idParty, " \t New  Name\n\u00a0", "New  Name", nil},
		"longest":                    {idParty, longest, longest, nil},
		"longest without whitespace": {idParty, "  " + longest + "  ", longest, nil},
		"too long":                   {idParty, longest + "é", "Old Name", partymgmt.ErrPartyNameTooLong},
		"empty":                      {idParty, "", "Old Name", partymgmt.ErrPartyNameRequired},
		"only whitespace":            {idParty, " \t\n", "Old Name", partymgmt.ErrPartyNameRequired},
		"unknown party":              {idParty + 1, "New Name", "Old Name", partymgmt.ErrPartyNotFound},
	}

	// The tests share the party, so they do not run in parallel.
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := connPool.Exec(ctx, "update parties set name = 'Old Name'")
			testhelpers.Ok(t, err, "failed to reset name")

			err = svc.RenameParty(ctx, tc.idParty, tc.name)
			testhelpers.Assert(t, errors.Is(err, tc.wantErr), "expected %v, got %v", tc.wantErr, err)

			var got string
			testhelpers.Ok(t, connPool.QueryRow(ctx, "select name from parties").Scan(&got), "failed to get name")
			testhelpers.Equals(t, tc.wantName, got)
		})
	}
}
