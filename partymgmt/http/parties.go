package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/web"
)

// NewPartyHandler handles the new party form page.
func (h *Handlers) NewPartyHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	logger := h.logger.With("handler", "NewPartyHandler")
	logger.InfoContext(ctx, "calling NewPartyHandler")
	h.renderer.Render(w, r, http.StatusOK, "parties/new.gohtml", h.newPartyNewTemplateData(r, w, ""))
}

// editParty handles the party settings page.
func (h *Handlers) editParty(w http.ResponseWriter, r *http.Request, req partyRequest) {
	party, err := h.partiesRepository.GetPartyByID(r.Context(), req.idParty())
	if err != nil {
		h.renderer.ServerError(w, r, fmt.Errorf("failed to get party %d: %w", req.idParty(), err))
		return
	}

	members, err := h.getPartyMembers(r.Context(), party.ID)
	if err != nil {
		h.renderer.ServerError(w, r, err)
		return
	}

	h.renderer.Render(w, r, http.StatusOK, "parties/edit.gohtml", h.newPartyEditTemplateData(r, w, req, party.Name, members))
}

// getPartyMembers returns the members for the party settings page.
func (h *Handlers) getPartyMembers(ctx context.Context, idParty int) ([]partymgmt.PartyMember, error) {
	party := h.partyService.NewParty(ctx, idParty, "", 0, 0, 0)
	err := party.GetPartyMembers(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get members of party %d: %w", idParty, err)
	}
	return party.Members, nil
}

// updateParty handles the form on the party settings page.
func (h *Handlers) updateParty(w http.ResponseWriter, r *http.Request, req partyRequest) {
	id := req.idParty()
	name := r.FormValue("partyName")

	err := h.partyService.RenameParty(r.Context(), id, name)
	switch {
	case errors.Is(err, partymgmt.ErrPartyNameRequired), errors.Is(err, partymgmt.ErrPartyNameTooLong):
		members, membersErr := h.getPartyMembers(r.Context(), id)
		if membersErr != nil {
			h.renderer.ServerError(w, r, membersErr)
			return
		}
		templateData := h.newPartyEditTemplateData(r, w, req, name, members)
		templateData.setError(err)
		h.renderer.Render(w, r, http.StatusBadRequest, "parties/edit.gohtml", templateData)
		return
	case errors.Is(err, partymgmt.ErrPartyNotFound):
		h.renderNotFound(w, r)
		return
	case err != nil:
		h.renderer.ServerError(w, r, err)
		return
	}

	h.flashMessager.SetInfoFlashMessage(w, r, "Party successfully renamed!")
	web.Redirect(w, r, fmt.Sprintf("/parties/%d", id))
}

