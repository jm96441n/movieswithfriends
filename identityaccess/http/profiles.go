package http

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/web"
)

// ProfileShowHandler displays the user's profile page with their parties and watch history.
func (h *Handlers) ProfileShowHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	logger := h.logger.With("handler", "ProfileShowHandler")
	logger.DebugContext(ctx, "getting profile info")

	profileID, err := h.sessionStore.GetProfileIDFromSession(ctx, r)
	if err != nil {
		h.handleFailedToLoadProfile(w, r, logger, err)
		return
	}

	pageData, err := h.profileAggregatorService.GetProfilePageData(ctx, profileID)
	if err != nil {
		h.handleFailedToLoadProfile(w, r, logger, fmt.Errorf("failed to load profile %d: %w", profileID, err))
		return
	}

	// Get profile-specific template data
	templateData := h.NewProfilesTemplateData(r, w, "/profile")
	templateData.SetProfile(pageData.Profile)
	templateData.SetParties(pageData.Parties, pageData.InvitedParties)
	templateData.CurrentUserID = profileID
	templateData.SetWatchedMovies(pageData.WatchedMovies)
	templateData.SetPagination(pageData.CurPage, pageData.NumPages)

	logger.InfoContext(ctx, "successfully loaded profile info")
	h.renderer.Render(w, r, http.StatusOK, "profiles/show.gohtml", templateData)
}

// ProfileEditPageHandler displays the profile edit form.
func (h *Handlers) ProfileEditPageHandler(w http.ResponseWriter, r *http.Request) {
	logger := h.logger.With("handler", "ProfileEditPageHandler")

	profile, err := h.getProfileFromSession(r)
	if err != nil {
		h.handleFailedToLoadProfile(w, r, logger, err)
		return
	}

	templateData := h.NewProfilesTemplateData(r, w, "/profile")
	templateData.SetProfile(profile)
	h.renderer.Render(w, r, http.StatusOK, "profiles/edit.gohtml", templateData)
}

// ProfileEditHandler processes profile edit form submission.
func (h *Handlers) ProfileEditHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	logger := h.logger.With("handler", "ProfileEditHandler")

	profile, err := h.getProfileFromSession(r)
	if err != nil {
		h.handleFailedToLoadProfile(w, r, logger, err)
		return
	}

	req := parseEditProfileForm(r)

	logger.InfoContext(ctx, "req to update profile", slog.Int("profileID", profile.ID))

	err = profile.Update(ctx, logger, req)
	if err != nil {
		var editErr *identityaccess.ProfileEditValidationError

		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error editing your profile, please try again")

		// Keep the submitted values in the form so the user does not have to enter their edits again.
		submitted := *profile
		submitted.FirstName = req.FirstName
		submitted.LastName = req.LastName
		submitted.Account.Email = req.Email

		templateData := h.NewProfilesTemplateData(r, w, "/profile")
		templateData.SetProfile(&submitted)
		templateData.NewPasswordCleared = req.NewPassword != ""

		// Update has already logged unexpected errors, so only the status is chosen here.
		status := http.StatusInternalServerError
		if errors.As(err, &editErr) {
			status = http.StatusBadRequest

			templateData.InitHasErrorFields()
			templateData.setLengthErrors(editErr.FirstNameError, editErr.LastNameError, editErr.EmailError)
			templateData.EmailInUse = errors.Is(editErr.EmailError, identityaccess.ErrEmailInUse)
			templateData.EmailMalformed = errors.Is(editErr.EmailError, identityaccess.ErrEmailMalformed)
			templateData.CurrentPasswordMissing = errors.Is(editErr.PasswordError, identityaccess.ErrCurrentPasswordIsRequired)

			if editErr.EmailError != nil {
				templateData.HasEmailError = new(true)
			}

			if editErr.PasswordError != nil {
				templateData.HasPasswordError = new(true)
			}

			var tooManyErr *identityaccess.TooManyIncorrectPasswordsError
			if errors.As(editErr.PasswordError, &tooManyErr) {
				templateData.CurrentPasswordWait = formatWait(tooManyErr.RetryAfter)
			}

			if editErr.NewPasswordError != nil {
				templateData.HasNewPasswordError = new(true)
				templateData.NewPasswordCleared = false
			}

			if editErr.NewPasswordMatchError != nil {
				templateData.HasPasswordMatchError = new(true)
			}

			if editErr.FirstNameError != nil {
				*templateData.HasFirstNameError = true
			}

			if editErr.LastNameError != nil {
				*templateData.HasLastNameError = true
			}
		}

		h.renderer.Render(w, r, status, "profiles/edit.gohtml", templateData)
		return

	}

	// Changing the password ends every session of the account, so renew the one that made the change.
	if req.NewPassword != "" {
		err = h.setProfileSession(w, r, profile)
		if err != nil {
			h.renderer.ServerError(w, r, fmt.Errorf("failed to renew session of profile %d: %w", profile.ID, err))
			return
		}
	}

	h.flashMessager.SetInfoFlashMessage(w, r, "Edited your profile!")
	http.Redirect(w, r, "/profile", http.StatusSeeOther)
}

