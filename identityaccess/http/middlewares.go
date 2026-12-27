package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/jm96441n/movieswithfriends/identityaccess"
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
				logger.ErrorContext(ctx, "error getting account id from session, logging user out", slog.Any("error", err))
				if err := a.sessionStore.Logout(w, req); err != nil {
					logger.ErrorContext(ctx, "failed to log user out", slog.Any("error", err))
				}
				// This also wraps /login, so redirecting there could loop. Continue unauthenticated instead:
				// AuthenticatedMiddleware redirects the routes that need a login.
				next.ServeHTTP(w, req)
				return
			}

			exists, err := a.auth.AccountExists(req.Context(), id)
			if err != nil {
				logger.ErrorContext(ctx, "error fetching id", slog.Any("error", err))
				a.renderer.ServerError(w, req, err)
				return
			}

			if exists {
				profile, err := a.getProfileFromSession(req)
				if err != nil {
					logger.ErrorContext(ctx, "error fetching profile", slog.Any("error", err))
					a.renderer.ServerError(w, req, err)
					return
				}

				ctx := context.WithValue(req.Context(), web.IsAuthenticatedContextKey, true)
				ctx = context.WithValue(ctx, web.EmailContextKey, profile.Account.Email)
				ctx = context.WithValue(ctx, web.FullNameContextKey, profile.FirstName+" "+profile.LastName)

				req = req.WithContext(ctx)
			}

			next.ServeHTTP(w, req)
		})
	}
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
				http.Redirect(w, req, "/login", http.StatusSeeOther)
				return
			}

			next.ServeHTTP(w, req)
		})
	}
}
