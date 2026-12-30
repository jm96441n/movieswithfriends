package identityaccess_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	partymgmtstore "github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestProfileUpdate(t *testing.T) {
	t.Parallel()

	const (
		schemaName  = "profile_update_test_schema"
		email       = "jane@example.com"
		password    = "0ldPassword"
		newEmail    = "new@example.com"
		newPassword = "1NewPassword"
	)

	// bcrypt hashes at most 72 bytes, and é takes two.
	longest := strings.Repeat("aB3", 24)
	longestMultiByte := "aB34" + strings.Repeat("é", 34)

	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	t.Cleanup(connPool.Close)

	repo := store.NewProfileRepository(connPool)
	auth := &identityaccess.Authenticator{ProfileRepository: repo}
	svc := identityaccess.NewProfileService(repo, partymgmtstore.NewInvitationsRepository(connPool), auth)

	tests := map[string]struct {
		email, current, new, confirm string
		wantPasswordErr              error
		wantNewErrs                  []error
		wantMatchErr                 error
	}{
		"name change needs no password":            {email: email},
		"email change with password":               {email: newEmail, current: password},
		"email change without password":            {email: newEmail, wantPasswordErr: identityaccess.ErrCurrentPasswordIsRequired},
		"email change with wrong password":         {email: newEmail, current: "wrong", wantPasswordErr: identityaccess.ErrCurrentPasswordIncorrect},
		"password change with password":            {email: email, current: password, new: newPassword, confirm: newPassword},
		"password change without current password": {email: email, new: newPassword, confirm: newPassword, wantPasswordErr: identityaccess.ErrCurrentPasswordIsRequired},
		"password change with wrong password":      {email: email, current: "wrong", new: newPassword, confirm: newPassword, wantPasswordErr: identityaccess.ErrCurrentPasswordIncorrect},
		"password change with mismatch":            {email: email, current: password, new: newPassword, confirm: "other", wantMatchErr: identityaccess.ErrNewPasswordMustMatch},
		"password change without confirmation":     {email: email, current: password, new: newPassword, wantMatchErr: identityaccess.ErrNewPasswordMustMatch},
		"password change to a short password": {
			email: email, current: password, new: "1Short", confirm: "1Short",
			wantNewErrs: []error{identityaccess.ErrPasswordTooShort},
		},
		"password change to a short multi-byte password": {
			email: email, current: password, new: "1Passwé", confirm: "1Passwé",
			wantNewErrs: []error{identityaccess.ErrPasswordTooShort},
		},
		"password change to the shortest multi-byte password": {email: email, current: password, new: "1Passwéé", confirm: "1Passwéé"},
		"password change to the longest password":             {email: email, current: password, new: longest, confirm: longest},
		"password change to the longest multi-byte password":  {email: email, current: password, new: longestMultiByte, confirm: longestMultiByte},
		"password change to a too long password": {
			email: email, current: password, new: longest + "a", confirm: longest + "a",
			wantNewErrs: []error{identityaccess.ErrPasswordTooLong},
		},
		"password change to a too long multi-byte password": {
			email: email, current: password, new: longestMultiByte + "a", confirm: longestMultiByte + "a",
			wantNewErrs: []error{identityaccess.ErrPasswordTooLong},
		},
		"password change without a number": {
			email: email, current: password, new: "NewPassword", confirm: "NewPassword",
			wantNewErrs: []error{identityaccess.ErrPasswordMissingNumber},
		},
		"password change without mixed case": {
			email: email, current: password, new: "1newpassword", confirm: "1newpassword",
			wantNewErrs: []error{identityaccess.ErrPasswordMissingUppercaseChar},
		},
		"weak password reported with the other password errors": {
			email: email, current: "wrong", new: "weak", confirm: "other",
			wantPasswordErr: identityaccess.ErrCurrentPasswordIncorrect,
			wantNewErrs: []error{
				identityaccess.ErrPasswordTooShort, identityaccess.ErrPasswordMissingNumber, identityaccess.ErrPasswordMissingUppercaseChar,
			},
			wantMatchErr: identityaccess.ErrNewPasswordMustMatch,
		},
		"confirmation without new password": {email: email, current: password, confirm: newPassword, wantMatchErr: identityaccess.ErrNewPasswordMustMatch},
	}

	// Subtests share one account table, so they run sequentially.
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })

			created, err := svc.CreateProfile(ctx, logger, identityaccess.SignupReq{
				Email: email, Password: password, FirstName: "Jane", LastName: "Doe",
			}, netip.Prefix{})
			testhelpers.Ok(t, err, "failed to create profile")
			profile, err := svc.GetProfileByID(ctx, created.ID)
			testhelpers.Ok(t, err, "failed to get profile")

			err = profile.Update(ctx, logger, identityaccess.ProfileUpdateReq{
				FirstName:               "Janet",
				LastName:                "Doe",
				Email:                   tc.email,
				CurrentPassword:         tc.current,
				NewPassword:             tc.new,
				NewPasswordConfirmation: tc.confirm,
			})

			wantEmail, wantPassword, wantName := tc.email, password, "Janet"
			if tc.new != "" {
				wantPassword = tc.new
			}

			if tc.wantPasswordErr != nil || tc.wantNewErrs != nil || tc.wantMatchErr != nil {
				wantEmail, wantPassword, wantName = email, password, "Jane"

				var editErr *identityaccess.ProfileEditValidationError
				if !errors.As(err, &editErr) {
					t.Fatalf("expected a validation error, got %v", err)
				}
				if !errors.Is(editErr.PasswordError, tc.wantPasswordErr) {
					t.Errorf("expected password error %v, got %v", tc.wantPasswordErr, editErr.PasswordError)
				}
				for _, rule := range []error{
					identityaccess.ErrPasswordTooShort, identityaccess.ErrPasswordTooLong, identityaccess.ErrPasswordMissingNumber, identityaccess.ErrPasswordMissingUppercaseChar,
				} {
					if got, want := errors.Is(editErr.NewPasswordError, rule), slices.Contains(tc.wantNewErrs, rule); got != want {
						t.Errorf("expected new password error %q to be reported: %t, got %v", rule, want, editErr.NewPasswordError)
					}
				}
				if !errors.Is(editErr.NewPasswordMatchError, tc.wantMatchErr) {
					t.Errorf("expected match error %v, got %v", tc.wantMatchErr, editErr.NewPasswordMatchError)
				}
			} else {
				testhelpers.Ok(t, err, "failed to update profile")
			}

			got, err := auth.Authenticate(ctx, logger, wantEmail, wantPassword, netip.Prefix{})
			testhelpers.Ok(t, err, "expected credentials to authenticate")
			if got.FirstName != wantName {
				t.Errorf("expected first name %q, got %q", wantName, got.FirstName)
			}
		})
	}
}

