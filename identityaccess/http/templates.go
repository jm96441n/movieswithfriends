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

func (lengthErrors) MaxPasswordBytes() int { return identityaccess.MaxPasswordBytes }

func (l *lengthErrors) setLengthErrors(firstNameErr, lastNameErr, emailErr error) {
	l.FirstNameTooLong = errors.Is(firstNameErr, identityaccess.ErrFirstNameTooLong)
	l.LastNameTooLong = errors.Is(lastNameErr, identityaccess.ErrLastNameTooLong)
	l.EmailTooLong = errors.Is(emailErr, identityaccess.ErrEmailTooLong)
}

type ProfilesTemplateData struct {
	Profile           *identityaccess.Profile
	WatchedMovies     []partymgmt.PartyMovie
	Parties           []partymgmt.Party
	InvitedParties    []partymgmt.Party
	CurrentUserID     int
	NumPages          int
	CurPage           int
	HasFirstNameError *bool
	HasLastNameError  *bool
	// The fields below are only set on an error, so that the form never marks them valid: passwords are cleared, and
	// whether the email is in use is only known once everything else is right.
	HasEmailError         *bool
	HasPasswordError      *bool
	HasNewPasswordError   *bool
	HasPasswordMatchError *bool
	// EmailInUse, EmailMalformed and CurrentPasswordMissing choose the message shown for the field.
	EmailInUse             bool
	EmailMalformed         bool
	CurrentPasswordMissing bool
	// CurrentPasswordWait is how long the current password is refused after too many incorrect ones, or empty.
	CurrentPasswordWait string
	// NewPasswordCleared is set when a rejected form had a new password without an error of its own. The field is empty
	// again, and saving it like that would leave the password unchanged.
	NewPasswordCleared bool
	lengthErrors
	web.BaseTemplateData
}

func (h *Handlers) NewProfilesTemplateData(r *http.Request, w http.ResponseWriter, currentPath string) *ProfilesTemplateData {
	return &ProfilesTemplateData{
		BaseTemplateData: h.newBaseTemplateData(r, w, currentPath),
	}
}

func (s *ProfilesTemplateData) InitHasErrorFields() {
	s.HasFirstNameError = new(bool)
	s.HasLastNameError = new(bool)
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

type SignupTemplateData struct {
	// FirstName, LastName and Email are the submitted values, kept so that a rejected form can be corrected.
	FirstName         string
	LastName          string
	Email             string
	HasEmailError     *bool
	HasFirstNameError *bool
	HasLastNameError  *bool
	// HasPasswordError is only set on an error, so that the cleared field is never marked valid.
	HasPasswordError *bool
	// EmailInUse chooses the message shown for the email field.
	EmailInUse bool
	lengthErrors
	web.BaseTemplateData
}

// setSubmitted fills in the form with the submitted values, except for the password, which must not be sent back.
func (s *SignupTemplateData) setSubmitted(req identityaccess.SignupReq) {
	s.FirstName = req.FirstName
	s.LastName = req.LastName
	s.Email = req.Email
}

func (s *SignupTemplateData) InitHasErrorFields() {
	s.HasEmailError = new(bool)
	s.HasFirstNameError = new(bool)
	s.HasLastNameError = new(bool)
}

func (h *Handlers) NewSignupTemplateData(r *http.Request, w http.ResponseWriter, path string) *SignupTemplateData {
	return &SignupTemplateData{
		BaseTemplateData: h.newBaseTemplateData(r, w, path),
	}
}
