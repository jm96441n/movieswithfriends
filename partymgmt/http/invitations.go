package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/web"
)

// createInvite handles creating a new invitation for a party.
func (h *Handlers) createInvite(w http.ResponseWriter, r *http.Request, party partyRequest) {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "createInvite")
	defer span.End()
	logger := h.logger.With("handler", "InvitationsHandler")

	partyID := party.idParty()
	email := r.FormValue("email")

	templateData := InviteModalTemplateData{
		PartyID:   partyID,
		Submitted: true,
	}
	alreadyInvited, err := h.invitationsService.CreateInvite(ctx, partyID, email)
	switch {
	case errors.Is(err, identityaccess.ErrEmptyEmail), errors.Is(err, identityaccess.ErrEmailTooLong), errors.Is(err, identityaccess.ErrEmailMalformed),
		errors.Is(err, partymgmt.ErrAlreadyMember):
		templateData.Email = email
		templateData.HasEmailError = new(true)
		templateData.EmailTooLong = errors.Is(err, identityaccess.ErrEmailTooLong)
		templateData.EmailMalformed = errors.Is(err, identityaccess.ErrEmailMalformed)
		templateData.AlreadyMember = errors.Is(err, partymgmt.ErrAlreadyMember)
	case err != nil:
		logger.ErrorContext(ctx, "Failed to create invite", slog.Any("error", err))
		templateData.Email = email
		templateData.CreateErrorMsg = "There was an error inviting this member, try again."
	default:
		logger.InfoContext(ctx, "successfully invited user")
		templateData.InvitedEmail = identityaccess.NormalizeEmail(email)
		templateData.AlreadyInvited = alreadyInvited
	}

	invited, err := h.invitationsService.GetInvitationsForParty(ctx, partyID)
	if err != nil {
		logger.ErrorContext(ctx, "Failed to get invitations", slog.Any("error", err))
		templateData.FetchErrorMsg = "There was an error loading pending invites."
	} else {
		templateData.PendingInvites = invited
	}

	h.renderer.RenderPartial(w, r, http.StatusOK, "parties/partials/invite_modal.gohtml", templateData)
}

// AcceptInviteHandler handles accepting a party invitation.
func (h *Handlers) AcceptInviteHandler(w http.ResponseWriter, r *http.Request) {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "AcceptInviteHandler")
	defer span.End()
	logger := h.logger.With("handler", "InvitationsHandler")

	partyID, err := parseID(r.FormValue("partyID"))
	if err != nil {
		logger.ErrorContext(ctx, "invalid partyID", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error accepting this invite, try again.")
		web.Redirect(w, r, "/parties")
		return
	}

	watcher, err := h.getWatcherFromSession(ctx, r)
	if err != nil {
		h.handleFailedToGetWatcherFromSession(ctx, logger, w, r, err)
		return
	}

	party := h.partyService.NewParty(ctx, partyID, "", 0, 0, 0)

	joined, err := party.AcceptInvite(ctx, logger, watcher.ID)
	if errors.Is(err, partymgmt.ErrInvitationNotFound) {
		logger.WarnContext(ctx, "rejected accept without an invitation", slog.Int("watcher_id", watcher.ID), slog.Int("party_id", partyID))
		h.flashMessager.SetErrorFlashMessage(w, r, "This invitation is no longer available.")
		web.Redirect(w, r, "/parties")
		return
	}
	if err != nil {
		h.renderer.ServerError(w, r, fmt.Errorf("failed to add member %d to party %d: %w", watcher.ID, partyID, err))
		return
	}

	// Accepting again as a member is harmless, but there is nothing new to report.
	if joined {
		h.telemetry.IncreaseInvitationAcceptedCounter(ctx, logger)
		h.notifyPartyOwner(ctx, r, logger, partyID, "accepted your invitation to")
	}

	parties, invites, err := watcher.GetPartiesAndInvitedParties(ctx, h.partyService)
	if err != nil {
		h.renderer.ServerError(w, r, fmt.Errorf("failed to get parties and invites of watcher %d: %w", watcher.ID, err))
		return
	}

	// The profile page reloads its stats and watch history on this event, because both include the new party.
	// Unlike HX-Trigger, this header also works if another answer has replaced the clicked button in the meantime.
	w.Header().Set("HX-Trigger-After-Swap", "InvitationAccepted")

	templateData := h.NewPartiesIndexTemplateData(r, w, "/parties", parties, invites, watcher.ID)
	h.renderer.RenderPartial(w, r, http.StatusOK, "partials/party_list.gohtml", templateData)
	// this should remove the invitation, create the party_member record
	// and then cause a re-render of the parties listing
}

