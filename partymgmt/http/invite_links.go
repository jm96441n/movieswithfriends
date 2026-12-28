package http

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/web"
)

// inviteLinkPath returns the path of an invite link. The token is in the query, because spans and logs contain the path of a
// request but not its query.
func inviteLinkPath(token string) string {
	return "/join?" + url.Values{"token": {token}}.Encode()
}

// createInviteLink shows the owner the party's invite link, and creates it first if there is none.
func (h *Handlers) createInviteLink(w http.ResponseWriter, r *http.Request, party partyRequest) {
	token, err := h.partyService.CreateInviteToken(r.Context(), party.idParty())
	h.renderInviteLink(w, r, party, inviteLinkTemplateData{Token: token}, err)
}

// resetInviteLink replaces the party's invite link, so that the old one stops working.
func (h *Handlers) resetInviteLink(w http.ResponseWriter, r *http.Request, party partyRequest) {
	token, err := h.partyService.ResetInviteToken(r.Context(), party.idParty())
	h.renderInviteLink(w, r, party, inviteLinkTemplateData{Token: token, WasReset: true}, err)
}

func (h *Handlers) renderInviteLink(w http.ResponseWriter, r *http.Request, party partyRequest, data inviteLinkTemplateData, err error) {
	if err != nil {
		h.renderer.ServerError(w, r, err)
		return
	}
	data.PartyID = party.idParty()
	h.renderer.RenderPartial(w, r, http.StatusOK, "parties/partials/invite_link.gohtml", data)
}

// ShowInviteLinkHandler handles an opened invite link. It never joins, because link previews and other sites can open links
// too. Someone who is logged out sees the party's name and comes back here after logging in.
func (h *Handlers) ShowInviteLinkHandler(w http.ResponseWriter, r *http.Request) {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "ShowInviteLinkHandler")
	defer span.End()
	logger := h.logger.With("handler", "ShowInviteLinkHandler")

	token := r.FormValue("token")
	party, ok := h.partyOfInviteLink(ctx, w, r, token)
	if !ok {
		return
	}

	if web.IsAuthenticated(ctx) {
		watcher, err := h.getWatcherFromSession(ctx, r)
		if err != nil {
			h.handleFailedToGetWatcherFromSession(ctx, logger, w, r, err)
			return
		}

		err = h.partyService.RequireMember(ctx, watcher.ID, party.ID)
		if err == nil {
			web.Redirect(w, r, partyPath(party.ID))
			return
		}
		if !errors.Is(err, partymgmt.ErrPartyNotFound) {
			h.renderer.ServerError(w, r, err)
			return
		}
	} else if err := h.sessionStore.SetReturnPath(w, r, inviteLinkPath(token)); err != nil {
		// The page still works, but the person has to open the link again after logging in.
		logger.ErrorContext(ctx, "failed to remember the invite link", slog.Any("error", err))
	}

	h.renderer.Render(w, r, http.StatusOK, "join/show.gohtml", joinTemplateData{
		PartyName:        party.Name,
		Token:            token,
		BaseTemplateData: h.newBaseTemplateData(r, w, "/parties"),
	})
}

// JoinByInviteLinkHandler handles the button on the page of an invite link.
func (h *Handlers) JoinByInviteLinkHandler(w http.ResponseWriter, r *http.Request) {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "JoinByInviteLinkHandler")
	defer span.End()
	logger := h.logger.With("handler", "JoinByInviteLinkHandler")

	token := r.PostFormValue("token")
	if !web.IsAuthenticated(ctx) {
		// The login ended while the page was open. The page of the link brings the person back after logging in.
		if _, ok := h.partyOfInviteLink(ctx, w, r, token); ok {
			web.Redirect(w, r, inviteLinkPath(token))
		}
		return
	}

	watcher, err := h.getWatcherFromSession(ctx, r)
	if err != nil {
		h.handleFailedToGetWatcherFromSession(ctx, logger, w, r, err)
		return
	}

	party, joined, err := h.partyService.JoinByInviteToken(ctx, watcher.ID, token)
	if err != nil {
		h.handleInviteLinkError(w, r, err)
		return
	}

	if joined {
		h.telemetry.IncreaseInvitationAcceptedCounter(ctx, logger)
		h.notifyPartyOwner(ctx, r, logger, party.ID, "used your invite link to join")
		h.flashMessager.SetInfoFlashMessage(w, r, "You joined "+party.Name+"!")
	}
	web.Redirect(w, r, partyPath(party.ID))
}

// partyOfInviteLink returns the party that the token belongs to. When it returns false, the response has been written.
func (h *Handlers) partyOfInviteLink(ctx context.Context, w http.ResponseWriter, r *http.Request, token string) (partymgmt.Party, bool) {
	party, err := h.partyService.GetPartyByInviteToken(ctx, token)
	if err != nil {
		h.handleInviteLinkError(w, r, err)
		return partymgmt.Party{}, false
	}
	return party, true
}

func (h *Handlers) handleInviteLinkError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, partymgmt.ErrInviteLinkNotFound) {
		h.renderer.Render(w, r, http.StatusNotFound, "join/not_found.gohtml", h.newBaseTemplateData(r, w, "/parties"))
		return
	}
	h.renderer.ServerError(w, r, err)
}

// keepInviteLinkPrivate stops the browser from telling other sites the address of the page, and from storing the page, which
// keepPrivatePagesOutOfCaches in web only does for logged in users. The policy is not no-referrer, because browsers then
// send "Origin: null" with the form, which the cross-origin protection rejects unless they also send Sec-Fetch-Site.
func keepInviteLinkPrivate(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Cache-Control", "no-store")
		next(w, r)
	}
}
