package identityaccess

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	"github.com/jm96441n/movieswithfriends/metrics"
	"golang.org/x/crypto/bcrypt"
)

// Longest values, in characters, that fit the columns of the accounts and profiles tables.
const (
	MaxNameLength  = 100
	MaxEmailLength = 100
)

// MaxPasswordBytes is the longest password bcrypt can hash. Unlike the lengths above it counts bytes, so accented letters
// and emoji use up more than one.
const MaxPasswordBytes = 72

type SignupReq struct {
	Email     string `json:"email"`
	Password  string `json:"password"`
	FirstName string `json:"firstName"`
	LastName  string `json:"lastName"`
}

// LogValue implements slog.LogValuer so that logging the request never exposes the password, name or email.
func (s SignupReq) LogValue() slog.Value {
	return slog.StringValue("[redacted]")
}

type SignupValidationError struct {
	EmailError     error
	PasswordError  error
	FirstNameError error
	LastNameError  error
}

func (s *SignupValidationError) Error() string {
	return fmt.Sprintf("signup validation error: %#v", s)
}

func (s *SignupValidationError) IsNil() bool {
	return s.EmailError == nil && s.PasswordError == nil && s.FirstNameError == nil && s.LastNameError == nil
}

func (s *SignupValidationError) Is(err error) bool {
	_, ok := err.(*SignupValidationError)
	return ok
}

var (
	ErrEmptyEmail                   = errors.New("email is required")
	ErrPasswordTooShort             = errors.New("password must be at least 8 characters long")
	ErrPasswordTooLong              = fmt.Errorf("password must be %d bytes or fewer", MaxPasswordBytes)
	ErrPasswordMissingNumber        = errors.New("password must contain at least one number")
	ErrPasswordMissingUppercaseChar = errors.New("password must contain at least one uppercase character")
	ErrMissingFirstName             = errors.New("first name is required")
	ErrMissingLastName              = errors.New("last name is required")
	ErrFirstNameTooLong             = fmt.Errorf("first name must be %d characters or fewer", MaxNameLength)
	ErrLastNameTooLong              = fmt.Errorf("last name must be %d characters or fewer", MaxNameLength)
	ErrEmailTooLong                 = fmt.Errorf("email must be %d characters or fewer", MaxEmailLength)
	ErrEmailMalformed               = errors.New("email is not a valid address")

	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrAccountExists      = errors.New("account already exists")
)

var numRegex = regexp.MustCompile("[0-9]+")

func (s SignupReq) Validate(ctx context.Context) error {
	_, span, _ := metrics.SpanFromContext(ctx, "signupReq.Validate")
	defer span.End()
	var err SignupValidationError
	err.EmailError = ValidateEmail(s.Email)
	err.PasswordError = validatePassword(s.Password)

	err.FirstNameError = validateText(s.FirstName, MaxNameLength, ErrMissingFirstName, ErrFirstNameTooLong)
	err.LastNameError = validateText(s.LastName, MaxNameLength, ErrMissingLastName, ErrLastNameTooLong)

	if !err.IsNil() {
		return &err
	}

	return nil
}

// validateText returns errMissing if value is empty and errTooLong if it has more than maxLength characters. Like Postgres,
// it counts characters rather than bytes.
func validateText(value string, maxLength int, errMissing, errTooLong error) error {
	if value == "" {
		return errMissing
	}

	if utf8.RuneCountInString(value) > maxLength {
		return errTooLong
	}

	return nil
}

// validatePassword applies the rules for new passwords. The minimum length counts characters, the maximum counts bytes.
// Existing passwords may not follow the rules, so it must not be used to check credentials.
func validatePassword(password string) error {
	var err error
	if utf8.RuneCountInString(password) < 8 {
		err = errors.Join(err, ErrPasswordTooShort)
	}

	if len(password) > MaxPasswordBytes {
		err = errors.Join(err, ErrPasswordTooLong)
	}

	if strings.ToLower(password) == password || strings.ToUpper(password) == password {
		err = errors.Join(err, ErrPasswordMissingUppercaseChar)
	}

	if len(numRegex.FindAllString(password, -1)) == 0 {
		err = errors.Join(err, ErrPasswordMissingNumber)
	}

	if err != nil {
		return err
	}

	return nil
}

// comparePassword returns nil if the password matches the stored hash and bcrypt.ErrMismatchedHashAndPassword if it does
// not. Its errors never contain parts of the stored value, so they are safe to log.
func comparePassword(hash []byte, password string) error {
	err := bcrypt.CompareHashAndPassword(hash, []byte(password))
	if err == nil && len(password) > MaxPasswordBytes {
		// bcrypt ignores everything after its limit, so only the start of the password matched.
		return bcrypt.ErrMismatchedHashAndPassword
	}
	if err == nil || errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) || errors.Is(err, bcrypt.ErrHashTooShort) {
		return err
	}
	// Other bcrypt errors quote parts of the stored value, so only the type is safe to report.
	return fmt.Errorf("stored hash is malformed (%T)", err)
}

