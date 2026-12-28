package identityaccess_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
)

func TestLogValueOmitsPersonalData(t *testing.T) {
	t.Parallel()

	const hash = "$2a$10$stored-hash"
	account := identityaccess.Account{ID: 7, Email: "jane@example.com", Password: []byte(hash)}
	profile := identityaccess.Profile{ID: 5, FirstName: "Jane", LastName: "Doe", Account: account}
	signup := identityaccess.SignupReq{Email: "jane@example.com", Password: "signup-secret", FirstName: "Jane", LastName: "Doe"}
	update := identityaccess.ProfileUpdateReq{
		FirstName:               "Jane",
		LastName:                "Doe",
		Email:                   "jane@example.com",
		CurrentPassword:         "current-secret",
		NewPassword:             "new-secret",
		NewPasswordConfirmation: "confirm-secret",
	}
	result := store.GetProfileResult{ID: 5, FirstName: "Jane", LastName: "Doe", AccountID: 7, AccountEmail: "jane@example.com", AccountPassword: []byte(hash)}
	accountAttrs := store.AccountUpdateAttrs{ID: 7, Email: "jane@example.com", Password: []byte(hash)}
	profileAttrs := store.ProfileUpdateAttrs{ID: 5, FirstName: "Jane", LastName: "Doe"}
	updated := store.UpdateProfileResult{Email: "jane@example.com", SessionVersion: 3}

	secrets := []string{
		"Jane", "Doe", "jane@example.com", "signup-secret", "current-secret", "new-secret", "confirm-secret",
		// The forms in which the handlers write a []byte, depending on how deeply it is nested.
		hash, base64.StdEncoding.EncodeToString([]byte(hash)), strings.Trim(fmt.Sprint([]byte(hash)), "[]"),
	}

	tests := map[string]struct {
		byValue, byPointer, nilPointer any
		want                           []string
	}{
		"account":              {account, &account, (*identityaccess.Account)(nil), []string{"accountID=7"}},
		"profile":              {profile, &profile, (*identityaccess.Profile)(nil), []string{"profileID=5", "accountID=7"}},
		"signup request":       {signup, &signup, (*identityaccess.SignupReq)(nil), []string{"[redacted]"}},
		"update request":       {update, &update, (*identityaccess.ProfileUpdateReq)(nil), []string{"passwordChangeRequested=true"}},
		"stored profile":       {result, &result, (*store.GetProfileResult)(nil), []string{"profileID=5", "accountID=7"}},
		"account update attrs": {accountAttrs, &accountAttrs, (*store.AccountUpdateAttrs)(nil), []string{"accountID=7"}},
		"profile update attrs": {profileAttrs, &profileAttrs, (*store.ProfileUpdateAttrs)(nil), []string{"profileID=5"}},
		"updated profile":      {updated, &updated, (*store.UpdateProfileResult)(nil), []string{"sessionVersion=3"}},
	}

	handlers := map[string]func(buf *bytes.Buffer) slog.Handler{
		"json": func(buf *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(buf, nil) },
		"text": func(buf *bytes.Buffer) slog.Handler { return slog.NewTextHandler(buf, nil) },
	}

	for name, tc := range tests {
		for handlerName, newHandler := range handlers {
			t.Run(name+" "+handlerName, func(t *testing.T) {
				t.Parallel()

				var buf bytes.Buffer
				logger := slog.New(newHandler(&buf))
				logger.Info("by value", "logged", tc.byValue)
				logger.Info("by pointer", "logged", tc.byPointer)

				out := buf.String()
				for _, secret := range secrets {
					if strings.Contains(out, secret) {
						t.Errorf("log output contains %q: %s", secret, out)
					}
				}
				// Write JSON fields like text ones, so that both handlers can be checked for the same key=value.
				fields := strings.ReplaceAll(out, `":`, "=")
				for _, want := range tc.want {
					if got := strings.Count(fields, want); got != 2 {
						t.Errorf("expected %s in both log lines, found %d: %s", want, got, out)
					}
				}

				// This must not panic.
				logger.Info("nil pointer", "logged", tc.nilPointer)
			})
		}
	}
}
