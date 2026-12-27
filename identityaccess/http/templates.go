package http

import (
	"errors"
	"net/http"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/web"
)

// lengthErrors tells the signup and profile forms which fields are too long, and how long they may be.
type lengthErrors struct {
	FirstNameTooLong bool
	LastNameTooLong  bool
	EmailTooLong     bool
}

func (lengthErrors) MaxNameLength() int { return identityaccess.MaxNameLength }

func (lengthErrors) MaxEmailLength() int { return identityaccess.MaxEmailLength }

func (l *lengthErrors) setLengthErrors(firstNameErr, lastNameErr, emailErr error) {
	l.FirstNameTooLong = errors.Is(firstNameErr, identityaccess.ErrFirstNameTooLong)
	l.LastNameTooLong = errors.Is(lastNameErr, identityaccess.ErrLastNameTooLong)
	l.EmailTooLong = errors.Is(emailErr, identityaccess.ErrEmailTooLong)
}

type ProfilesTemplateData struct {
	Profile               *identityaccess.Profile
	WatchedMovies         []partymgmt.PartyMovie
	Parties               []partymgmt.Party
	InvitedParties        []partymgmt.Party
	CurrentUserID         int
	NumPages              int
	CurPage               int
	HasEmailError         *bool
	HasPasswordError      *bool
	HasFirstNameError     *bool
	HasLastNameError      *bool
	HasPasswordMatchError *bool
	// HasNewPasswordError is only set on an error, so that the cleared field is never marked valid.
	HasNewPasswordError *bool
	lengthErrors
	web.BaseTemplateData
}

func (h *Handlers) NewProfilesTemplateData(r *http.Request, w http.ResponseWriter, currentPath string) *ProfilesTemplateData {
	return &ProfilesTemplateData{
		BaseTemplateData: h.newBaseTemplateData(r, w, currentPath),
	}
}

func (s *ProfilesTemplateData) InitHasErrorFields() {
	s.HasEmailError = new(bool)
	s.HasPasswordError = new(bool)
	s.HasFirstNameError = new(bool)
	s.HasLastNameError = new(bool)
	s.HasPasswordMatchError = new(bool)
}

func (s *ProfilesTemplateData) SetProfile(profile *identityaccess.Profile) {
	s.Profile = profile
}

func (s *ProfilesTemplateData) SetParties(parties, invitedParties interface{}) {
	if p, ok := parties.([]partymgmt.Party); ok {
		s.Parties = p
	}
	if ip, ok := invitedParties.([]partymgmt.Party); ok {
		s.InvitedParties = ip
	}
}

func (s *ProfilesTemplateData) SetWatchedMovies(movies interface{}) {
	if m, ok := movies.([]partymgmt.PartyMovie); ok {
		s.WatchedMovies = m
	}
}

func (s *ProfilesTemplateData) SetPagination(curPage, numPages int) {
	s.CurPage = curPage
	s.NumPages = numPages
}

func (s *ProfilesTemplateData) GetErrorFields() (email, password, firstName, lastName **bool) {
	return &s.HasEmailError, &s.HasPasswordError, &s.HasFirstNameError, &s.HasLastNameError
}

type SignupTemplateData struct {
	HasEmailError     *bool
	HasPasswordError  *bool
	HasFirstNameError *bool
	HasLastNameError  *bool
	lengthErrors
	web.BaseTemplateData
}

func (s *SignupTemplateData) InitHasErrorFields() {
	s.HasEmailError = new(bool)
	s.HasPasswordError = new(bool)
	s.HasFirstNameError = new(bool)
	s.HasLastNameError = new(bool)
}

func (s *SignupTemplateData) GetErrorFields() (email, password, firstName, lastName **bool) {
	return &s.HasEmailError, &s.HasPasswordError, &s.HasFirstNameError, &s.HasLastNameError
}

func (h *Handlers) NewSignupTemplateData(r *http.Request, w http.ResponseWriter, path string) *SignupTemplateData {
	return &SignupTemplateData{
		BaseTemplateData: h.newBaseTemplateData(r, w, path),
	}
}