func TestProfileUpdate_MalformedEmail(t *testing.T) {
	t.Parallel()

	const (
		password    = "0ldPassword"
		newPassword = "1NewPassword"
	)

	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	connPool := testhelpers.SetupConnPool(ctx, t, "profile_update_malformed_email_schema")
	t.Cleanup(connPool.Close)
	repo := store.NewProfileRepository(connPool)
	auth := &identityaccess.Authenticator{ProfileRepository: repo}
	svc := identityaccess.NewProfileService(repo, partymgmtstore.NewInvitationsRepository(connPool), auth)

	tests := map[string]struct {
		// stored is the email before the update. Malformed ones are from before the format was checked.
		stored, email, new string
		wantErr            error
	}{
		"valid to malformed":           {stored: "jane@example.com", email: "foo", wantErr: identityaccess.ErrEmailMalformed},
		"malformed to other malformed": {stored: "bar", email: "baz", wantErr: identityaccess.ErrEmailMalformed},
		"malformed to valid":           {stored: "qux", email: "qux@example.com"},
		"malformed kept, new name":     {stored: "name", email: " NAME "},
		"malformed kept, new password": {stored: "password", email: "password", new: newPassword},
		"malformed to empty":           {stored: "empty", email: " ", wantErr: identityaccess.ErrEmptyEmail},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			created, err := svc.CreateProfile(ctx, logger, identityaccess.SignupReq{
				Email: strings.ReplaceAll(name, " ", "-") + "@example.com", Password: password, FirstName: "Jane", LastName: "Doe",
			}, netip.Prefix{})
			testhelpers.Ok(t, err, "failed to create profile")
			_, err = connPool.Exec(ctx, `update accounts set email = $1 where id_account = $2`, tc.stored, created.Account.ID)
			testhelpers.Ok(t, err, "failed to set the stored email")
			profile, err := auth.Authenticate(ctx, logger, tc.stored, password, netip.Prefix{})
			testhelpers.Ok(t, err, "expected to log in with the stored email")
			profile, err = svc.GetProfileByID(ctx, profile.ID)
			testhelpers.Ok(t, err, "failed to get profile")

			req := identityaccess.ProfileUpdateReq{FirstName: "Janet", LastName: "Doe", Email: tc.email, NewPassword: tc.new, NewPasswordConfirmation: tc.new}
			wantEmail, wantPassword, wantName := identityaccess.NormalizeEmail(tc.email), password, "Janet"
			if tc.new != "" {
				wantPassword = tc.new
			}
			if wantEmail != tc.stored || tc.new != "" {
				req.CurrentPassword = password
			}

			err = profile.Update(ctx, logger, req)
			if tc.wantErr != nil {
				wantEmail, wantName = tc.stored, "Jane"
				var editErr *identityaccess.ProfileEditValidationError
				testhelpers.Assert(t, errors.As(err, &editErr), "expected a validation error, got %v", err)
				testhelpers.Equals(t, tc.wantErr, editErr.EmailError)
			} else {
				testhelpers.Ok(t, err, "failed to update profile")
			}

			got, err := auth.Authenticate(ctx, logger, wantEmail, wantPassword, netip.Prefix{})
			testhelpers.Ok(t, err, "expected credentials to authenticate")
			testhelpers.Equals(t, wantName, got.FirstName)
		})
	}
}

