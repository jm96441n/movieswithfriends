package identityaccess_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	partymgmtstore "github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestNormalizeEmail(t *testing.T) {
	t.Parallel()

	tests := map[string]struct{ email, want string }{
		"normalized":              {email: "jane@example.com", want: "jane@example.com"},
		"capitals":                {email: "Jane.AZ@Example.COM", want: "jane.az@example.com"},
		"surrounding whitespace":  {email: " \t\n\v\f\rjane@example.com \t\n\v\f\r", want: "jane@example.com"},
		"space inside":            {email: "Jane Doe@example.com", want: "jane doe@example.com"},
		"only whitespace":         {email: " \t ", want: ""},
		"non-ASCII letters":       {email: "JOSÉ.İK@Example.com", want: "josÉ.İk@example.com"},
		"non-ASCII spaces":        {email: "\u00a0jane@example.com\u00a0", want: "\u00a0jane@example.com\u00a0"},
		"invalid UTF-8 unchanged": {email: "\xffA", want: "\xffa"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testhelpers.Equals(t, tc.want, identityaccess.NormalizeEmail(tc.email))
		})
	}
}

func TestCreateProfile_Email(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "identityaccess_create_profile_email_schema")
	t.Cleanup(connPool.Close)
	repo := store.NewProfileRepository(connPool)
	svc := identityaccess.NewProfileService(repo, partymgmtstore.NewInvitationsRepository(connPool))

	signUp := func(email string) (identityaccess.Profile, error) {
		return svc.CreateProfile(ctx, slog.New(slog.DiscardHandler), identityaccess.SignupReq{
			Email: email, Password: "1Password", FirstName: "Jane", LastName: "Doe",
		})
	}

	// The database rejects emails that are not normalized the way it expects, so each success shows that Go and Postgres agree.
	for email, want := range map[string]string{
		" Jane@Example.com ":                            "jane@example.com",
		"\t\n\v\f\rTabs@Example.com\r\f\v\n\t":          "tabs@example.com",
		"JOSÉ.İK@Example.com":                           "josÉ.İk@example.com",
		"\u00a0Nbsp@example.com":                        "\u00a0nbsp@example.com",
		"  " + strings.Repeat("A", 88) + "@example.com": strings.Repeat("a", 88) + "@example.com",
	} {
		created, err := signUp(email)
		testhelpers.Ok(t, err, "failed to sign up")
		testhelpers.Equals(t, want, created.Account.Email)
		saved, err := repo.GetProfileByEmail(ctx, want)
		testhelpers.Ok(t, err, "failed to get the new profile")
		testhelpers.Equals(t, created.ID, saved.ID)
	}

	for _, email := range []string{"jane@example.com", "JANE@example.com", " jane@EXAMPLE.com\t"} {
		_, err := signUp(email)
		testhelpers.Assert(t, errors.Is(err, identityaccess.ErrAccountExists), "expected %q to be taken, got %v", email, err)
	}

	_, err := signUp(" \t ")
	var signupErr *identityaccess.SignupValidationError
	testhelpers.Assert(t, errors.As(err, &signupErr), "expected a validation error, got %v", err)
	testhelpers.Equals(t, identityaccess.ErrEmptyEmail, signupErr.EmailError)
}
