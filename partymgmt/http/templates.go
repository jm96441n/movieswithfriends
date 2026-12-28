package http

import (
	"errors"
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

type MoviesTemplateData struct {
	Movies                   []partymgmt.TMDBMovie
	Movie                    partymgmt.Movie
	MovieAddedToCurrentParty bool
	SearchValue              string
	SearchFailed             bool
	web.BaseTemplateData
}

// InviteModalTemplateData holds the data for rendering the invite modal.
type InviteModalTemplateData struct {
	CreateErrorMsg string
	FetchErrorMsg  string
	PendingInvites []partymgmt.Invite
	PartyID        int
	ShowModal      bool
	// Email is the text in the form, which may be invalid.
	Email string
	// HasEmailError is only set when the email is too long, so that the form never marks the email valid.
	HasEmailError *bool
}

func (InviteModalTemplateData) MaxEmailLength() int { return identityaccess.MaxEmailLength }

type PartiesTemplateData struct {
	Party                 partymgmt.Party
	CurrentWatcherIsOwner bool
	Members               []partymgmt.PartyMember
	ModalData             InviteModalTemplateData
	web.BaseTemplateData
}

// partyNameField holds the party name input of the forms that create and rename a party.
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
	partyNameField
	web.BaseTemplateData
}

type PartiesIndexTemplateData struct {
	Parties        []partymgmt.Party
	InvitedParties []partymgmt.Party
	CurrentUserID  int
	web.BaseTemplateData
}

type WatchListTemplateData struct {
	WatchedMovies []partymgmt.PartyMovie
	NumPages      int
	CurPage       int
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

func (h *Handlers) newPartyEditTemplateData(r *http.Request, w http.ResponseWriter, idParty int, name string) partyEditTemplateData {
	return partyEditTemplateData{
		PartyID:          idParty,
		partyNameField:   partyNameField{Name: name},
		BaseTemplateData: h.newBaseTemplateData(r, w, "/parties"),
	}
}

func (h *Handlers) NewWatchListTemplateData(r *http.Request, w http.ResponseWriter, path string) WatchListTemplateData {
	return WatchListTemplateData{
		BaseTemplateData: h.newBaseTemplateData(r, w, path),
	}
}
