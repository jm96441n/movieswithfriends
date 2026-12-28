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

// signUpTimeout covers hashing the password as well as the database work. Hashing is deliberately slow, and slower still
// when signups compete for the CPU. It is below the server's write timeout, so that a signup that does run out of time
// still gets an error page.
const signUpTimeout = 5 * time.Second

// SignUpShowHandler displays the signup form.
func (h *Handlers) SignUpShowHandler(w http.ResponseWriter, r *http.Request) {
	data := h.NewSignupTemplateData(r, w, "/signup")
	h.renderer.Render(w, r, http.StatusOK, "signup/show.gohtml", data)
}

// SignUpHandler processes the signup form submission.
func (h *Handlers) SignUpHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), signUpTimeout)
	r = r.WithContext(ctx)
	logger := h.logger.With("handler", "SignUpHandler")

	defer cancel()
	defer r.Body.Close()

	req, err := parseSignUpForm(r)
	if err != nil {
		// ServerError logs the error.
		h.renderer.ServerError(w, r, fmt.Errorf("failed to parse signup form: %w", err))
		return
	}

	profile, err := h.profileService.CreateProfile(ctx, logger, req)
	if err != nil {
		var signupErr *identityaccess.SignupValidationError

		if errors.Is(err, identityaccess.ErrAccountExists) {
			h.flashMessager.SetErrorFlashMessage(w, r, "An account exists with this email. Try logging in or resetting your password.")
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
func parseSignUpForm(r *http.Request) (identityaccess.SignupReq, error) {
	err := r.ParseForm()
	if err != nil {
		return identityaccess.SignupReq{}, err
	}

	return identityaccess.SignupReq{
		Email:     r.PostFormValue("email"),
		Password:  r.PostFormValue("password"),
		FirstName: r.PostFormValue("firstName"),
		LastName:  r.PostFormValue("lastName"),
	}, nil
}
