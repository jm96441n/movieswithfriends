package identityaccess

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	"github.com/jm96441n/movieswithfriends/metrics"
	"golang.org/x/crypto/bcrypt"
)

type Account struct {
	ID int
	// Email is normalized, see NormalizeEmail.
	Email    string
	Password []byte
	// SessionVersion is stored in every session of the account. It increases when the password changes, which ends the
	// sessions holding an older version.
	SessionVersion int
}

// LogValue implements slog.LogValuer so that logging the account never exposes the password hash or email.
func (a Account) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("accountID", a.ID))
}

type Profile struct {
	ID        int
	FirstName string
	LastName  string
	CreatedAt time.Time
	Stats     ProfileStats
	Account   Account

	db          *store.ProfileRepository
	invitations InvitationLinker
	auth        *Authenticator
}

// LogValue implements slog.LogValuer so that logging the profile never exposes the name, or the email and password hash of
// its account. Account.LogValue is not enough for that, because slog does not call LogValue on the fields of a struct.
func (p Profile) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("profileID", p.ID),
		slog.Int("accountID", p.Account.ID),
	)
}

type ProfileUpdateReq struct {
	FirstName               string
	LastName                string
	Email                   string
	CurrentPassword         string
	NewPassword             string
	NewPasswordConfirmation string
}

// LogValue implements slog.LogValuer so that logging the request never exposes the passwords, name or email.
func (r ProfileUpdateReq) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("passwordChangeRequested", r.NewPassword != ""),
	)
}

type ProfileStats struct {
	NumberOfParties int
	WatchTime       int
	MoviesWatched   int
}

// InvitationLinker gives a profile the party invitations that were sent to its email before it had that email.
// Invitations belong to partymgmt, which implements this. It gets the transaction of the signup or email change so that
// both succeed or fail together.
type InvitationLinker interface {
	LinkInvitations(ctx context.Context, txn pgx.Tx, idProfile int, email string) error
}

type ProfileService struct {
	db          *store.ProfileRepository
	invitations InvitationLinker
	auth        *Authenticator
}

// NewProfileService returns a service that limits signups, hashes passwords and checks the current password of its profiles
// with auth, which must be the Authenticator that the logins use.
func NewProfileService(db *store.ProfileRepository, invitations InvitationLinker, auth *Authenticator) *ProfileService {
	return &ProfileService{db: db, invitations: invitations, auth: auth}
}

func (p *ProfileService) GetProfileByID(ctx context.Context, profileID int) (*Profile, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profileService.GetProfileByID")
	defer span.End()
	profile, err := p.db.GetProfileByID(ctx, profileID)
	if err != nil {
		if errors.Is(err, store.ErrNoRecord) {
			return &Profile{}, err
		}
		return &Profile{}, err
	}
	prof := convertGetProfileResultToProfile(ctx, profile)
	prof.db = p.db
	prof.invitations = p.invitations
	prof.auth = p.auth

	return prof, nil
}

// CreateProfile signs up a new user. It returns a SignupValidationError or ErrAccountExists if the request is rejected, and
// logs the rejection. After too many signups from the client network it returns a *TooManySignupsError, which it logs too,
// without hashing the password. Any other error is left for the caller to log, and does not count as a signup unless the
// client disconnected after the password was hashed.
//
// The client network is as for Authenticator.Authenticate. If it is unknown, signups are not limited.
func (p *ProfileService) CreateProfile(ctx context.Context, logger *slog.Logger, req SignupReq, client netip.Prefix) (Profile, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profileService.CreateProfile")
	defer span.End()
	req.Email = NormalizeEmail(req.Email)
	err := req.Validate(ctx)
	if err != nil {
		logger.DebugContext(ctx, "signup rejected: invalid request")
		return Profile{}, err
	}

	// Counted before the hashing, so that parallel signups cannot exceed the limit.
	takeBack, err := p.auth.startSignup(ctx, logger, client)
	if err != nil {
		return Profile{}, err
	}

	hashedPassword, err := p.auth.hashPassword(ctx, req.Password)
	if err != nil {
		takeBack()
		return Profile{}, fmt.Errorf("failed to hash password: %w", err)
	}

	res, err := p.db.CreateProfile(ctx, req.Email, req.FirstName, req.LastName, hashedPassword, linkInvitations(p.invitations, req.Email))
	if err != nil {
		if errors.Is(err, store.ErrDuplicateEmailAddress) {
			logger.DebugContext(ctx, "signup rejected: email exists for account")
			return Profile{}, ErrAccountExists
		}
		// A client that disconnects still counts, or it could have any number of passwords hashed by not waiting for them.
		if !errors.Is(ctx.Err(), context.Canceled) {
			takeBack()
		}
		return Profile{}, fmt.Errorf("failed to create account: %w", err)
	}
	return Profile{
		ID:        res.ProfileID,
		FirstName: req.FirstName,
		LastName:  req.LastName,
		Account: Account{
			ID:             res.AccountID,
			Email:          req.Email,
			SessionVersion: res.SessionVersion,
		},
	}, nil
}

