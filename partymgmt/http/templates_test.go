package http

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/web"
)

func TestLogValueOmitsPersonalData(t *testing.T) {
	t.Parallel()

	base := web.BaseTemplateData{CurrentPagePath: "/page", FullName: "Jane Doe", UserEmail: "jane@example.com"}
	created := time.Date(2026, time.March, 4, 0, 0, 0, 0, time.UTC)
	invite := partymgmt.Invite{ID: 14, Email: "john@example.com", InviteDate: created}
	modal := InviteModalTemplateData{PartyID: 5, Email: "jane@example.com", InvitedEmail: "john@example.com", RevokedEmail: "john@example.com", PendingInvites: []partymgmt.Invite{invite}}
	link := inviteLinkTemplateData{PartyID: 5, Token: "link-secret"}
	join := joinTemplateData{PartyName: "Doe Family", Token: "link-secret", BaseTemplateData: base}

	jane := partymgmt.FullName{FirstName: "Jane", LastName: "Doe"}
	movie := partymgmt.PartyMovie{ID: 11, AddedBy: jane, PartyName: "Doe Family"}
	movies := partymgmt.MoviesByStatus{WatchedMovies: []partymgmt.PartyMovie{movie}, SelectedMovie: &movie}
	member := partymgmt.PartyMember{ID: 12, FirstName: "Jane", LastName: "Doe"}
	activity := partymgmt.PartyActivity{MovieID: 11, Actor: jane}
	party := partymgmt.Party{
		ID: 13, Name: "Doe Family", Members: []partymgmt.PartyMember{member}, MoviesByStatus: movies,
		RecentActivity: []partymgmt.PartyActivity{activity},
	}
	parties := []partymgmt.Party{party}
	partiesForMovie := partymgmt.PartiesForMovie{WithMovie: parties, WithoutMovie: parties}
	notification := partymgmt.Notification{Message: "Jane Doe joined Doe Family", CreatedAt: created}
	item := notificationItem{Message: "Jane Doe joined Doe Family", CreatedAt: created}
	notifications := NotificationsListTemplateData{Notifications: []notificationItem{item}}
	addMovie := AddMovieToPartiesModalTemplateData{MovieID: 11, AddedParties: parties, NotAddedParties: parties}
	storedParty := store.GetPartyResult{ID: 13, Name: "Doe Family"}
	removed := store.RemovedMember{FirstName: "Jane", LastName: "Doe", PartyName: "Doe Family", InviteLinkDisabled: true}
	watched := store.WatchedMoviesForWatcherResult{IDMovie: 11, PartyName: "Doe Family"}

	partyData := PartiesTemplateData{Party: party, ModalData: modal, InviteLink: link, BaseTemplateData: base}
	index := PartiesIndexTemplateData{Parties: parties, InvitedParties: parties, BaseTemplateData: base}
	newParty := partyNewTemplateData{partyNameField: partyNameField{Name: "Doe Family"}, BaseTemplateData: base}
	editParty := partyEditTemplateData{Members: []partymgmt.PartyMember{member}, partyNameField: partyNameField{Name: "Doe Family"}, BaseTemplateData: base}

	tests := map[string]struct {
		byValue, byPointer any
		want               string
	}{
		"invite":               {invite, &invite, "invitationID=14"},
		"invite modal data":    {modal, &modal, "partyID=5"},
		"invite link data":     {link, &link, "partyID=5"},
		"join template data":   {join, &join, "/page"},
		"party template data":  {partyData, &partyData, "/page"},
		"parties index data":   {index, &index, "/page"},
		"new party data":       {newParty, &newParty, "/page"},
		"edit party data":      {editParty, &editParty, "/page"},
		"full name":            {jane, &jane, "[redacted]"},
		"party movie":          {movie, &movie, "movieID=11"},
		"movies by status":     {movies, &movies, "watchedMovies=1"},
		"party member":         {member, &member, "memberID=12"},
		"party activity":       {activity, &activity, "movieID=11"},
		"party":                {party, &party, "partyID=13"},
		"parties for movie":    {partiesForMovie, &partiesForMovie, "withMovie=1"},
		"notification":         {notification, &notification, "2026-03-04"},
		"notification item":    {item, &item, "2026-03-04"},
		"notifications list":   {notifications, &notifications, "notifications=1"},
		"add movie modal data": {addMovie, &addMovie, "addedParties=1"},
		"stored party":         {storedParty, &storedParty, "partyID=13"},
		"removed member":       {removed, &removed, "inviteLinkDisabled=true"},
		"stored watched movie": {watched, &watched, "movieID=11"},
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
