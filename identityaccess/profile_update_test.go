package identityaccess_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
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

	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	t.Cleanup(connPool.Close)

	repo := store.NewProfileRepository(connPool)
	svc := identityaccess.NewProfileService(repo)
	auth := &identityaccess.Authenticator{ProfileRepository: repo}

	tests := map[string]struct {
		email, current, new, confirm string
		wantPasswordErr              error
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
		"confirmation without new password":        {email: email, current: password, confirm: newPassword, wantMatchErr: identityaccess.ErrNewPasswordMustMatch},
	}

	// Subtests share one account table, so they run sequentially.
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })

			created, err := svc.CreateProfile(ctx, logger, identityaccess.SignupReq{
				Email: email, Password: password, FirstName: "Jane", LastName: "Doe",
			})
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

			if tc.wantPasswordErr != nil || tc.wantMatchErr != nil {
				wantEmail, wantPassword, wantName = email, password, "Jane"

				var editErr *identityaccess.ProfileEditValidationError
				if !errors.As(err, &editErr) {
					t.Fatalf("expected a validation error, got %v", err)
				}
				if !errors.Is(editErr.PasswordError, tc.wantPasswordErr) {
					t.Errorf("expected password error %v, got %v", tc.wantPasswordErr, editErr.PasswordError)
				}
				if !errors.Is(editErr.NewPasswordMatchError, tc.wantMatchErr) {
					t.Errorf("expected match error %v, got %v", tc.wantMatchErr, editErr.NewPasswordMatchError)
				}
			} else {
				testhelpers.Ok(t, err, "failed to update profile")
			}

			got, err := auth.Authenticate(ctx, logger, wantEmail, wantPassword)
			testhelpers.Ok(t, err, "expected credentials to authenticate")
			if got.FirstName != wantName {
				t.Errorf("expected first name %q, got %q", wantName, got.FirstName)
			}
		})
	}
}