// linkInvitations returns a function that links the invitations sent to the email in the transaction it is given.
func linkInvitations(linker InvitationLinker, email string) store.ProfileTxnFunc {
	return func(ctx context.Context, txn pgx.Tx, idProfile int) error {
		err := linker.LinkInvitations(ctx, txn, idProfile, email)
		if err != nil {
			return fmt.Errorf("failed to link invitations: %w", err)
		}
		return nil
	}
}

func hashPassword(password string) ([]byte, error) {
	return bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
}

// Update saves the edited profile and account. The profile must come from ProfileService.GetProfileByID, because changing
// the email also links the invitations sent to the new one. If the request has the email that p was loaded with, the stored
// email stays, even if it has changed since. Afterwards p has the stored email. If the request changes the email or password
// and the password has changed since p was loaded, the current password is incorrect and nothing is saved.
//
// After too many incorrect current passwords for the account, the PasswordError of the ProfileEditValidationError is a
// *TooManyIncorrectPasswordsError, and changes of the email or password are refused without checking the current password.
func (p *Profile) Update(ctx context.Context, logger *slog.Logger, req ProfileUpdateReq) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profile.Update")
	defer span.End()
	logger = logger.With(slog.Int("profileID", p.ID))
	req.Email = NormalizeEmail(req.Email)

	// The check of the current password and the hashing of the new one share the time to wait for others, because the server
	// could not send the response after waiting that long twice.
	passwordCtx, cancel := context.WithTimeout(ctx, maxPasswordCheckWait)
	defer cancel()

	err := p.validateUpdateRequest(passwordCtx, logger, req)
	if err != nil {
		var editErr *ProfileEditValidationError
		if !errors.As(err, &editErr) {
			logger.ErrorContext(ctx, "error validating profile update", slog.Any("error", err))
		}
		return err
	}

	updateProfileAttrs := store.ProfileUpdateAttrs{
		ID:        p.ID,
		FirstName: req.FirstName,
		LastName:  req.LastName,
	}

	updateAccountAttrs := store.AccountUpdateAttrs{ID: p.Account.ID, SessionVersion: p.Account.SessionVersion}

	var onUpdated store.ProfileTxnFunc
	if req.Email != p.Account.Email {
		updateAccountAttrs.Email = req.Email
		onUpdated = linkInvitations(p.invitations, req.Email)
	}

	if req.NewPassword != "" {
		pw, err := p.auth.hashPassword(passwordCtx, req.NewPassword)
		if err != nil {
			logger.ErrorContext(ctx, "error hashing password", slog.Any("error", err))
			return err
		}
		logger.DebugContext(ctx, "setting new password")
		updateAccountAttrs.Password = pw
	}

	updated, err := p.db.UpdateProfile(ctx, updateAccountAttrs, updateProfileAttrs, onUpdated)
	if err != nil {
		if errors.Is(err, store.ErrDuplicateEmailAddress) {
			logger.DebugContext(ctx, "email exists for another account")
			return &ProfileEditValidationError{EmailError: ErrEmailInUse}
		}
		if errors.Is(err, store.ErrSessionVersionChanged) {
			logger.InfoContext(ctx, "password changed while the profile was being updated")
			return &ProfileEditValidationError{PasswordError: ErrCurrentPasswordIncorrect}
		}
		logger.ErrorContext(ctx, "error updating profile and account", slog.Any("error", err))
		return err
	}

	p.FirstName = req.FirstName
	p.LastName = req.LastName
	p.Account.Email = updated.Email
	p.Account.SessionVersion = updated.SessionVersion

	logger.InfoContext(ctx, "updated profile")

	return nil
}