type failingLinker struct{}

func (failingLinker) LinkInvitations(context.Context, pgx.Tx, int, string) error {
	return errors.New("linking failed")
}

func TestProfileUpdate_PendingInvitations(t *testing.T) {
	t.Parallel()

	const (
		schemaName = "profile_update_invitations_schema"
		email      = "jane@example.com"
		newEmail   = "new@example.com"
		takenEmail = "taken@example.com"
		password   = "0ldPassword"
	)

	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	t.Cleanup(connPool.Close)
	repo := store.NewProfileRepository(connPool)
	linker := partymgmtstore.NewInvitationsRepository(connPool)

	tests := map[string]struct {
		linker         identityaccess.InvitationLinker
		email, current string
		wantErr        bool
		wantEmailErr   error
		// want has the emails of the invitations linked to the profile. The one linked before the update always stays.
		want []string
	}{
		"email changed":                {linker: linker, email: newEmail, current: password, want: []string{"earlier@example.com", "new@example.com"}},
		"email changed, other case":    {linker: linker, email: " NEW@Example.com ", current: password, want: []string{"earlier@example.com", "new@example.com"}},
		"only case and spaces changed": {linker: failingLinker{}, email: " JANE@Example.com\t", want: []string{"earlier@example.com"}},
		"email in use, other case":     {linker: linker, email: "Taken@Example.com ", current: password, wantEmailErr: identityaccess.ErrEmailInUse, want: []string{"earlier@example.com"}},
		"email unchanged":              {linker: linker, email: email, want: []string{"earlier@example.com"}},
		"email unchanged never links":  {linker: failingLinker{}, email: email, want: []string{"earlier@example.com"}},
		"wrong password":               {linker: linker, email: newEmail, current: "wrong", wantErr: true, want: []string{"earlier@example.com"}},
		"email in use":                 {linker: linker, email: takenEmail, current: password, wantEmailErr: identityaccess.ErrEmailInUse, want: []string{"earlier@example.com"}},
		"linking fails, nothing saved": {linker: failingLinker{}, email: newEmail, current: password, wantErr: true, want: []string{"earlier@example.com"}},
	}

	// Subtests share one account table, so they run sequentially.
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })

			svc := identityaccess.NewProfileService(repo, tc.linker, &identityaccess.Authenticator{})
			// Signing up has to work even when tc.linker fails.
			signUp := func(email string) int {
				created, err := identityaccess.NewProfileService(repo, linker, &identityaccess.Authenticator{}).CreateProfile(ctx, logger, identityaccess.SignupReq{
					Email: email, Password: password, FirstName: "Jane", LastName: "Doe",
				}, netip.Prefix{})
				testhelpers.Ok(t, err, "failed to create profile")
				return created.ID
			}
			idProfile, idOther := signUp(email), signUp(takenEmail)

			idParty, err := partymgmtstore.NewPartyRepository(connPool).CreateParty(ctx, idOther, "party", "party1")
			testhelpers.Ok(t, err, "failed to create party")
			for _, invited := range []string{email, newEmail, takenEmail, "sam@example.com"} {
				testhelpers.InsertInvitation(ctx, t, connPool, idParty, nil, invited)
			}
			testhelpers.InsertInvitation(ctx, t, connPool, idParty, &idProfile, "earlier@example.com")
			testhelpers.InsertInvitation(ctx, t, connPool, idParty, &idOther, newEmail)

			profile, err := svc.GetProfileByID(ctx, idProfile)
			testhelpers.Ok(t, err, "failed to get profile")
			err = profile.Update(ctx, logger, identityaccess.ProfileUpdateReq{FirstName: "Janet", LastName: "Doe", Email: tc.email, CurrentPassword: tc.current})
			if tc.wantEmailErr != nil {
				var editErr *identityaccess.ProfileEditValidationError
				testhelpers.Assert(t, errors.As(err, &editErr), "expected a validation error, got %v", err)
				testhelpers.Equals(t, tc.wantEmailErr, editErr.EmailError)
			} else {
				testhelpers.Assert(t, (err != nil) == tc.wantErr, "expected an error: %t, got %v", tc.wantErr, err)
			}

			wantEmail, wantName := identityaccess.NormalizeEmail(tc.email), "Janet"
			if tc.wantErr || tc.wantEmailErr != nil {
				wantEmail, wantName = email, "Jane"
			}
			saved, err := svc.GetProfileByID(ctx, idProfile)
			testhelpers.Ok(t, err, "failed to get profile")
			for _, got := range []*identityaccess.Profile{profile, saved} {
				testhelpers.Equals(t, wantEmail, got.Account.Email)
				testhelpers.Equals(t, wantName, got.FirstName)
			}

			linkedTo := func(id int) []string {
				rows, err := connPool.Query(ctx, "select email from invitations where id_profile = $1", id)
				testhelpers.Ok(t, err, "failed to get invitations")
				emails, err := pgx.CollectRows(rows, pgx.RowTo[string])
				testhelpers.Ok(t, err, "failed to read invitations")
				slices.Sort(emails)
				return emails
			}
			testhelpers.Equals(t, tc.want, linkedTo(idProfile))
			testhelpers.Equals(t, []string{newEmail}, linkedTo(idOther))
		})
	}
}

