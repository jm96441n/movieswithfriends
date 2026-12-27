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

// partyRequest identifies the current watcher and the parties they were allowed to access.
type partyRequest struct {
	idWatcher int
	idParties []int
}

// idParty returns the party of a route that takes a single one.
func (p partyRequest) idParty() int { return p.idParties[0] }

// partyHandler handles a request for parties. It needs a partyRequest, so it can only be registered as a route through
// membersOnly or ownerOnly.
type partyHandler func(w http.ResponseWriter, r *http.Request, party partyRequest)

// partyIDSource reads the raw party IDs from a request.
type partyIDSource func(r *http.Request) []string

func partyIDFromPath(name string) partyIDSource {
	return func(r *http.Request) []string { return []string{r.PathValue(name)} }
}

func partyIDFromForm(name string) partyIDSource {
	return func(r *http.Request) []string { return []string{r.FormValue(name)} }
}

// partyIDsFromForm reads any number of party IDs, including none.
func partyIDsFromForm(name string) partyIDSource {
	return func(r *http.Request) []string { return r.Form[name] }
}

// membersOnly only calls next when the current watcher is a member of every party in the request. Otherwise the
// response is a 404 that does not reveal whether the party exists.
func (h *Handlers) membersOnly(ids partyIDSource, next partyHandler) http.HandlerFunc {
	return h.authorizeParties(ids, h.partyService.RequireMember, next)
}

// ownerOnly is like membersOnly, but also responds with a 403 to members who do not own the party.
func (h *Handlers) ownerOnly(ids partyIDSource, next partyHandler) http.HandlerFunc {
	return h.authorizeParties(ids, h.partyService.RequireOwner, next)
}

func (h *Handlers) authorizeParties(ids partyIDSource, authorize func(ctx context.Context, idWatcher, idParty int) error, next partyHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, span, _ := metrics.SpanFromContext(r.Context(), "Handlers.authorizeParties")
		defer span.End()
		logger := h.logger.With("handler", "authorizeParties")

		watcher, err := h.getWatcherFromSession(ctx, r)
		if err != nil {
			h.handleFailedToGetWatcherFromSession(ctx, logger, w, r, err)
			return
		}

		err = r.ParseForm()
		if err != nil {
			logger.ErrorContext(ctx, "failed to parse form", slog.Any("error", err))
			h.renderer.ClientError(w, r, http.StatusBadRequest, "failed to parse form")
			return
		}

		party := partyRequest{idWatcher: watcher.ID}
		for _, rawID := range ids(r) {
			// Party IDs are 32-bit in the database, so anything else cannot exist.
			id, err := strconv.ParseInt(rawID, 10, 32)
			if err != nil {
				h.denyPartyAccess(ctx, logger, w, r, fmt.Errorf("%w: %w", partymgmt.ErrPartyNotFound, err))
				return
			}

			err = authorize(ctx, watcher.ID, int(id))
			if err != nil {
				h.denyPartyAccess(ctx, logger.With("watcher_id", watcher.ID, "party_id", id), w, r, err)
				return
			}
			party.idParties = append(party.idParties, int(id))
		}

		next(w, r, party)
	}
}

func (h *Handlers) denyPartyAccess(ctx context.Context, logger *slog.Logger, w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, partymgmt.ErrPartyNotFound):
		logger.WarnContext(ctx, "rejected request for a party", slog.Any("error", err))
		h.renderNotFound(w, r)
	case errors.Is(err, partymgmt.ErrNotPartyOwner):
		logger.WarnContext(ctx, "rejected request for a party", slog.Any("error", err))
		h.renderer.ClientError(w, r, http.StatusForbidden, "only the owner can do this")
	default:
		logger.ErrorContext(ctx, "failed to check access to party", slog.Any("error", err))
		h.renderer.ServerError(w, r, err)
	}
}

// renderNotFound responds with the 404 page, or without a page to htmx, which expects a fragment.
func (h *Handlers) renderNotFound(w http.ResponseWriter, r *http.Request) {
	if web.WantsFragment(w, r) {
		h.renderer.ClientError(w, r, http.StatusNotFound, "not found")
		return
	}
	h.renderer.Render(w, r, http.StatusNotFound, "404.gohtml", h.newBaseTemplateData(r, w, "/parties"))
}