var (
	ErrFirstNameIsRequired       = errors.New("first name is required")
	ErrLastNameIsRequired        = errors.New("last name is required")
	ErrEmailInUse                = errors.New("email is already in use")
	ErrCurrentPasswordIsRequired = errors.New("current password is required")
	ErrCurrentPasswordIncorrect  = errors.New("current password is incorrect")
	ErrNewPasswordMustMatch      = errors.New("new password must match its confirmation")
)

type ProfileEditValidationError struct {
	EmailError            error
	PasswordError         error
	NewPasswordError      error
	NewPasswordMatchError error
	FirstNameError        error
	LastNameError         error
}

func (s *ProfileEditValidationError) Error() string {
	return fmt.Sprintf("profile edit validation error: %#v", s)
}

func (s *ProfileEditValidationError) IsNil() bool {
	return s.EmailError == nil && s.PasswordError == nil && s.NewPasswordError == nil && s.NewPasswordMatchError == nil && s.FirstNameError == nil && s.LastNameError == nil
}

// validateUpdateRequest checks the required fields and their lengths, the format of the email if it is changing, the rules
// for a new password if there is one and, when the email or password is changing, the current password.
func (p *Profile) validateUpdateRequest(ctx context.Context, logger *slog.Logger, req ProfileUpdateReq) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "validateUpdateRequest")
	defer span.End()
	var err ProfileEditValidationError
	err.FirstNameError = validateText(req.FirstName, MaxNameLength, ErrFirstNameIsRequired, ErrFirstNameTooLong)
	err.LastNameError = validateText(req.LastName, MaxNameLength, ErrLastNameIsRequired, ErrLastNameTooLong)
	err.EmailError = ValidateEmail(req.Email)
	if errors.Is(err.EmailError, ErrEmailMalformed) && req.Email == p.Account.Email {
		// Accounts from before the format was checked can still change their name or password.
		err.EmailError = nil
	}

	if req.NewPassword != "" {
		err.NewPasswordError = validatePassword(req.NewPassword)
	}

	if req.NewPassword != req.NewPasswordConfirmation {
		err.NewPasswordMatchError = ErrNewPasswordMustMatch
	}

	passwordChanging := req.NewPassword != "" || req.NewPasswordConfirmation != ""
	if passwordChanging || req.Email != p.Account.Email {
		pwErr := p.verifyCurrentPassword(ctx, logger, req.CurrentPassword)
		var tooManyErr *TooManyIncorrectPasswordsError
		if pwErr != nil && !errors.Is(pwErr, ErrCurrentPasswordIsRequired) && !errors.Is(pwErr, ErrCurrentPasswordIncorrect) && !errors.As(pwErr, &tooManyErr) {
			return pwErr
		}
		err.PasswordError = pwErr
	}

	if !err.IsNil() {
		return &err
	}

	return nil
}

func (p *Profile) verifyCurrentPassword(ctx context.Context, logger *slog.Logger, password string) error {
	if password == "" {
		return ErrCurrentPasswordIsRequired
	}

	return p.auth.checkCurrentPassword(ctx, logger, p.Account, password)
}

func convertGetProfileResultToProfile(ctx context.Context, res store.GetProfileResult) *Profile {
	_, span, _ := metrics.SpanFromContext(ctx, "convertGetProfileResultToProfile")
	defer span.End()
	return &Profile{
		ID:        res.ID,
		FirstName: res.FirstName,
		LastName:  res.LastName,
		CreatedAt: res.CreatedAt,
		Account: Account{
			ID:             res.AccountID,
			Email:          res.AccountEmail,
			Password:       res.AccountPassword,
			SessionVersion: res.SessionVersion,
		},
	}
}