// bcrypt ignores everything after 72 bytes, so without a check of our own a longer password would match.
func TestLongestPasswordWithTextAdded(t *testing.T) {
	t.Parallel()

	const email = "jane@example.com"
	longest := strings.Repeat("aB3", 24)

	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	connPool := testhelpers.SetupConnPool(ctx, t, "identityaccess_longest_password_schema")
	t.Cleanup(connPool.Close)
	repo := store.NewProfileRepository(connPool)
	svc := identityaccess.NewProfileService(repo, partymgmtstore.NewInvitationsRepository(connPool), &identityaccess.Authenticator{})

	created, err := svc.CreateProfile(ctx, logger, identityaccess.SignupReq{Email: email, Password: longest, FirstName: "Jane", LastName: "Doe"}, netip.Prefix{})
	testhelpers.Ok(t, err, "failed to create profile")
	profile, err := svc.GetProfileByID(ctx, created.ID)
	testhelpers.Ok(t, err, "failed to get profile")

	_, err = (&identityaccess.Authenticator{ProfileRepository: repo}).Authenticate(ctx, logger, email, longest+"a", netip.Prefix{})
	testhelpers.Assert(t, errors.Is(err, identityaccess.ErrInvalidCredentials), "expected invalid credentials, got %v", err)

	req := identityaccess.ProfileUpdateReq{FirstName: "Jane", LastName: "Doe", Email: "new@example.com", CurrentPassword: longest + "a"}
	var editErr *identityaccess.ProfileEditValidationError
	err = profile.Update(ctx, logger, req)
	testhelpers.Assert(t, errors.As(err, &editErr), "expected a validation error, got %v", err)
	testhelpers.Equals(t, identityaccess.ErrCurrentPasswordIncorrect, editErr.PasswordError)

	req.CurrentPassword = longest
	testhelpers.Ok(t, profile.Update(ctx, logger, req), "expected the longest password to be accepted")
}