// dummyPasswordHash is compared with the password when there is no account, so that the response takes as long as for an
// incorrect password. Its cost must be the one hashPassword uses.
const dummyPasswordHash = "$2a$10$FvVyYdSoC3xBo1Vv08ZgDetmm4BUopomKtMArDxQtdBbZ5NIrM4y6"

// maxPasswordCheckWait limits how long a request waits for the password checks and hashing of others. It must stay
// well below the WriteTimeout of the server, which does not cancel the context of the request: one that waits longer would
// still use the CPU, but its response could no longer be sent.
const maxPasswordCheckWait = 5 * time.Second

// Authenticator checks credentials and sessions, and hashes new passwords. It must not be copied, and all logins, signups
// and profile updates must use the same one, because it counts their attempts and limits how many use the CPU.
type Authenticator struct {
	ProfileRepository *store.ProfileRepository

	attempts loginAttempts
	// clientAttempts counts by client network.
	clientAttempts loginAttempts
	// currentPasswordAttempts counts the current passwords in profile updates by account ID. It is separate from the
	// logins, so that somebody who only knows the email cannot stop the owner from changing the password.
	currentPasswordAttempts loginAttempts
	// signupAttempts counts the signups by client network. It is separate from the logins, so that neither can stop
	// the other.
	signupAttempts loginAttempts

	// passwordChecks has an element for each request whose password is being checked or hashed. Use startPasswordCheck to
	// access it.
	passwordChecks     chan struct{}
	initPasswordChecks sync.Once

	// compare replaces comparePassword in tests.
	compare func(hash []byte, password string) error
	// hash replaces hashPassword in tests.
	hash func(password string) ([]byte, error)
}

// Authenticate returns the profile with the given email and password, or ErrInvalidCredentials if there is none. After
// too many failures with the email or from the client network it returns a *TooManyFailedLoginsError without checking the
// password. It logs both, because the error does not always say why credentials were rejected. Any other error is left for
// the caller to log, and does not count as a failure.
//
// The client network is the range of addresses that counts as one client. If it is unknown, pass the zero value, and only
// the failures with the email are limited.
func (a *Authenticator) Authenticate(ctx context.Context, logger *slog.Logger, email, password string, client netip.Prefix) (*Profile, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "authenticator.Authenticate")
	defer span.End()

	// The client comes first, so that one that is refused cannot affect the count of the email, not even briefly.
	var clientAttempt loginAttempt
	if client.IsValid() {
		var retryAfter time.Duration
		clientAttempt, retryAfter = a.clientAttempts.start(client.String(), MaxFailedLoginsPerClient)
		if retryAfter > 0 {
			logger.WarnContext(ctx, "login refused: too many failed logins from the client network", slog.Duration("retryAfter", retryAfter))
			return nil, &TooManyFailedLoginsError{RetryAfter: retryAfter, ByClient: true}
		}
	}

	email = NormalizeEmail(email)
	attempt, retryAfter := a.attempts.start(email, MaxFailedLogins)
	if retryAfter > 0 {
		a.clientAttempts.takeBack(clientAttempt)
		logger.WarnContext(ctx, "login refused: too many failed logins with the email", slog.Duration("retryAfter", retryAfter))
		return nil, &TooManyFailedLoginsError{RetryAfter: retryAfter}
	}

	takeBack := func() {
		a.attempts.takeBack(attempt)
		a.clientAttempts.takeBack(clientAttempt)
	}

	res, err := a.ProfileRepository.GetProfileByEmail(ctx, email)
	accountNotFound := errors.Is(err, store.ErrNoRecord)
	if err != nil && !accountNotFound {
		takeBack()
		return nil, fmt.Errorf("failed to find profile by email: %w", err)
	}

	endPasswordCheck, err := a.startPasswordCheck(ctx)
	if err != nil {
		takeBack()
		return nil, fmt.Errorf("failed to wait for other password checks: %w", err)
	}
	defer endPasswordCheck()

	if accountNotFound {
		// Only the time this takes matters. There is no account to log in to, even if the password matches.
		_ = a.comparePassword([]byte(dummyPasswordHash), password)
		logger.InfoContext(ctx, "login rejected: account not found")
		return nil, ErrInvalidCredentials
	}

	profile := convertGetProfileResultToProfile(ctx, res)
	profile.db = a.ProfileRepository

	err = a.comparePassword(profile.Account.Password, password)
	if err != nil {
		if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			logger.InfoContext(ctx, "login rejected: incorrect password", slog.Int("profileID", profile.ID))
			return nil, fmt.Errorf("%w: %s", ErrInvalidCredentials, err)
		}
		takeBack()
		return nil, fmt.Errorf("failed to compare password of profile %d: %w", profile.ID, err)
	}

	a.attempts.clear(email)
	// The other failures of the client still count, or an attacker could reset them by logging in to an own account.
	a.clientAttempts.takeBack(clientAttempt)
	return profile, nil
}

