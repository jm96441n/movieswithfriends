package http

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/web"
)

// NewPartyHandler handles the new party form page.
func (h *Handlers) NewPartyHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	logger := h.logger.With("handler", "NewPartyHandler")
	logger.InfoContext(ctx, "calling NewPartyHandler")
	templateData := h.NewPartiesTemplateData(r, w, "/parties")
	h.renderer.Render(w, r, http.StatusOK, "parties/new.gohtml", templateData)
}

// editParty handles the party settings page.
func (h *Handlers) editParty(w http.ResponseWriter, r *http.Request, req partyRequest) {
	ctx := r.Context()
	logger := h.logger.With("handler", "editParty")

	party, err := h.partiesRepository.GetPartyByID(ctx, req.idParty())
	if err != nil {
		logger.ErrorContext(ctx, "failed to get party by ID", slog.Any("error", err))
		h.renderer.ServerError(w, r, err)
		return
	}

	h.renderer.Render(w, r, http.StatusOK, "parties/edit.gohtml", h.newPartyEditTemplateData(r, w, party.ID, party.Name))
}

// updateParty handles the form on the party settings page.
func (h *Handlers) updateParty(w http.ResponseWriter, r *http.Request, req partyRequest) {
	ctx := r.Context()
	logger := h.logger.With("handler", "updateParty")
	id := req.idParty()
	name := r.FormValue("partyName")

	err := h.partyService.RenameParty(ctx, id, name)
	switch {
	case errors.Is(err, partymgmt.ErrPartyNameRequired), errors.Is(err, partymgmt.ErrPartyNameTooLong):
		templateData := h.newPartyEditTemplateData(r, w, id, name)
		templateData.HasNameError = new(true)
		templateData.NameTooLong = errors.Is(err, partymgmt.ErrPartyNameTooLong)
		h.renderer.Render(w, r, http.StatusBadRequest, "parties/edit.gohtml", templateData)
		return
	case errors.Is(err, partymgmt.ErrPartyNotFound):
		h.renderNotFound(w, r)
		return
	case err != nil:
		logger.ErrorContext(ctx, "failed to rename party", slog.Any("error", err))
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
		data := h.NewPartiesTemplateData(r, w, "/parties")
		h.renderer.Render(w, r, http.StatusInternalServerError, "parties/new.gohtml", data)
		return
	}

	err = r.ParseForm()
	if err != nil {
		logger.ErrorContext(ctx, "failed to get parseForm", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error creating this party, try again.")
		data := h.NewPartiesTemplateData(r, w, "/parties")
		h.renderer.Render(w, r, http.StatusInternalServerError, "parties/new.gohtml", data)
		return
	}

	name := r.FormValue("partyName")
	if name == "" {
		logger.ErrorContext(ctx, "failed to get partyName from form")
		h.flashMessager.SetErrorFlashMessage(w, r, "A Name is required to create this party.")
		data := h.NewPartiesTemplateData(r, w, "/parties")
		h.renderer.Render(w, r, http.StatusBadRequest, "parties/new.gohtml", data)
		return
	}

	id, err := h.partyService.CreateParty(ctx, profileID, name)
	if err != nil {
		logger.ErrorContext(ctx, "failed to create party", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error creating this party, try again.")
		data := h.NewPartiesTemplateData(r, w, "/parties")
		h.renderer.Render(w, r, http.StatusInternalServerError, "parties/new.gohtml", data)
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
		logger.ErrorContext(ctx, "failed to get party by ID", slog.Any("error", err))
		h.renderer.ServerError(w, r, err)
		return
	}

	currentWatcherIsOwner := req.idWatcher == party.IDOwner

	// Only the owner can invite people, so other members do not get to see the pending invitations.
	var modalData InviteModalTemplateData
	if currentWatcherIsOwner {
		invites, err := h.invitationsService.GetInvitationsForParty(ctx, id)
		if err != nil {
			logger.ErrorContext(ctx, "failed to get invitations", slog.Any("error", err))
			h.renderer.ServerError(w, r, err)
			return
		}
		modalData.PendingInvites = invites
		modalData.PartyID = id
	}

	templateData := h.NewPartiesTemplateData(r, w, "/parties")
	templateData.Party = party
	templateData.ModalData = modalData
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
		logger.ErrorContext(ctx, "failed to get parties and invites", slog.Any("error", err))
		h.renderer.ServerError(w, r, err)
		return
	}

	templateData := h.NewPartiesIndexTemplateData(r, w, "/parties", parties, invites, watcher.ID)
	h.renderer.Render(w, r, http.StatusOK, "parties/index.gohtml", templateData)
}

// markMovieAsWatched handles marking a movie as watched in a party.
func (h *Handlers) markMovieAsWatched(w http.ResponseWriter, r *http.Request, party partyRequest) {
	ctx := r.Context()
	logger := h.logger.With("handler", "markMovieAsWatched")
	idMovie, err := strconv.ParseInt(r.PathValue("id"), 10, 32)
	if err != nil {
		h.renderNotFound(w, r)
		return
	}

	err = h.partiesRepository.MarkPartyMovieAsWatched(ctx, party.idParty(), int(idMovie))
	if errors.Is(err, store.ErrNoRecord) {
		logger.WarnContext(ctx, "movie is not in the party", slog.Int("party_id", party.idParty()), slog.Int64("movie_id", idMovie))
		h.renderNotFound(w, r)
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

	partyPath := fmt.Sprintf("/parties/%d", party.idParty())

	err := h.partiesRepository.SelectMovieForParty(ctx, party.idParty())
	if errors.Is(err, store.ErrNoMovieToPick) {
		// The page only offers to pick a movie when there is one, but it may be outdated.
		logger.InfoContext(ctx, "no movie to pick", slog.Int("party_id", party.idParty()))
		h.flashMessager.SetErrorFlashMessage(w, r, "There are no unwatched movies left to pick from. Add some movies first.")
		web.Redirect(w, r, partyPath)
		return
	}
	if err != nil {
		logger.ErrorContext(ctx, "failed to select movie for party", slog.Any("error", err))
		h.renderer.ServerError(w, r, err)
		return
	}

	web.Redirect(w, r, partyPath)
}
