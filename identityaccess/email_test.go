package identityaccess_test

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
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

func TestValidateEmail(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		email string
		want  error
	}{
		"plain":                   {email: "jane@example.com"},
		"domain without a dot":    {email: "jane@localhost"},
		"every allowed symbol":    {email: "a.!#$%&'*+/=?^_`{|}~-z@example.com"},
		"consecutive dots":        {email: "a..b@example.com"},
		"non-ASCII letters":       {email: "josé@exämple.com"},
		"longest":                 {email: strings.Repeat("é", 88) + "@example.com"},
		"empty":                   {email: "", want: identityaccess.ErrEmptyEmail},
		"too long":                {email: strings.Repeat("a", 89) + "@example.com", want: identityaccess.ErrEmailTooLong},
		"too long without an at":  {email: strings.Repeat("a", 101), want: identityaccess.ErrEmailTooLong},
		"no at":                   {email: "foo", want: identityaccess.ErrEmailMalformed},
		"only an at":              {email: "@", want: identityaccess.ErrEmailMalformed},
		"nothing before the at":   {email: "@example.com", want: identityaccess.ErrEmailMalformed},
		"nothing after the at":    {email: "jane@", want: identityaccess.ErrEmailMalformed},
		"two ats":                 {email: "jane@doe@example.com", want: identityaccess.ErrEmailMalformed},
		"space":                   {email: "jane doe@example.com", want: identityaccess.ErrEmailMalformed},
		"non-ASCII space":         {email: "\u00a0jane@example.com", want: identityaccess.ErrEmailMalformed},
		"trailing newline":        {email: "jane@example.com\n", want: identityaccess.ErrEmailMalformed},
		"control character":       {email: "jane\x00@example.com", want: identityaccess.ErrEmailMalformed},
		"name and angle brackets": {email: "jane<jane@example.com>", want: identityaccess.ErrEmailMalformed},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testhelpers.Equals(t, tc.want, identityaccess.ValidateEmail(tc.email))
		})
	}
}

func TestCreateProfile_Email(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, "identityaccess_create_profile_email_schema")
	t.Cleanup(connPool.Close)
	repo := store.NewProfileRepository(connPool)
	svc := identityaccess.NewProfileService(repo, partymgmtstore.NewInvitationsRepository(connPool), &identityaccess.Authenticator{})

	signUp := func(email string) (identityaccess.Profile, error) {
		return svc.CreateProfile(ctx, slog.New(slog.DiscardHandler), identityaccess.SignupReq{
			Email: email, Password: "1Password", FirstName: "Jane", LastName: "Doe",
		}, netip.Prefix{})
	}

	// The database rejects emails that are not normalized the way it expects, so each success shows that Go and Postgres agree.
	for email, want := range map[string]string{
		" Jane@Example.com ":                            "jane@example.com",
		"\t\n\v\f\rTabs@Example.com\r\f\v\n\t":          "tabs@example.com",
		"JOSÉ.İK@Example.com":                           "josÉ.İk@example.com",
		"  " + strings.Repeat("A", 88) + "@example.com": strings.Repeat("a", 88) + "@example.com",
	} {
		created, err := signUp(email)
		testhelpers.Ok(t, err, "failed to sign up")
		testhelpers.Equals(t, want, created.Account.Email)
		saved, err := repo.GetProfileByEmail(ctx, want)
		testhelpers.Ok(t, err, "failed to get the new profile")
		testhelpers.Equals(t, created.ID, saved.ID)
		testhelpers.Equals(t, saved.SessionVersion, created.Account.SessionVersion)
	}

	for _, email := range []string{"jane@example.com", "JANE@example.com", " jane@EXAMPLE.com\t"} {
		_, err := signUp(email)
		testhelpers.Assert(t, errors.Is(err, identityaccess.ErrAccountExists), "expected %q to be taken, got %v", email, err)
	}

	for email, want := range map[string]error{" \t ": identityaccess.ErrEmptyEmail, " foo ": identityaccess.ErrEmailMalformed} {
		_, err := signUp(email)
		var signupErr *identityaccess.SignupValidationError
		testhelpers.Assert(t, errors.As(err, &signupErr), "expected a validation error, got %v", err)
		testhelpers.Equals(t, want, signupErr.EmailError)
	}
}