// GetPaginatedWatchHistoryHandler returns a page of the user's watch history for htmx to put in the profile page. A page
// past the last one gets the last one, because the history may have become shorter since the links were rendered.
func (h *Handlers) GetPaginatedWatchHistoryHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	logger := h.logger.With("handler", "GetPaginatedWatchHistoryHandler")
	logger.DebugContext(ctx, "getting paginated movies list")

	page := r.FormValue("page")

	if page == "" {
		page = "1"
	}

	pageNum, err := strconv.Atoi(page)
	if err != nil || pageNum < 1 {
		h.renderer.ClientError(w, r, http.StatusBadRequest, "invalid page")
		return
	}

	// The list is only part of a page, so somebody who opens its URL gets the page it belongs to.
	if !web.WantsFragment(w, r) {
		web.Redirect(w, r, "/profile")
		return
	}

	profileID, err := h.sessionStore.GetProfileIDFromSession(ctx, r)
	if err != nil {
		h.renderer.ServerError(w, r, err)
		return
	}

	movieData, err := h.profileAggregatorService.GetWatchPaginatedHistory(ctx, profileID, pageNum)
	if err != nil {
		h.renderer.ServerError(w, r, fmt.Errorf("failed to load watch history of profile %d: %w", profileID, err))
		return
	}

	templateData := h.NewProfilesTemplateData(r, w, "/profile")
	templateData.SetWatchedMovies(movieData.WatchedMovies)
	templateData.SetPagination(movieData.CurPage, movieData.NumPages)
	h.renderer.RenderPartial(w, r, http.StatusOK, "profiles/partials/watch_list.gohtml", templateData)
}

// parseEditProfileForm parses the profile edit form data.
func parseEditProfileForm(r *http.Request) identityaccess.ProfileUpdateReq {
	return identityaccess.ProfileUpdateReq{
		FirstName:               r.PostFormValue("firstName"),
		LastName:                r.PostFormValue("lastName"),
		Email:                   r.PostFormValue("email"),
		CurrentPassword:         r.PostFormValue("currentPassword"),
		NewPassword:             r.PostFormValue("newPassword"),
		NewPasswordConfirmation: r.PostFormValue("confirmPassword"),
	}
}

// handleFailedToLoadProfile logs the user out and sends them to the login page when their profile does not exist. Logging
// in again does not help with any other error, so those are server errors. Each error is logged once, so err must name the
// profile if its ID is known.
func (h *Handlers) handleFailedToLoadProfile(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	ctx := r.Context()
	if !errors.Is(err, store.ErrNoRecord) && !errors.Is(err, web.ErrFailedToGetProfileIDFromSession) && !errors.Is(err, web.ErrUndecodableSession) {
		h.renderer.ServerError(w, r, err)
		return
	}

	// Logging out logs why a cookie could not be decoded.
	if !errors.Is(err, web.ErrUndecodableSession) {
		logger.ErrorContext(ctx, "session has no usable profile, logging user out", slog.Any("error", err))
	}

	if err := h.Logout(w, r); err != nil {
		logger.ErrorContext(ctx, "failed to log user out", slog.Any("error", err))
	}

	// Logging out clears the session, so the flash message has to be set afterwards.
	h.flashMessager.SetErrorFlashMessage(w, r, "There was an error loading your profile, please try logging in again")
	web.Redirect(w, r, "/login")
}

// getProfileFromSession retrieves the profile from the session. Its error names the profile if the session has one.
func (h *Handlers) getProfileFromSession(r *http.Request) (*identityaccess.Profile, error) {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "identityaccess.http.Handlers.getProfileFromSession")
	defer span.End()
	profileID, err := h.sessionStore.GetProfileIDFromSession(ctx, r)
	if err != nil {
		return nil, err
	}

	profile, err := h.profileService.GetProfileByID(ctx, profileID)
	if err != nil {
		return nil, fmt.Errorf("failed to load profile %d: %w", profileID, err)
	}

	return profile, nil
}
