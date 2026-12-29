package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/jm96441n/movieswithfriends/partymgmt"
	"github.com/jm96441n/movieswithfriends/web"
)

// maxSearchLength is the number of characters in a search term. Almost all movie titles are shorter.
const maxSearchLength = 200

// MoviesIndexHandler handles the movies index page with optional search functionality. A term that is too long finds nothing.
func (h *Handlers) MoviesIndexHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	logger := h.logger.With(slog.Any("handler", "MoviesIndexHandler"))
	queryParams := r.URL.Query()
	templateData := h.NewMoviesTemplateData(r, w, "/movies")

	if _, ok := queryParams["search"]; !ok {
		h.renderer.Render(w, r, http.StatusOK, "movies/index.gohtml", templateData)
		return
	}

	templateData.SearchValue = queryParams.Get("search")
	term := strings.TrimSpace(queryParams.Get("search"))

	// An empty term is what htmx sends when the user clears the search box.
	if term != "" && utf8.RuneCountInString(term) <= maxSearchLength {
		movies, err := h.moviesService.SearchMovies(ctx, logger, term)
		if err != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				logger.InfoContext(ctx, "movie search canceled by the client", slog.Any("error", err))
			} else {
				logger.ErrorContext(ctx, "failed to search movies", slog.Any("error", err))
			}
			// The status stays 200, because htmx neither swaps in error responses nor restores a page from them.
			templateData.SearchFailed = true
			w.Header().Set("Cache-Control", "no-store")
		}
		templateData.Movies = movies
	}

	if web.WantsFragment(w, r) {
		h.renderer.RenderPartial(w, r, http.StatusOK, "movies/partials/search_results.gohtml", templateData)
		return
	}

	h.renderer.Render(w, r, http.StatusOK, "movies/index.gohtml", templateData)
}

// MoviesCreateHandler handles creating a movie from TMDB data.
func (h *Handlers) MoviesCreateHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	logger := h.logger.With(slog.Any("handler", "MoviesCreateHandler"))

	idParams := r.FormValue("tmdb_id")

	id, err := parseID(idParams)
	if err != nil {
		logger.ErrorContext(ctx, "invalid tmdb_id", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error navigating to this movie, try again.")
		http.Redirect(w, r, "/movies", http.StatusSeeOther)
		return
	}

	movieID, err := h.moviesService.CreateMovie(ctx, logger, id)
	if errors.Is(err, partymgmt.ErrMovieDoesNotExist) {
		logger.WarnContext(ctx, "movie does not exist", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "This movie could not be found.")
		http.Redirect(w, r, "/movies", http.StatusSeeOther)
		return
	}
	if err != nil {
		logger.ErrorContext(ctx, "failed to create movie", slog.Any("error", err))
		h.flashMessager.SetErrorFlashMessage(w, r, "There was an error navigating to this movie, try again.")
		http.Redirect(w, r, "/movies", http.StatusSeeOther)
		return
	}

	http.Redirect(w, r, fmt.Sprintf("/movies/%d", movieID), http.StatusSeeOther)
}

// MoviesShowHandler handles displaying a single movie's details.
func (h *Handlers) MoviesShowHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	logger := h.logger.With(slog.Any("handler", "MoviesShowHandler"))
	idParams := r.PathValue("id")

	id, err := parseID(idParams)
	if err != nil {
		h.renderer.ClientError(w, r, http.StatusBadRequest, "Please try again")
		return
	}

	movie, err := h.moviesService.GetMovie(ctx, partymgmt.MovieID{MovieID: &id})
	if err != nil {
		if errors.Is(err, partymgmt.ErrMovieDoesNotExist) {
			logger.ErrorContext(ctx, "did not find movie in db", "id", id)
			h.flashMessager.SetErrorFlashMessage(w, r, "Could not find the requested movie in the database, try again")
			web.Redirect(w, r, "/movies")
			return
		}

		h.renderer.ServerError(w, r, fmt.Errorf("failed to retrieve movie %d from db: %w", id, err))
		return
	}

	movie.TrailerURL = h.moviesService.FindMissingTrailer(ctx, logger, movie)

	templateData := h.NewMoviesTemplateData(r, w, "/movie")
	templateData.Movie = movie
	h.renderer.Render(w, r, http.StatusOK, "movies/show.gohtml", templateData)
}