// checkCurrentPassword returns ErrCurrentPasswordIncorrect if the password is not the one of the account. After too many of
// those it returns a *TooManyIncorrectPasswordsError without checking the password. It logs both. Any other error is left
// for the caller to log, and does not count as a failure.
func (a *Authenticator) checkCurrentPassword(ctx context.Context, logger *slog.Logger, account Account, password string) error {
	key := strconv.Itoa(account.ID)
	attempt, retryAfter := a.currentPasswordAttempts.start(key, MaxFailedLogins)
	if retryAfter > 0 {
		logger.WarnContext(ctx, "profile update refused: too many incorrect current passwords", slog.Duration("retryAfter", retryAfter))
		return &TooManyIncorrectPasswordsError{RetryAfter: retryAfter}
	}

	endPasswordCheck, err := a.startPasswordCheck(ctx)
	if err != nil {
		a.currentPasswordAttempts.takeBack(attempt)
		return fmt.Errorf("failed to wait for other password checks: %w", err)
	}
	defer endPasswordCheck()

	err = a.comparePassword(account.Password, password)
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		logger.InfoContext(ctx, "profile update rejected: incorrect current password")
		return ErrCurrentPasswordIncorrect
	}
	if err != nil {
		a.currentPasswordAttempts.takeBack(attempt)
		return fmt.Errorf("failed to verify current password: %w", err)
	}

	a.currentPasswordAttempts.clear(key)
	return nil
}

func (a *Authenticator) comparePassword(hash []byte, password string) error {
	if a.compare != nil {
		return a.compare(hash, password)
	}
	return comparePassword(hash, password)
}

// startSignup counts a signup from the client network and returns a function that takes it back. After too many it counts
// nothing and returns a *TooManySignupsError, which it logs. If the client is unknown, the signup is not limited.
func (a *Authenticator) startSignup(ctx context.Context, logger *slog.Logger, client netip.Prefix) (takeBack func(), err error) {
	if !client.IsValid() {
		return func() {}, nil
	}

	attempt, retryAfter := a.signupAttempts.start(client.String(), MaxSignupsPerClient)
	if retryAfter > 0 {
		logger.WarnContext(ctx, "signup refused: too many signups from the client network", slog.Duration("retryAfter", retryAfter))
		return nil, &TooManySignupsError{RetryAfter: retryAfter}
	}
	return func() { a.signupAttempts.takeBack(attempt) }, nil
}

// hashPassword hashes a new password. It waits like a password check, so the caller must not be in one.
func (a *Authenticator) hashPassword(ctx context.Context, password string) ([]byte, error) {
	endPasswordCheck, err := a.startPasswordCheck(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to wait for other password checks: %w", err)
	}
	defer endPasswordCheck()

	if a.hash != nil {
		return a.hash(password)
	}
	return hashPassword(password)
}

// startPasswordCheck waits until fewer requests are checking or hashing a password than there are CPUs, so that parallel
// ones do not pile up on them. The caller must call end afterwards. It fails if it has to wait and ctx is done or
// maxPasswordCheckWait is over first.
func (a *Authenticator) startPasswordCheck(ctx context.Context) (end func(), err error) {
	a.initPasswordChecks.Do(func() { a.passwordChecks = make(chan struct{}, runtime.GOMAXPROCS(0)) })

	end = func() { <-a.passwordChecks }
	select {
	case a.passwordChecks <- struct{}{}:
		return end, nil
	default:
	}

	ctx, cancel := context.WithTimeout(ctx, maxPasswordCheckWait)
	defer cancel()

	select {
	case a.passwordChecks <- struct{}{}:
		return end, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// IsSessionCurrent reports whether a session may still be used for the account. It may not once it was revoked, the
// password has changed or the account is gone.
func (a *Authenticator) IsSessionCurrent(ctx context.Context, accountID, sessionVersion int, sessionID string) (bool, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "authenticator.IsSessionCurrent")
	defer span.End()
	current, err := a.ProfileRepository.IsSessionCurrent(ctx, accountID, sessionVersion, hashSessionID(sessionID))
	if err != nil {
		return false, err
	}
	return current, nil
}

// RevokeSession makes IsSessionCurrent reject the session until expiresAt, by when its cookie must have expired. It also
// deletes the revocations that are no longer needed.
func (a *Authenticator) RevokeSession(ctx context.Context, logger *slog.Logger, sessionID string, expiresAt time.Time) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "authenticator.RevokeSession")
	defer span.End()

	err := a.ProfileRepository.RevokeSession(ctx, hashSessionID(sessionID), expiresAt)
	if err != nil {
		return fmt.Errorf("failed to store the revoked session: %w", err)
	}

	// The session is revoked either way, and the next revocation tries again.
	err = a.ProfileRepository.DeleteExpiredRevocations(ctx, time.Now())
	if err != nil {
		logger.ErrorContext(ctx, "failed to delete expired session revocations", slog.Any("error", err))
	}

	return nil
}

// hashSessionID returns the form in which session IDs are stored, so that the database does not contain the IDs. They are
// random, so they need no salt or slow hash.
func hashSessionID(sessionID string) []byte {
	hash := sha256.Sum256([]byte(sessionID))
	return hash[:]
}
