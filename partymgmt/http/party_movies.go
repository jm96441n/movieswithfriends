package http

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/jm96441n/movieswithfriends/partymgmt"
)

// addMovieToParties adds a movie to all of the parties or, when it fails, to none.
func (h *Handlers) addMovieToParties(w http.ResponseWriter, r *http.Request, parties partyRequest) {
	ctx := r.Context()
	logger := h.logger.With("handler", "addMovieToParties")

	mgmtMovieID, err := movieIDFromForm(r)
	if err != nil {
		logger.WarnContext(ctx, "invalid movie", slog.Any("error", err))
		h.renderer.ClientError(w, r, http.StatusBadRequest, "invalid movie")
		return
	}

	// Without a party there is nothing to save, and the dialog closes.
	if len(parties.idParties) > 0 {
		movieID, err := h.moviesService.GetOrCreateMovie(ctx, logger, mgmtMovieID)
		if errors.Is(err, partymgmt.ErrMovieDoesNotExist) {
			logger.WarnContext(ctx, "movie does not exist", slog.Any("error", err))
			h.renderer.ClientError(w, r, http.StatusNotFound, "movie not found")
			return
		}
		if err != nil {
			h.renderer.ServerError(w, r, err)
			return
		}

		err = h.partyService.AddMovieToParties(ctx, parties.idWatcher, movieID, parties.idParties)
		if errors.Is(err, partymgmt.ErrMovieDoesNotExist) {
			logger.WarnContext(ctx, "movie does not exist", slog.Int("movie_id", movieID))
			h.renderer.ClientError(w, r, http.StatusNotFound, "movie not found")
			return
		}
		if err != nil {
			h.renderer.ServerError(w, r, err)
			return
		}
		logger.InfoContext(ctx, "added movie to parties", slog.Int("movie_id", movieID), slog.Any("party_ids", parties.idParties))
	}

	w.Header().Set("HX-Trigger", "MovieAddedToParties")
}

// movieIDFromForm reads the movie from either movie_id or tmdb_id.
func movieIDFromForm(r *http.Request) (partymgmt.MovieID, error) {
	formMovieID, formTMDBID := r.FormValue("movie_id"), r.FormValue("tmdb_id")
	if (formMovieID == "") == (formTMDBID == "") {
		return partymgmt.MovieID{}, errors.New("expected either a movie_id or a tmdb_id")
	}

	// Both are 32-bit in the database.
	parsed, err := strconv.ParseInt(formMovieID+formTMDBID, 10, 32)
	if err != nil {
		return partymgmt.MovieID{}, err
	}

	id := int(parsed)
	if formMovieID != "" {
		return partymgmt.MovieID{MovieID: &id}, nil
	}
	return partymgmt.MovieID{TMDBID: &id}, nil
}

// GetAddMovieToPartyModal handles rendering the add movie to party modal.
func (h *Handlers) GetAddMovieToPartyModal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	logger := h.logger.With("handler", "GetAddMovieToPartyModal")
	idParams := r.PathValue("id")

	movieID, err := strconv.Atoi(idParams)
	if err != nil {
		h.renderer.ClientError(w, r, http.StatusBadRequest, "Please try again")
		return
	}

	queryParams := r.URL.Query()
	typeParam := queryParams.Get("type")

	var mgmtID partymgmt.MovieID
	var tmplData AddMovieToPartiesModalTemplateData
	switch typeParam {
	case "tmdb":
		mgmtID.TMDBID = &movieID
		tmplData.TMDBID = movieID
	case "id":
		mgmtID.MovieID = &movieID
		tmplData.MovieID = movieID
	default:
		h.renderer.ClientError(w, r, http.StatusBadRequest, "unknown movie id type")
		return
	}

	watcher, err := h.getWatcherFromSession(ctx, r)
	if err != nil {
		h.handleFailedToGetWatcherFromSession(ctx, logger, w, r, err)
		return
	}

	parties, err := watcher.GetPartiesToAddMovie(ctx, logger, mgmtID)
	if err != nil {
		logger.ErrorContext(ctx, "failed to get parties to add movie", slog.Any("error", err))
		h.renderer.ServerError(w, r, err)
		return
	}

	tmplData.AddedParties = parties.WithMovie
	tmplData.NotAddedParties = parties.WithoutMovie

	h.renderer.RenderPartial(w, r, http.StatusOK, "movies/partials/add_to_party_modal.gohtml", tmplData)
}
