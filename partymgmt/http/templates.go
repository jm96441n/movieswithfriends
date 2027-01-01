package http

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/web"
)

type AddMovieToPartiesModalTemplateData struct {
	MovieID         int
	TMDBID          int
	AddedParties    []partymgmt.Party
	NotAddedParties []partymgmt.Party
}

// LogValue implements slog.LogValuer so that logging the data never exposes the names of the parties.
func (d AddMovieToPartiesModalTemplateData) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("movieID", d.MovieID),
		slog.Int("tmdbID", d.TMDBID),
		slog.Int("addedParties", len(d.AddedParties)),
		slog.Int("notAddedParties", len(d.NotAddedParties)),
	)
}

type MoviesTemplateData struct {
	Movies       []partymgmt.TMDBMovie
	Movie        partymgmt.Movie
	SearchValue  string
	SearchFailed bool
	web.BaseTemplateData
}

// InviteModalTemplateData holds the data for rendering the invite modal.
type InviteModalTemplateData struct {
	CreateErrorMsg string
	FetchErrorMsg  string
	PendingInvites []partymgmt.Invite
	PartyID        int
	// Submitted is set in the response to the form, which replaces the form and the focused button.
	Submitted bool
	// InvitedEmail is the email that was just invited, if any.
	InvitedEmail string
	// AlreadyInvited is set if InvitedEmail had been invited before.
	AlreadyInvited bool
	// RevokedEmail is the email whose invitation was just revoked, if any.
	RevokedEmail string
	// InvitationGone is set if the invitation to revoke was not pending any more.
	InvitationGone bool
	// Email is the text in the form, which may be invalid.
	Email string
	// HasEmailError is only set on an error, so that the form never marks the email valid.
	HasEmailError *bool
	// EmailTooLong, EmailMalformed and AlreadyMember choose the message shown for the email. If none is set, the email is
	// missing.
	EmailTooLong   bool
	EmailMalformed bool
	AlreadyMember  bool
}

// AfterRevoke reports whether this is the response to revoking an invitation, which replaces the focused button.
func (d InviteModalTemplateData) AfterRevoke() bool { return d.RevokedEmail != "" || d.InvitationGone }

func (InviteModalTemplateData) MaxEmailLength() int { return identityaccess.MaxEmailLength }

// LogValue implements slog.LogValuer so that logging the data never exposes the submitted email or those of the pending
// invites.
func (d InviteModalTemplateData) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("partyID", d.PartyID))
}

// inviteLinkTemplateData holds the data for the invite link in the invite dialog.
type inviteLinkTemplateData struct {
	PartyID int
	// Token is empty when the party has no invite link.
	Token    string
	WasReset bool
}

func (d inviteLinkTemplateData) Path() string { return inviteLinkPath(d.Token) }

// LogValue implements slog.LogValuer so that logging the data never exposes the token, which lets anyone join the party.
func (d inviteLinkTemplateData) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("partyID", d.PartyID))
}

// joinTemplateData holds the data for the page of an invite link.
type joinTemplateData struct {
	PartyName string
	Token     string
	web.BaseTemplateData
}

type PartiesTemplateData struct {
	Party                 partymgmt.Party
	CurrentWatcherIsOwner bool
	ModalData             InviteModalTemplateData
	InviteLink            inviteLinkTemplateData
	web.BaseTemplateData
}

// partyNameField holds the party name input of the forms that create and rename a party. It must not have a LogValue
// method: in the types that embed it, that would conflict with the one of BaseTemplateData, and they would have none.
type partyNameField struct {
	// Name is the text in the form, which may be invalid.
	Name string
	// HasNameError is only set on an error, so that the form never marks the name valid.
	HasNameError *bool
	NameTooLong  bool
}

func (partyNameField) MaxNameLength() int { return partymgmt.MaxPartyNameLength }

// setError marks the field invalid. The error must be ErrPartyNameRequired or ErrPartyNameTooLong.
func (f *partyNameField) setError(err error) {
	f.HasNameError = new(true)
	f.NameTooLong = errors.Is(err, partymgmt.ErrPartyNameTooLong)
}

// partyNewTemplateData holds the data for the new party page.
type partyNewTemplateData struct {
	partyNameField
	web.BaseTemplateData
}

// partyEditTemplateData holds the data for the party settings page.
type partyEditTemplateData struct {
	PartyID int
	IDOwner int
	Members []partymgmt.PartyMember
	partyNameField
	web.BaseTemplateData
}

type PartiesIndexTemplateData struct {
	Parties        []partymgmt.Party
	InvitedParties []partymgmt.Party
	CurrentUserID  int
	web.BaseTemplateData
}

func (h *Handlers) NewMoviesTemplateData(r *http.Request, w http.ResponseWriter, path string) MoviesTemplateData {
	return MoviesTemplateData{
		BaseTemplateData: h.newBaseTemplateData(r, w, path),
	}
}

func (h *Handlers) NewPartiesIndexTemplateData(r *http.Request, w http.ResponseWriter, path string, parties, invitedParties []partymgmt.Party, currentUserID int) PartiesIndexTemplateData {
	return PartiesIndexTemplateData{
		Parties:          parties,
		InvitedParties:   invitedParties,
		CurrentUserID:    currentUserID,
		BaseTemplateData: h.newBaseTemplateData(r, w, path),
	}
}

func (h *Handlers) NewPartiesTemplateData(r *http.Request, w http.ResponseWriter, path string) PartiesTemplateData {
	return PartiesTemplateData{
		BaseTemplateData: h.newBaseTemplateData(r, w, path),
	}
}

func (h *Handlers) newPartyNewTemplateData(r *http.Request, w http.ResponseWriter, name string) partyNewTemplateData {
	return partyNewTemplateData{
		partyNameField:   partyNameField{Name: name},
		BaseTemplateData: h.newBaseTemplateData(r, w, "/parties"),
	}
}

func (h *Handlers) newPartyEditTemplateData(r *http.Request, w http.ResponseWriter, req partyRequest, name string, members []partymgmt.PartyMember) partyEditTemplateData {
	return partyEditTemplateData{
		PartyID: req.idParty(),
		// Only the owner can open the page.
		IDOwner:          req.idWatcher,
		Members:          members,
		partyNameField:   partyNameField{Name: name},
		BaseTemplateData: h.newBaseTemplateData(r, w, "/parties"),
	}
}
