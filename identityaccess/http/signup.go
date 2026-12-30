package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jm96441n/movieswithfriends/identityaccess"
)

// defaultSignUpTimeout covers hashing the password as well as the database work. Hashing is deliberately slow, and may first
// wait for that of others for up to maxPasswordCheckWait in identityaccess/login.go, so this leaves some time after the
// longest wait. It is below the server's write timeout, so that a signup that does run out of time still gets an error page.
const defaultSignUpTimeout = 7 * time.Second

// SignUpShowHandler displays the signup form.
func (h *Handlers) SignUpShowHandler(w http.ResponseWriter, r *http.Request) {
	data := h.NewSignupTemplateData(r, w, "/signup")
	h.renderer.Render(w, r, http.StatusOK, "signup/show.gohtml", data)
}

// SignUpHandler processes the signup form submission.
func (h *Handlers) SignUpHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), h.SignUpTimeout)
	r = r.WithContext(ctx)
	logger := h.logger.With("handler", "SignUpHandler")

	defer cancel()
	defer r.Body.Close()

	req := parseSignUpForm(r)
	profile, err := h.profileService.CreateProfile(ctx, logger, req, h.clientNetwork(r, logger))
	if err != nil {
		var tooManyErr *identityaccess.TooManySignupsError
		if errors.As(err, &tooManyErr) {
			// No field is wrong, so the message gets the focus and no field is marked.
			h.flashMessager.SetFocusedErrorFlashMessage(w, r, fmt.Sprintf("Too many signups from your network. Try again in %s.", formatWait(tooManyErr.RetryAfter)))
			data := h.NewSignupTemplateData(r, w, "/signup")
			data.setSubmitted(req)
			h.renderer.Render(w, r, http.StatusBadRequest, "signup/show.gohtml", data)
			return
		}

		var signupErr *identityaccess.SignupValidationError

		if errors.Is(err, identityaccess.ErrAccountExists) {
			h.flashMessager.SetErrorFlashMessage(w, r, "An account exists with this email. Try logging in.")
			signupErr = &identityaccess.SignupValidationError{EmailError: err}
		} else if !errors.As(err, &signupErr) {
			h.renderer.ServerError(w, r, fmt.Errorf("failed to sign up: %w", err))
			return
		}

		data := h.NewSignupTemplateData(r, w, "/signup")
		data.setSubmitted(req)
		data.InitHasErrorFields()
		data.setLengthErrors(signupErr.FirstNameError, signupErr.LastNameError, signupErr.EmailError)
		data.EmailInUse = errors.Is(signupErr.EmailError, identityaccess.ErrAccountExists)

		if signupErr.EmailError != nil {
			*data.HasEmailError = true
		}
		if signupErr.PasswordError != nil {
			data.HasPasswordError = new(true)
		}
		if signupErr.FirstNameError != nil {
			*data.HasFirstNameError = true
		}
		if signupErr.LastNameError != nil {
			*data.HasLastNameError = true
		}

		h.renderer.Render(w, r, http.StatusBadRequest, "signup/show.gohtml", data)
		return
	}

	logger.DebugContext(ctx, "seeting flash message")
	h.flashMessager.SetInfoFlashMessage(w, r, "Successfully signed up! Please log in.")

	h.telemetry.IncreaseUserRegisteredCounter(ctx, logger)

	logger.DebugContext(ctx, "successfully signed up user", slog.Int("profileID", profile.ID))
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// parseSignUpForm extracts signup data from the HTTP request form.
func parseSignUpForm(r *http.Request) identityaccess.SignupReq {
	return identityaccess.SignupReq{
		Email:     r.PostFormValue("email"),
		Password:  r.PostFormValue("password"),
		FirstName: r.PostFormValue("firstName"),
		LastName:  r.PostFormValue("lastName"),
	}
}