// malformedStoredPasswords are values bcrypt cannot read. It reports each with a different error, some of which quote the
// stored value.
var malformedStoredPasswords = map[string]struct {
	stored string
	// leak is the text bcrypt's own error would add to the log.
	leak string
}{
	"short":               {stored: "plaintext-secret", leak: "plaintext-secret"},
	"long without prefix": {stored: strings.Repeat("Zq", 35), leak: "'Z'"},
	"unsupported version": {stored: "$9a$10$" + strings.Repeat("Zq", 27), leak: "'9'"},
	"non-numeric cost":    {stored: "$2a$Zq$" + strings.Repeat("Zq", 27), leak: "Zq"},
	"cost out of range":   {stored: "$2a$99$" + strings.Repeat("Zq", 27), leak: "cost 99"},
}

func TestProfileUpdate_MalformedStoredPassword(t *testing.T) {
	t.Parallel()

	const (
		schemaName  = "profile_update_malformed_password_schema"
		current     = "0ldPassword"
		newPassword = "1NewPassword"
	)

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	t.Cleanup(connPool.Close)
	svc := identityaccess.NewProfileService(store.NewProfileRepository(connPool), partymgmtstore.NewInvitationsRepository(connPool), &identityaccess.Authenticator{})

	for name, tc := range malformedStoredPasswords {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			created, err := svc.CreateProfile(ctx, slog.New(slog.DiscardHandler), identityaccess.SignupReq{
				Email: strings.ReplaceAll(name, " ", "-") + "@example.com", Password: current, FirstName: "Jane", LastName: "Doe",
			}, netip.Prefix{})
			testhelpers.Ok(t, err, "failed to create profile")
			_, err = connPool.Exec(ctx, `update accounts set password = $1 where id_account = $2`, tc.stored, created.Account.ID)
			testhelpers.Ok(t, err, "failed to corrupt the stored password")
			profile, err := svc.GetProfileByID(ctx, created.ID)
			testhelpers.Ok(t, err, "failed to get profile")

			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			err = profile.Update(ctx, logger, identityaccess.ProfileUpdateReq{
				FirstName:               "Jane",
				LastName:                "Doe",
				Email:                   "changed-" + profile.Account.Email,
				CurrentPassword:         current,
				NewPassword:             newPassword,
				NewPasswordConfirmation: newPassword,
			})
			if err == nil {
				t.Fatal("expected an error")
			}
			var editErr *identityaccess.ProfileEditValidationError
			if errors.As(err, &editErr) {
				t.Fatalf("expected an unexpected error, got validation error %v", err)
			}

			var errorRecords []map[string]any
			for line := range strings.Lines(buf.String()) {
				var record map[string]any
				testhelpers.Ok(t, json.Unmarshal([]byte(line), &record), "failed to parse log line")
				if record["level"] == slog.LevelError.String() {
					errorRecords = append(errorRecords, record)
				}
			}
			if len(errorRecords) != 1 {
				t.Fatalf("expected exactly one error record, got %d: %s", len(errorRecords), buf.String())
			}
			if got := errorRecords[0]["profileID"]; got != float64(profile.ID) {
				t.Errorf("expected profileID %d, got %v", profile.ID, got)
			}

			for _, secret := range []string{current, newPassword, tc.stored, tc.leak} {
				if strings.Contains(buf.String(), secret) {
					t.Errorf("log output contains %q: %s", secret, buf.String())
				}
			}
		})
	}
}
