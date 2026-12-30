package web

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/sessions"
	"github.com/jm96441n/movieswithfriends/metrics"
)

// Session helper methods

const sessionName = "moviesWithFriendsCookie"

// SessionMaxAge is how long a session cookie works after it was last saved. Saving signs the cookie with the current time,
// and every page the user opens saves it, so a session that is in use does not expire.
const SessionMaxAge = 30 * 24 * time.Hour

// returnPathMaxAge is long enough to sign up first, but keeps a forgotten path from surprising someone at a later login.
const returnPathMaxAge = time.Hour

type SessionAccessor struct {
	sessionStore *sessions.CookieStore
	logger       *slog.Logger
}

type flashes struct {
	focusedErrorFlashes []interface{}
	errorFlashes        []interface{}
	warningFlashes      []interface{}
	infoFlashes         []interface{}
}

var (
	ErrFailedToGetProfileIDFromSession = errors.New("failed to get profile id from session")
	ErrFailedToGetAccountIDFromSession = errors.New("failed to get accountl id from session")
	ErrFailedToGetSessionVersion       = errors.New("failed to get session version from session")
	ErrFailedToGetSessionID            = errors.New("failed to get session id from session")

	// ErrUndecodableSession means that the client sent a cookie that we did not sign, that is too old, or that is
	// damaged. This is expected, for example after the session key changes, and is not a server fault.
	ErrUndecodableSession = errors.New("session cookie could not be decoded")
)

// NewCookieStore returns the store backing the session cookie. The cookie is hidden from JavaScript and is not sent on
// cross-site form submissions.
func NewCookieStore(sessionKey []byte) *sessions.CookieStore {
	store := sessions.NewCookieStore(sessionKey)
	// Sets the age at which browsers drop the cookie and the age from which the server rejects it.
	store.MaxAge(int(SessionMaxAge.Seconds()))
	store.Options.HttpOnly = true
	store.Options.SameSite = http.SameSiteLaxMode

	return store
}

func NewSessionAccessor(sessionStore *sessions.CookieStore, logger *slog.Logger) *SessionAccessor {
	return &SessionAccessor{
		sessionStore: sessionStore,
		logger:       logger,
	}
}

// saveSession writes the session cookie. It replaces a session cookie that the response already has, because several steps
// of a request can save the session and only the last state counts. The caller must log the error it returns.
func saveSession(w http.ResponseWriter, r *http.Request, session *sessions.Session) error {
	const header = "Set-Cookie"

	earlier := w.Header().Values(header)
	kept := slices.DeleteFunc(slices.Clone(earlier), func(cookie string) bool {
		return strings.HasPrefix(cookie, session.Name()+"=")
	})

	w.Header()[header] = kept
	if err := session.Save(r, w); err != nil {
		w.Header()[header] = earlier
		return fmt.Errorf("failed to save session: %w", err)
	}
	return nil
}

// getFlashes returns the pending flash messages and removes them from the session.
func (s *SessionAccessor) getFlashes(ctx context.Context, r *http.Request, w http.ResponseWriter) flashes {
	// The session is usable despite an error: it has the messages that were set during this request. An undecodable
	// cookie is not logged, because clearing the session or setting a message already does that.
	session, err := s.readSession(r)
	if err != nil && !errors.Is(err, ErrUndecodableSession) {
		s.logger.ErrorContext(ctx, "failed to read flash messages of earlier requests", slog.Any("error", err))
	}

	pending := flashes{
		focusedErrorFlashes: session.Flashes(FlashFocusedErrorKey),
		errorFlashes:        session.Flashes(FlashErrorKey),
		warningFlashes:      session.Flashes(FlashWarningKey),
		infoFlashes:         session.Flashes(FlashInfoKey),
	}
	if err := saveSession(w, r, session); err != nil {
		s.logger.ErrorContext(ctx, "failed to remove shown flash messages", slog.Any("error", err))
	}
	return pending
}

// readSession returns the request's session, which is empty if there is no cookie. The error is ErrUndecodableSession unless
// the server itself is at fault, and does not contain the cookie's value. With an error, the session is a new one, but it can
// hold values that were decoded before the error, so do not trust it as a login.
func (s *SessionAccessor) readSession(r *http.Request) (*sessions.Session, error) {
	session, err := s.sessionStore.Get(r, sessionName)
	if err == nil {
		return session, nil
	}

	// Implemented by the errors of securecookie. Not all of its decoding errors say that they are, so check for the others.
	var cookieErr interface {
		error
		IsUsage() bool
		IsInternal() bool
	}
	if errors.As(err, &cookieErr) && (cookieErr.IsUsage() || cookieErr.IsInternal()) {
		return session, fmt.Errorf("failed to read session: %w", err)
	}

	return session, fmt.Errorf("%w: %w", ErrUndecodableSession, err)
}

// GetProfileIDFromSession retrieves the profile ID from the session. It returns ErrFailedToGetProfileIDFromSession if the
// session has none, and ErrUndecodableSession if the cookie cannot be decoded.
func (s *SessionAccessor) GetProfileIDFromSession(ctx context.Context, r *http.Request) (int, error) {
	_, span, _ := metrics.SpanFromContext(ctx, "SessionAccessor.GetProfileIDFromSession")
	defer span.End()

	session, err := s.readSession(r)
	if err != nil {
		return 0, err
	}

	sessionProfileID := session.Values["profileID"]
	profileID, ok := sessionProfileID.(int)
	if !ok {
		return 0, ErrFailedToGetProfileIDFromSession
	}

	return profileID, nil
}

