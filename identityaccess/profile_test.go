package identityaccess_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/jm96441n/movieswithfriends/identityaccess"
)

func TestProfileUpdateReq_LogValueOmitsPersonalData(t *testing.T) {
	t.Parallel()

	req := identityaccess.ProfileUpdateReq{
		FirstName:               "Jane",
		LastName:                "Doe",
		Email:                   "jane@example.com",
		CurrentPassword:         "current-secret",
		NewPassword:             "new-secret",
		NewPasswordConfirmation: "confirm-secret",
	}

	handlers := map[string]func(buf *bytes.Buffer) slog.Handler{
		"json": func(buf *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(buf, nil) },
		"text": func(buf *bytes.Buffer) slog.Handler { return slog.NewTextHandler(buf, nil) },
	}

	for name, newHandler := range handlers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer
			logger := slog.New(newHandler(&buf))
			logger.Info("by value", "req", req)
			logger.Info("by pointer", "req", &req)

			out := buf.String()
			for _, secret := range []string{req.FirstName, req.LastName, req.Email, req.CurrentPassword, req.NewPassword, req.NewPasswordConfirmation} {
				if strings.Contains(out, secret) {
					t.Errorf("log output contains %q: %s", secret, out)
				}
			}
			if got := strings.Count(out, "passwordChangeRequested"); got != 2 {
				t.Errorf("expected passwordChangeRequested in both log lines, found %d: %s", got, out)
			}
		})
	}
}
