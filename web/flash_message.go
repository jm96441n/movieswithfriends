package web

import (
	"log/slog"
	"net/http"
	"slices"

	"github.com/gorilla/sessions"
	"github.com/jm96441n/movieswithfriends/metrics"
)

type FlashMessager struct {
	logger       *slog.Logger
	sessionStore *sessions.CookieStore
}

func NewFlashMessager(logger *slog.Logger, sessionStore *sessions.CookieStore) *FlashMessager {
	// TODO: refactor to depend on sesssion accessor
	return &FlashMessager{
		sessionStore: sessionStore,
		logger:       logger,
	}
}

func (a *FlashMessager) SetInfoFlashMessage(w http.ResponseWriter, r *http.Request, msg string) {
	_, span, _ := metrics.SpanFromContext(r.Context(), "FlashMessager.SetInfoFlashMessage")
	defer span.End()

	a.setFlashMessage(w, r, FlashInfoKey, msg)
}

func (a *FlashMessager) SetErrorFlashMessage(w http.ResponseWriter, r *http.Request, msg string) {
	_, span, _ := metrics.SpanFromContext(r.Context(), "FlashMessager.SetErrorFlashMessage")
	defer span.End()
	a.setFlashMessage(w, r, FlashErrorKey, msg)
}

// SetFocusedErrorFlashMessage is for an error that answers what the user just did and that no field of the page is marked
// with. The message gets the focus when the page loads, so that screen readers read it.
func (a *FlashMessager) SetFocusedErrorFlashMessage(w http.ResponseWriter, r *http.Request, msg string) {
	_, span, _ := metrics.SpanFromContext(r.Context(), "FlashMessager.SetFocusedErrorFlashMessage")
	defer span.End()
	a.setFlashMessage(w, r, FlashFocusedErrorKey, msg)
}

// setFlashMessage adds the message unless it is already waiting to be shown, because several requests can fail for the same
// reason before the next page is rendered.
func (a *FlashMessager) setFlashMessage(w http.ResponseWriter, r *http.Request, key, msg string) {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "FlashMessager.setFlashMessage")
	defer span.End()

	session, err := a.sessionStore.Get(r, sessionName)
	if err != nil {
		// stale/undecodable cookie: Get returns a fresh session we can still use
		a.logger.InfoContext(ctx, "could not decode existing session cookie, starting fresh session", slog.Any("error", err))
	}

	a.logger.DebugContext(ctx, "adding flash message")
	pending, _ := session.Values[key].([]any)
	if !slices.Contains(pending, any(msg)) {
		session.AddFlash(msg, key)
	}
	if err := saveSession(w, r, session); err != nil {
		a.logger.ErrorContext(ctx, "failed to save flash message", slog.Any("error", err))
	}
}
