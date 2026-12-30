package http

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"time"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/metrics"
)

// LoginShowHandler displays the login form.
func (h *Handlers) LoginShowHandler(w http.ResponseWriter, r *http.Request) {
	h.renderer.Render(w, r, http.StatusOK, "login/show.gohtml", h.newBaseTemplateData(r, w, "/login"))
}

// LoginHandler processes login form submission and authenticates the user.
func (h *Handlers) LoginHandler(w http.ResponseWriter, r *http.Request) {
	logger := h.logger.With("handler", "LoginHandler")

	var client netip.Prefix
	if h.ClientIPHeader != "" {
		var err error
		client, err = clientNetwork(r.Header, h.ClientIPHeader)
		if err != nil {
			logger.WarnContext(r.Context(), "failed logins are not limited per client for this request",
				slog.String("header", h.ClientIPHeader), slog.Any("reason", err))
		}
	}

	profile, err := h.authenticator.Authenticate(r.Context(), logger, r.PostFormValue("email"), r.PostFormValue("password"), client)
	if err != nil {
		if errors.Is(err, identityaccess.ErrInvalidCredentials) {
			h.flashMessager.SetFocusedErrorFlashMessage(w, r, "Email/Password combination is incorrect")
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}

		var tooManyErr *identityaccess.TooManyFailedLoginsError
		if errors.As(err, &tooManyErr) {
			h.flashMessager.SetFocusedErrorFlashMessage(w, r, tooManyFailedLoginsMessage(tooManyErr))
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}

		h.renderer.ServerError(w, r, fmt.Errorf("failed to authenticate: %w", err))
		return
	}

	// The user may already be logged in, and the new session overwrites the ID of the old one.
	replacedID, err := h.sessionStore.GetSessionIDFromSession(r.Context(), r)
	replacesSession := err == nil

	err = h.setProfileSession(w, r, profile)
	if err != nil {
		h.renderer.ServerError(w, r, err)
		return
	}

	if replacesSession {
		err = h.sessionStore.RevokeSession(r.Context(), replacedID)
		if err != nil {
			logger.ErrorContext(r.Context(), "logged in without revoking the replaced session", slog.Any("error", err))
		}
	}

	http.Redirect(w, r, cmp.Or(h.sessionStore.TakeReturnPath(w, r), "/profile"), http.StatusSeeOther)
}

func tooManyFailedLoginsMessage(err *identityaccess.TooManyFailedLoginsError) string {
	wait := formatWait(err.RetryAfter)
	if err.ByClient {
		return fmt.Sprintf("Too many failed logins from your network. Try again in %s.", wait)
	}
	return fmt.Sprintf("Too many failed attempts for this email. Try again in %s.", wait)
}

// formatWait rounds the wait up to whole minutes, so that a message never promises a retry too early.
func formatWait(wait time.Duration) string {
	if minutes := int(math.Ceil(wait.Minutes())); minutes > 1 {
		return fmt.Sprintf("%d minutes", minutes)
	}
	return "1 minute"
}

// setProfileSession logs the request's session in as the given profile.
func (h *Handlers) setProfileSession(w http.ResponseWriter, r *http.Request, profile *identityaccess.Profile) error {
	return h.sessionStore.SetProfileSessionValues(
		r.Context(), w, r,
		profile.Account.ID, profile.Account.SessionVersion, profile.ID,
		profile.FirstName+" "+profile.LastName, profile.Account.Email,
	)
}

// LogoutHandler logs out the current user.
func (h *Handlers) LogoutHandler(w http.ResponseWriter, r *http.Request) {
	err := h.Logout(w, r)
	if errors.Is(err, ErrSessionNotRevoked) {
		h.logger.ErrorContext(r.Context(), "logged out in the browser only", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "You are logged out in this browser, but we could not fully end your session. If someone else may have had access to it, please change your password.")
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if err != nil {
		h.renderer.ServerError(w, r, err)
		return
	}
	h.flashMessager.SetInfoFlashMessage(w, r, "Successfully logged out.")
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// Logout ends the user's session. When it returns ErrSessionNotRevoked, the user is logged out in this
// browser only.
// This is exported so that other handlers can log out the user programmatically.
func (h *Handlers) Logout(w http.ResponseWriter, r *http.Request) error {
	_, span, labeler := metrics.SpanFromContext(r.Context(), "identityaccess.http.Handlers.Logout")
	defer span.End()

	err := h.sessionStore.Logout(w, r)
	if err != nil {
		labeler.Add(metrics.ErrorOccurredAttribute())
		return fmt.Errorf("failed to logout: %w", err)
	}
	return nil
}
