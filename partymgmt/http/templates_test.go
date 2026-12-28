package http

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/web"
)

func TestLogValueOmitsPersonalData(t *testing.T) {
	t.Parallel()

	base := web.BaseTemplateData{CurrentPagePath: "/page", FullName: "Jane Doe", UserEmail: "jane@example.com"}
	invite := partymgmt.Invite{Email: "john@example.com", InviteDate: time.Date(2026, time.March, 4, 0, 0, 0, 0, time.UTC)}
	modal := InviteModalTemplateData{PartyID: 5, Email: "jane@example.com", InvitedEmail: "john@example.com", PendingInvites: []partymgmt.Invite{invite}}
	link := inviteLinkTemplateData{PartyID: 5, Token: "link-secret"}
	join := joinTemplateData{Token: "link-secret", BaseTemplateData: base}
	party := PartiesTemplateData{ModalData: modal, InviteLink: link, BaseTemplateData: base}

	tests := map[string]struct {
		byValue, byPointer any
		want               string
	}{
		"invite":              {invite, &invite, "2026-03-04"},
		"invite modal data":   {modal, &modal, "partyID=5"},
		"invite link data":    {link, &link, "partyID=5"},
		"join template data":  {join, &join, "/page"},
		"party template data": {party, &party, "/page"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			handlers := map[string]func(buf *bytes.Buffer) slog.Handler{
				"json": func(buf *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(buf, nil) },
				"text": func(buf *bytes.Buffer) slog.Handler { return slog.NewTextHandler(buf, nil) },
			}
			for handlerName, newHandler := range handlers {
				for form, logged := range map[string]any{"value": tc.byValue, "pointer": tc.byPointer} {
					var buf bytes.Buffer
					slog.New(newHandler(&buf)).Info("test", "logged", logged)

					out := buf.String()
					for _, secret := range []string{"Jane", "Doe", "jane@example.com", "john@example.com", "link-secret"} {
						if strings.Contains(out, secret) {
							t.Errorf("%s log by %s contains %q: %s", handlerName, form, secret, out)
						}
					}
					// Write JSON fields like text ones, so that both handlers can be checked for the same key=value.
					if !strings.Contains(strings.ReplaceAll(out, `":`, "="), tc.want) {
						t.Errorf("%s log by %s does not contain %s: %s", handlerName, form, tc.want, out)
					}
				}
			}
		})
	}
}
