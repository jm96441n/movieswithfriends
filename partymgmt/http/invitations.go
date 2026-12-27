package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/web"
)

// CreateInviteHandler handles creating a new invitation for a party.
func (h *Handlers) CreateInviteHandler(w http.ResponseWriter, r *http.Request) {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "CreateInviteHandler")
	defer span.End()
	logger := h.logger.With("handler", "InvitationsHandler")

	partyID, email, err := parseInviteForm(r)
	if err != nil {
		logger.ErrorContext(ctx, "Failed to parse form", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error inviting this user, try again.")
		w.Header().Set("HX-Redirect", "/parties")
		return
	}

	templateData := InviteModalTemplateData{
		PartyID:   partyID,
		ShowModal: true,
	}
	err = h.invitationsService.CreateInvite(ctx, h.watcherService, partyID, email)
	if err != nil {
		logger.ErrorContext(ctx, "Failed to create invite", slog.Any("error", err))
		templateData.CreateErrorMsg = "There was an error inviting this member, try again."
	}

	invited, err := h.invitationsService.GetInvitationsForParty(ctx, partyID)
	if err != nil {
		logger.ErrorContext(ctx, "Failed to get invitations", slog.Any("error", err))
		templateData.FetchErrorMsg = "There was an error loading pending invites."
	} else {
		templateData.PendingInvites = invited
	}

	logger.InfoContext(ctx, "successfully invited user")

	h.renderer.RenderPartial(w, r, http.StatusOK, "parties/partials/invite_modal.gohtml", templateData)
}

// AcceptInviteHandler handles accepting a party invitation.
func (h *Handlers) AcceptInviteHandler(w http.ResponseWriter, r *http.Request) {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "AcceptInviteHandler")
	defer span.End()
	logger := h.logger.With("handler", "InvitationsHandler")

	err := r.ParseForm()
	if err != nil {
		logger.ErrorContext(ctx, "Failed to parse form", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error accepting this invite, try again.")
		http.Redirect(w, r, "/parties", http.StatusInternalServerError)
		return
	}

	partyID, err := strconv.Atoi(r.FormValue("partyID"))
	if err != nil {
		logger.ErrorContext(ctx, "failed to convert partyID to int", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error accepting this invite, try again.")
		http.Redirect(w, r, "/parties", http.StatusBadRequest)
		return
	}

	if partyID == 0 {
		logger.ErrorContext(ctx, "invalid partyID", slog.Int("partyID", 0))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error accepting this invite, try again.")
		http.Redirect(w, r, "/parties", http.StatusBadRequest)
		return
	}

	watcher, err := h.getWatcherFromSession(ctx, r)
	if err != nil {
		logger.ErrorContext(ctx, "failed to get watcher from session", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error accepting this invite, try again.")
		http.Redirect(w, r, "/parties", http.StatusBadRequest)
		return
	}

	party := h.partyService.NewParty(ctx, partyID, "", 0, 0, 0)

	joined, err := party.AcceptInvite(ctx, logger, watcher.ID)
	if errors.Is(err, partymgmt.ErrInvitationNotFound) {
		logger.WarnContext(ctx, "rejected accept without an invitation", slog.Int("watcher_id", watcher.ID), slog.Int("party_id", partyID))
		h.flashMessager.SetErrorFlashMessage(w, r, "This invitation is no longer available.")
		if r.Header.Get("HX-Request") != "" {
			w.Header().Set("HX-Redirect", "/parties")
			return
		}
		http.Redirect(w, r, "/parties", http.StatusSeeOther)
		return
	}
	if err != nil {
		logger.ErrorContext(ctx, "failed to add member to party", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error accepting this invite, try again.")
		http.Redirect(w, r, "/parties", http.StatusBadRequest)
		return
	}

	// Accepting again as a member is harmless, but there is nothing new to report.
	if joined {
		h.telemetry.IncreseInvitationAcceptedCounter(ctx, logger)
		h.notifyPartyOwner(ctx, r, logger, partyID, "accepted")
	}

	parties, invites, err := watcher.GetPartiesAndInvitedParties(ctx, h.partyService)
	if err != nil {
		logger.ErrorContext(ctx, "failed to get parties and invites", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an issue getting your parties, try again.")
		http.Redirect(w, r, "/profile", http.StatusBadRequest)
		return
	}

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

	partyID, err := strconv.Atoi(r.FormValue("partyID"))
	if err != nil || partyID == 0 {
		logger.ErrorContext(ctx, "invalid partyID", slog.Any("error", err), slog.String("partyID", r.FormValue("partyID")))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error declining this invite, try again.")
		http.Redirect(w, r, "/parties", http.StatusBadRequest)
		return
	}

	watcher, err := h.getWatcherFromSession(ctx, r)
	if err != nil {
		logger.ErrorContext(ctx, "failed to get watcher from session", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error declining this invite, try again.")
		http.Redirect(w, r, "/parties", http.StatusBadRequest)
		return
	}

	party := h.partyService.NewParty(ctx, partyID, "", 0, 0, 0)

	declined, err := party.DeclineInvite(ctx, logger, watcher.ID)
	if err != nil {
		logger.ErrorContext(ctx, "failed to decline invite", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error declining this invite, try again.")
		http.Redirect(w, r, "/parties", http.StatusBadRequest)
		return
	}

	// Without an invitation there is nothing to report, but the user still gets their current list back.
	if declined {
		h.telemetry.IncreaseInvitationDeclinedCounter(ctx, logger)
		h.notifyPartyOwner(ctx, r, logger, partyID, "declined")
	}

	parties, invites, err := watcher.GetPartiesAndInvitedParties(ctx, h.partyService)
	if err != nil {
		logger.ErrorContext(ctx, "failed to get parties and invites", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an issue getting your parties, try again.")
		http.Redirect(w, r, "/profile", http.StatusBadRequest)
		return
	}

	templateData := h.NewPartiesIndexTemplateData(r, w, "/parties", parties, invites, watcher.ID)
	h.renderer.RenderPartial(w, r, http.StatusOK, "partials/party_list.gohtml", templateData)
}

// notifyPartyOwner notifies the party owner that the current user accepted or
// declined their invite. Failures are logged but do not fail the request.
func (h *Handlers) notifyPartyOwner(ctx context.Context, r *http.Request, logger *slog.Logger, partyID int, action string) {
	idOwner, partyName, err := h.partiesRepository.GetPartyOwnerAndName(ctx, partyID)
	if err != nil {
		logger.ErrorContext(ctx, "failed to get party owner for notification", slog.Any("error", err))
		return
	}

	actorName, _ := r.Context().Value(web.FullNameContextKey).(string)
	if actorName == "" {
		actorName = "Someone"
	}

	err = h.notificationsService.CreateNotification(ctx, idOwner, fmt.Sprintf("%s %s your invitation to %s", actorName, action, partyName))
	if err != nil {
		logger.ErrorContext(ctx, "failed to create owner notification", slog.Any("error", err))
	}
}

// parseInviteForm is a helper function to parse the invite form data.
func parseInviteForm(r *http.Request) (int, string, error) {
	err := r.ParseForm()
	if err != nil {
		return 0, "", err
	}

	partyID, err := strconv.Atoi(r.FormValue("partyID"))
	if err != nil {
		return 0, "", err
	}

	email := r.FormValue("email")

	return partyID, email, nil
}