// ClearSession removes everything from the session, including pending flash messages. The cookie itself is kept so that
// flash messages set afterwards in the same request reach the next page. Copies of the old cookie keep working, so it is
// not enough to log a user out. The caller must log the error it returns.
func (s *SessionAccessor) ClearSession(w http.ResponseWriter, r *http.Request) error {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "clearSession")
	defer span.End()

	session, err := s.sessionStore.Get(r, sessionName)
	if err != nil {
		// stale/undecodable cookie: Get returns a fresh session that replaces it
		s.logger.InfoContext(ctx, "could not decode existing session cookie, starting fresh session", slog.Any("error", err))
	}

	clear(session.Values)
	return saveSession(w, r, session)
}

// GetAccountIDFromSession retrieves the account ID from the session. It returns ErrFailedToGetAccountIDFromSession if the
// session has none, and ErrUndecodableSession if the cookie cannot be decoded.
func (s *SessionAccessor) GetAccountIDFromSession(ctx context.Context, r *http.Request) (int, error) {
	_, span, _ := metrics.SpanFromContext(ctx, "getAccountIDFromSession")
	defer span.End()

	session, err := s.readSession(r)
	if err != nil {
		return 0, err
	}

	sessionAccountID := session.Values["accountID"]
	accountID, ok := sessionAccountID.(int)
	if !ok {
		return 0, ErrFailedToGetAccountIDFromSession
	}

	return accountID, nil
}

// GetSessionVersionFromSession retrieves the account's session version at the time the session was created. Sessions from
// before versions were introduced do not have one.
func (s *SessionAccessor) GetSessionVersionFromSession(ctx context.Context, r *http.Request) (int, error) {
	_, span, _ := metrics.SpanFromContext(ctx, "getSessionVersionFromSession")
	defer span.End()

	session, err := s.readSession(r)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrFailedToGetSessionVersion, err)
	}

	sessionVersion, ok := session.Values["sessionVersion"].(int)
	if !ok {
		return 0, ErrFailedToGetSessionVersion
	}

	return sessionVersion, nil
}

// GetSessionIDFromSession retrieves the random ID of the login. It must not be logged. Sessions from before IDs were
// introduced do not have one.
func (s *SessionAccessor) GetSessionIDFromSession(ctx context.Context, r *http.Request) (string, error) {
	_, span, _ := metrics.SpanFromContext(ctx, "getSessionIDFromSession")
	defer span.End()

	session, err := s.readSession(r)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrFailedToGetSessionID, err)
	}

	sessionID, ok := session.Values["sessionID"].(string)
	if !ok || sessionID == "" {
		return "", ErrFailedToGetSessionID
	}

	return sessionID, nil
}

// SetProfileSessionValues logs the session in as the given profile, under a new session ID. The caller must log the
// error it returns.
func (s *SessionAccessor) SetProfileSessionValues(ctx context.Context, w http.ResponseWriter, r *http.Request, accountID int, sessionVersion int, profileID int, fullName string, email string) error {
	session, err := s.sessionStore.Get(r, sessionName)
	if err != nil {
		// stale/undecodable cookie: Get returns a fresh session we can still use
		s.logger.InfoContext(ctx, "could not decode existing session cookie, starting fresh session", slog.Any("error", err))
	}

	session.Values["sessionID"] = rand.Text()
	session.Values["accountID"] = accountID
	session.Values["sessionVersion"] = sessionVersion
	session.Values["profileID"] = profileID
	session.Values["fullName"] = fullName
	session.Values["email"] = email

	return saveSession(w, r, session)
}

// SetReturnPath remembers the page that the next login opens. The path must be one of the app and must not be chosen by the
// client, because the login redirects to it without checking it. The caller must log the error it returns.
func (s *SessionAccessor) SetReturnPath(w http.ResponseWriter, r *http.Request, path string) error {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "setReturnPath")
	defer span.End()

	session, err := s.sessionStore.Get(r, sessionName)
	if err != nil {
		// stale/undecodable cookie: Get returns a fresh session we can still use
		s.logger.InfoContext(ctx, "could not decode existing session cookie, starting fresh session", slog.Any("error", err))
	}

	session.Values["returnPath"] = path
	session.Values["returnPathExpiresAt"] = time.Now().Add(returnPathMaxAge).Unix()

	return saveSession(w, r, session)
}

// TakeReturnPath returns the path of SetReturnPath and forgets it. It returns an empty string when there is none or it is
// too old.
func (s *SessionAccessor) TakeReturnPath(w http.ResponseWriter, r *http.Request) string {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "takeReturnPath")
	defer span.End()

	// Without a readable cookie the session is a new one, which has no path.
	session, _ := s.sessionStore.Get(r, sessionName)
	path, ok := session.Values["returnPath"].(string)
	if !ok {
		return ""
	}
	expiresAt, _ := session.Values["returnPathExpiresAt"].(int64)

	delete(session.Values, "returnPath")
	delete(session.Values, "returnPathExpiresAt")
	if err := saveSession(w, r, session); err != nil {
		s.logger.ErrorContext(ctx, "failed to forget the return path", slog.Any("error", err))
	}

	if time.Now().Unix() >= expiresAt {
		return ""
	}
	return path
}