// CreatePartyHandler handles creating a new party.
func (h *Handlers) CreatePartyHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	logger := h.logger.With("handler", "CreatePartyHandler")
	profileID, err := h.sessionStore.GetProfileIDFromSession(ctx, r)
	if err != nil {
		logger.ErrorContext(ctx, "failed to get profile ID from session", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error creating this party, try again.")
		h.renderer.Render(w, r, http.StatusInternalServerError, "parties/new.gohtml", h.newPartyNewTemplateData(r, w, ""))
		return
	}

	name := r.FormValue("partyName")
	id, err := h.partyService.CreateParty(ctx, profileID, name)
	switch {
	case errors.Is(err, partymgmt.ErrPartyNameRequired), errors.Is(err, partymgmt.ErrPartyNameTooLong):
		data := h.newPartyNewTemplateData(r, w, name)
		data.setError(err)
		h.renderer.Render(w, r, http.StatusBadRequest, "parties/new.gohtml", data)
		return
	case err != nil:
		logger.ErrorContext(ctx, "failed to create party", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error creating this party, try again.")
		h.renderer.Render(w, r, http.StatusInternalServerError, "parties/new.gohtml", h.newPartyNewTemplateData(r, w, name))
		return
	}

	h.flashMessager.SetInfoFlashMessage(w, r, "Party successfully created!")
	http.Redirect(w, r, fmt.Sprintf("/parties/%d", id), http.StatusSeeOther)
}

// showParty handles displaying a single party with its movies and members.
func (h *Handlers) showParty(w http.ResponseWriter, r *http.Request, req partyRequest) {
	ctx := r.Context()
	logger := h.logger.With("handler", "showParty")
	id := req.idParty()

	party, err := h.partyService.GetPartyWithMovies(ctx, logger, id)
	if err != nil {
		h.renderer.ServerError(w, r, fmt.Errorf("failed to get party %d: %w", id, err))
		return
	}

	currentWatcherIsOwner := req.idWatcher == party.IDOwner

	// Only the owner can invite people, so other members do not get to see the pending invitations and the invite link.
	var (
		modalData  InviteModalTemplateData
		inviteLink inviteLinkTemplateData
	)
	if currentWatcherIsOwner {
		invites, err := h.invitationsService.GetInvitationsForParty(ctx, id)
		if err != nil {
			h.renderer.ServerError(w, r, fmt.Errorf("failed to get invitations for party %d: %w", id, err))
			return
		}
		modalData.PendingInvites = invites
		modalData.PartyID = id

		inviteLink.PartyID = id
		inviteLink.Token, err = h.partyService.GetInviteToken(ctx, id)
		if err != nil {
			h.renderer.ServerError(w, r, fmt.Errorf("failed to get invite link of party %d: %w", id, err))
			return
		}
	}

	templateData := h.NewPartiesTemplateData(r, w, "/parties")
	templateData.Party = party
	templateData.ModalData = modalData
	templateData.InviteLink = inviteLink
	templateData.CurrentWatcherIsOwner = currentWatcherIsOwner

	h.renderer.Render(w, r, http.StatusOK, "parties/show.gohtml", templateData)
}

// PartiesIndexHandler handles displaying all parties for the current user.
func (h *Handlers) PartiesIndexHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	logger := h.logger.With("handler", "PartyIndexHandler")

	watcher, err := h.getWatcherFromSession(ctx, r)
	if err != nil {
		h.handleFailedToGetWatcherFromSession(ctx, logger, w, r, err)
		return
	}

	// TODO: paginate both of these
	parties, invites, err := watcher.GetPartiesAndInvitedParties(ctx, h.partyService)
	if err != nil {
		h.renderer.ServerError(w, r, fmt.Errorf("failed to get parties and invites of watcher %d: %w", watcher.ID, err))
		return
	}

	templateData := h.NewPartiesIndexTemplateData(r, w, "/parties", parties, invites, watcher.ID)
	h.renderer.Render(w, r, http.StatusOK, "parties/index.gohtml", templateData)
}

// markMovieAsWatched handles marking a movie as watched in a party.
func (h *Handlers) markMovieAsWatched(w http.ResponseWriter, r *http.Request, party partyRequest) {
	ctx := r.Context()
	logger := h.logger.With("handler", "markMovieAsWatched")
	idMovie, err := parseID(r.PathValue("id"))
	if err != nil {
		h.renderNotFound(w, r)
		return
	}

	err = h.partiesRepository.MarkPartyMovieAsWatched(ctx, party.idParty(), idMovie)
	if errors.Is(err, store.ErrNoRecord) {
		logger.WarnContext(ctx, "movie is not in the party", slog.Int("party_id", party.idParty()), slog.Int("movie_id", idMovie))
		// The page may be outdated: a movie is deleted when the person who added it leaves the party or is removed.
		h.flashMessager.SetErrorFlashMessage(w, r, "This movie is no longer in the party.")
		web.Redirect(w, r, partyPath(party.idParty()))
		return
	}
	if err != nil {
		h.renderer.ServerError(w, r, err)
		return
	}

	http.Redirect(w, r, fmt.Sprintf("/parties/%d", party.idParty()), http.StatusSeeOther)
}

// selectMovieForParty handles selecting a random movie for a party.
func (h *Handlers) selectMovieForParty(w http.ResponseWriter, r *http.Request, party partyRequest) {
	ctx := r.Context()
	logger := h.logger.With("handler", "selectMovieForParty")

	partyPath := partyPath(party.idParty())

	err := h.partiesRepository.SelectMovieForParty(ctx, party.idParty())
	if errors.Is(err, store.ErrNoMovieToPick) {
		// The page only offers to pick a movie when there is one, but it may be outdated.
		logger.InfoContext(ctx, "no movie to pick", slog.Int("party_id", party.idParty()))
		h.flashMessager.SetErrorFlashMessage(w, r, "There are no unwatched movies left to pick from. Add some movies first.")
		web.Redirect(w, r, partyPath)
		return
	}
	if err != nil {
		h.renderer.ServerError(w, r, fmt.Errorf("failed to select movie for party %d: %w", party.idParty(), err))
		return
	}

	web.Redirect(w, r, partyPath)
}
