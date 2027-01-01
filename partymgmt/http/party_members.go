package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/web"
)

// Accepting an invitation and joining with an invite link also change the members, see invitations.go and invite_links.go.

// removeMember handles the owner removing a member on the party settings page.
func (h *Handlers) removeMember(w http.ResponseWriter, r *http.Request, party partyRequest) {
	ctx := r.Context()
	idParty := party.idParty()

	idMember, err := parseID(r.PathValue("member_id"))
	if err != nil {
		h.renderNotFound(w, r)
		return
	}
	logger := h.logger.With("handler", "removeMember", "party_id", idParty, "watcher_id", idMember)
	settingsPath := partyPath(idParty) + "/edit"

	removed, err := h.partyService.RemoveMember(ctx, idParty, idMember)
	switch {
	case errors.Is(err, partymgmt.ErrOwnerCannotLeave):
		logger.WarnContext(ctx, "rejected removing the owner of a party")
		h.renderer.ClientError(w, r, http.StatusForbidden, "the owner cannot be removed")
		return
	case errors.Is(err, partymgmt.ErrNotAMember):
		// The settings page may be outdated.
		logger.WarnContext(ctx, "rejected removing somebody who is not in the party")
		msg := "This person is no longer in the party."
		if h.hasInviteLink(ctx, logger, idParty) {
			msg += " The invite link still works, so they could join again with it. To make it stop working, choose Invite on the party page and then Reset Link."
		}
		h.flashMessager.SetErrorFlashMessage(w, r, msg)
		web.Redirect(w, r, settingsPath)
		return
	case err != nil:
		h.renderer.ServerError(w, r, err)
		return
	}
	logger.InfoContext(ctx, "removed member from party")

	// The member is already removed, so a failure here does not fail the request.
	notificationCtx, cancel := notificationContext(ctx)
	defer cancel()
	err = h.notificationsService.CreateNotification(notificationCtx, idMember, "You were removed from "+removed.PartyName)
	if err != nil {
		logger.ErrorContext(ctx, "failed to create notification for removed member", slog.Any("error", err))
	}

	msg := fmt.Sprintf("%s %s was removed from the party.", removed.FirstName, removed.LastName)
	if removed.InviteLinkDisabled {
		msg += " The old invite link no longer works."
	}
	h.flashMessager.SetInfoFlashMessage(w, r, msg)
	web.Redirect(w, r, settingsPath)
}

// leaveParty handles a member leaving the party.
func (h *Handlers) leaveParty(w http.ResponseWriter, r *http.Request, party partyRequest) {
	ctx := r.Context()
	idParty := party.idParty()
	logger := h.logger.With("handler", "leaveParty", "party_id", idParty, "watcher_id", party.idWatcher)

	left, err := h.partyService.LeaveParty(ctx, party.idWatcher, idParty)
	switch {
	case errors.Is(err, partymgmt.ErrOwnerCannotLeave):
		logger.WarnContext(ctx, "rejected the owner leaving their party")
		h.renderer.ClientError(w, r, http.StatusForbidden, "the owner cannot leave the party")
		return
	case errors.Is(err, partymgmt.ErrNotAMember):
		// They left in another tab or were removed since the access check. A notification tells them about a removal.
		logger.WarnContext(ctx, "rejected leaving a party by somebody who is not in it")
		web.Redirect(w, r, "/parties")
		return
	case err != nil:
		h.renderer.ServerError(w, r, err)
		return
	}
	logger.InfoContext(ctx, "member left party")

	h.flashMessager.SetInfoFlashMessage(w, r, fmt.Sprintf("You left %s.", left.PartyName))
	h.notifyPartyOwner(ctx, r, logger, idParty, "left")
	web.Redirect(w, r, "/parties")
}

// hasInviteLink reports whether the party has an invite link. It logs a failure and then returns false.
func (h *Handlers) hasInviteLink(ctx context.Context, logger *slog.Logger, idParty int) bool {
	token, err := h.partyService.GetInviteToken(ctx, idParty)
	if err != nil {
		logger.ErrorContext(ctx, "failed to check for an invite link", slog.Any("error", err))
		return false
	}
	return token != ""
}
