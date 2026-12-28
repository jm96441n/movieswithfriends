package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/web"
)

// AuthMiddlewares holds the authentication middlewares. Create it with NewAuthMiddlewares
// so that a missing dependency is a compile error; all dependencies must be non-nil.
type AuthMiddlewares struct {
	logger          *slog.Logger
	sessionStore    sessionStore
	auth            *identityaccess.Authenticator
	renderer        renderer
	profilesService *identityaccess.ProfileService
	flashMessager   flashMessager
}

// NewAuthMiddlewares creates a new AuthMiddlewares instance with the required dependencies.
func NewAuthMiddlewares(
	logger *slog.Logger,
	sessionStore sessionStore,
	auth *identityaccess.Authenticator,
	renderer renderer,
	profilesService *identityaccess.ProfileService,
	flashMessager flashMessager,
) *AuthMiddlewares {
	return &AuthMiddlewares{
		logger:          logger,
		sessionStore:    sessionStore,
		auth:            auth,
		renderer:        renderer,
		profilesService: profilesService,
		flashMessager:   flashMessager,
	}
}

func (a *AuthMiddlewares) AuthenticateMiddleware() func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx, span, _ := metrics.SpanFromContext(req.Context(), "authenticateMiddleware")
			defer span.End()
			logger := a.logger

			id, err := a.sessionStore.GetAccountIDFromSession(ctx, req)
			if err != nil {
				if errors.Is(err, web.ErrFailedToGetAccountIDFromSession) {
					next.ServeHTTP(w, req)
					return
				}
				if errors.Is(err, web.ErrUndecodableSession) {
					// Clearing the session logs why the cookie could not be decoded.
					a.continueLoggedOut(w, req, next)
					return
				}
				logger.ErrorContext(ctx, "error getting account id from session, logging user out", slog.Any("error", err))
				a.continueLoggedOut(w, req, next)
				return
			}

			sessionVersion, err := a.sessionStore.GetSessionVersionFromSession(ctx, req)
			if err != nil {
				logger.InfoContext(ctx, "session has no version, logging user out", slog.Int("accountID", id), slog.Any("error", err))
				a.continueLoggedOut(w, req, next)
				return
			}

			sessionID, err := a.sessionStore.GetSessionIDFromSession(ctx, req)
			if err != nil {
				logger.InfoContext(ctx, "session has no ID, logging user out", slog.Int("accountID", id), slog.Any("error", err))
				a.continueLoggedOut(w, req, next)
				return
			}

			current, err := a.auth.IsSessionCurrent(req.Context(), id, sessionVersion, sessionID)
			if err != nil {
				logger.ErrorContext(ctx, "error checking whether the session is current", slog.Any("error", err))
				a.renderer.ServerError(w, req, err)
				return
			}

			if !current {
				logger.InfoContext(ctx, "session is no longer valid, logging user out", slog.Int("accountID", id))
				a.continueLoggedOut(w, req, next)
				return
			}

			profile, err := a.getProfileFromSession(req)
			if errors.Is(err, store.ErrNoRecord) || errors.Is(err, web.ErrFailedToGetProfileIDFromSession) {
				logger.ErrorContext(ctx, "session has no usable profile, logging user out", slog.Int("accountID", id), slog.Any("error", err))
				// Unlike the sessions rejected above, this one is still valid.
				if err := a.sessionStore.Logout(w, req); err != nil {
					logger.ErrorContext(ctx, "failed to log user out", slog.Any("error", err))
				}
				next.ServeHTTP(w, req)
				return
			}
			if err != nil {
				logger.ErrorContext(ctx, "error fetching profile", slog.Any("error", err))
				a.renderer.ServerError(w, req, err)
				return
			}

			authCtx := context.WithValue(req.Context(), web.IsAuthenticatedContextKey, true)
			authCtx = context.WithValue(authCtx, web.EmailContextKey, profile.Account.Email)
			authCtx = context.WithValue(authCtx, web.FullNameContextKey, profile.FirstName+" "+profile.LastName)

			next.ServeHTTP(w, req.WithContext(authCtx))
		})
	}
}

// continueLoggedOut clears a session that is not valid and serves the request unauthenticated. AuthenticateMiddleware also
// wraps /login, so redirecting there could loop: AuthenticatedMiddleware redirects the routes that need a login.
func (a *AuthMiddlewares) continueLoggedOut(w http.ResponseWriter, req *http.Request, next http.HandlerFunc) {
	if err := a.sessionStore.ClearSession(w, req); err != nil {
		a.logger.ErrorContext(req.Context(), "failed to clear session", slog.Any("error", err))
	}
	next.ServeHTTP(w, req)
}

func (a *AuthMiddlewares) getProfileFromSession(r *http.Request) (*identityaccess.Profile, error) {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "Application.getProfileFromSession")
	defer span.End()
	profileID, err := a.sessionStore.GetProfileIDFromSession(ctx, r)
	if err != nil {
		return nil, err
	}

	profile, err := a.profilesService.GetProfileByID(ctx, profileID)
	if err != nil {
		return nil, fmt.Errorf("coudl not get profile with id: %d: %w", profileID, err)
	}

	return profile, nil
}

func (a *AuthMiddlewares) AuthenticatedMiddleware() func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx, span, _ := metrics.SpanFromContext(req.Context(), "authenticatedMiddleware")
			defer span.End()

			if !web.IsAuthenticated(ctx) {
				a.logger.DebugContext(ctx, "user is not authenticated")
				a.flashMessager.SetErrorFlashMessage(w, req, "Please log in first.")
				web.Redirect(w, req, "/login")
				return
			}

			next.ServeHTTP(w, req)
		})
	}
}