// DeclineInviteHandler handles declining a party invitation.
func (h *Handlers) DeclineInviteHandler(w http.ResponseWriter, r *http.Request) {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "DeclineInviteHandler")
	defer span.End()
	logger := h.logger.With("handler", "InvitationsHandler")

	partyID, err := parseID(r.FormValue("partyID"))
	if err != nil {
		logger.ErrorContext(ctx, "invalid partyID", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error declining this invite, try again.")
		web.Redirect(w, r, "/parties")
		return
	}

	watcher, err := h.getWatcherFromSession(ctx, r)
	if err != nil {
		h.handleFailedToGetWatcherFromSession(ctx, logger, w, r, err)
		return
	}

	party := h.partyService.NewParty(ctx, partyID, "", 0, 0, 0)

	declined, err := party.DeclineInvite(ctx, watcher.ID)
	if err != nil {
		h.renderer.ServerError(w, r, fmt.Errorf("failed to decline invite of watcher %d to party %d: %w", watcher.ID, partyID, err))
		return
	}

	// Without an invitation there is nothing to report, but the user still gets their current list back.
	if declined {
		h.telemetry.IncreaseInvitationDeclinedCounter(ctx, logger)
		h.notifyPartyOwner(ctx, r, logger, partyID, "declined your invitation to")
	}

	parties, invites, err := watcher.GetPartiesAndInvitedParties(ctx, h.partyService)
	if err != nil {
		h.renderer.ServerError(w, r, fmt.Errorf("failed to get parties and invites of watcher %d: %w", watcher.ID, err))
		return
	}

	templateData := h.NewPartiesIndexTemplateData(r, w, "/parties", parties, invites, watcher.ID)
	h.renderer.RenderPartial(w, r, http.StatusOK, "partials/party_list.gohtml", templateData)
}

// notificationTimeout is well below the server's write timeout, so that the browser still gets the response even if the
// database does not respond.
const notificationTimeout = 3 * time.Second

// notificationContext returns the context for a notification about a change that is already committed. The notification has
// to be created even if the browser does not wait for the response, because trying again would not create it.
func notificationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), notificationTimeout)
}

// notifyPartyOwner tells the party owner what the current user did. The action is
// followed by the name of the party. Failures are logged but do not fail the request.
func (h *Handlers) notifyPartyOwner(ctx context.Context, r *http.Request, logger *slog.Logger, partyID int, action string) {
	ctx, cancel := notificationContext(ctx)
	defer cancel()

	idOwner, partyName, err := h.partiesRepository.GetPartyOwnerAndName(ctx, partyID)
	if err != nil {
		logger.ErrorContext(ctx, "failed to get party owner for notification", slog.Any("error", err))
		return
	}

	actorName, _ := r.Context().Value(web.FullNameContextKey).(string)
	if actorName == "" {
		actorName = "Someone"
	}

	err = h.notificationsService.CreateNotification(ctx, idOwner, fmt.Sprintf("%s %s %s", actorName, action, partyName))
	if err != nil {
		logger.ErrorContext(ctx, "failed to create owner notification", slog.Any("error", err))
	}
}
