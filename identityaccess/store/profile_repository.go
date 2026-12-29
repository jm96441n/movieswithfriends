package store

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/metrics"
)

type ProfileRepository struct {
	db *pgxpool.Pool
}

const pgUniqueViolationCode = "23505"

var (
	ErrNoRecord              = errors.New("store: no matching record found")
	ErrDuplicateEmailAddress = errors.New("email address already exists")
	ErrSessionVersionChanged = errors.New("store: session version of the account has changed")
)

func NewProfileRepository(db *pgxpool.Pool) *ProfileRepository {
	return &ProfileRepository{db: db}
}

type GetProfileResult struct {
	ID              int
	FirstName       string
	LastName        string
	CreatedAt       time.Time
	AccountID       int
	AccountEmail    string
	AccountPassword []byte
	SessionVersion  int
}

// LogValue implements slog.LogValuer so that logging the result never exposes the password hash, name or email.
func (r GetProfileResult) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("profileID", r.ID),
		slog.Int("accountID", r.AccountID),
	)
}

const getProfileByIDQuery = `
  select 
    profiles.id_profile,
    profiles.first_name,
    profiles.last_name,
    profiles.created_at,
    accounts.id_account,
    accounts.email,
    accounts.password,
    accounts.session_version
  from profiles
  join accounts on profiles.id_account = accounts.id_account
  where profiles.id_profile = $1`

func (p *ProfileRepository) GetProfileByID(ctx context.Context, profileID int) (GetProfileResult, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profileRepository.GetProfileByID")
	defer span.End()
	res := GetProfileResult{}

	err := p.db.QueryRow(ctx, getProfileByIDQuery, profileID).
		Scan(&res.ID, &res.FirstName, &res.LastName, &res.CreatedAt, &res.AccountID, &res.AccountEmail, &res.AccountPassword, &res.SessionVersion)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return GetProfileResult{}, ErrNoRecord
		}

		return GetProfileResult{}, err
	}

	return res, nil
}

const getProfileByEmailQuery = `
  select 
    profiles.id_profile,
    profiles.first_name,
    profiles.last_name,
    profiles.created_at,
    accounts.id_account,
    accounts.email,
    accounts.password,
    accounts.session_version
  from profiles
  join accounts on profiles.id_account = accounts.id_account
  where accounts.email = $1`

// GetProfileByEmail expects a normalized email, which is how accounts store it.
func (p *ProfileRepository) GetProfileByEmail(ctx context.Context, email string) (GetProfileResult, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profileRepository.GetProfileByEmail")
	defer span.End()
	res := GetProfileResult{}
	err := p.db.QueryRow(ctx, getProfileByEmailQuery, email).
		Scan(&res.ID, &res.FirstName, &res.LastName, &res.CreatedAt, &res.AccountID, &res.AccountEmail, &res.AccountPassword, &res.SessionVersion)
	if err != nil {
		if err == pgx.ErrNoRows {
			return GetProfileResult{}, ErrNoRecord
		}
		return GetProfileResult{}, err
	}
	return res, nil
}

type GetProfileStatsResult struct {
	NumParties    int
	WatchTime     int
	MoviesWatched int
}

const getNumPartiesForProfileQuery = `select count(*) from party_members where id_member = $1;`

const getTotalWatchTimeQuery = `
  select coalesce(sum(movies.runtime), 0), count(movies.*) from movies
  join party_movies on party_movies.id_movie = movies.id_movie
  join party_members on party_members.id_party = party_movies.id_party
  where party_members.id_member = $1 AND party_movies.watch_status = 'watched';
`

func (p *ProfileRepository) GetProfileStats(ctx context.Context, logger *slog.Logger, profileID int) (GetProfileStatsResult, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profileRepository.GetProfileStats")
	defer span.End()
	res := GetProfileStatsResult{}
	err := p.db.QueryRow(ctx, getNumPartiesForProfileQuery, profileID).Scan(&res.NumParties)
	if err != nil {
		logger.DebugContext(ctx, "failed to get num parties for profile", slog.Any("error", err))
		return GetProfileStatsResult{}, err
	}
	err = p.db.QueryRow(ctx, getTotalWatchTimeQuery, profileID).Scan(&res.WatchTime, &res.MoviesWatched)
	if err != nil {
		logger.DebugContext(ctx, "failed to get total watch time", slog.Any("error", err))
		return GetProfileStatsResult{}, err
	}
	return res, nil
}

type CreateProfileResult struct {
	AccountID      int
	ProfileID      int
	SessionVersion int
}

// ProfileTxnFunc runs in the read committed transaction that creates or updates a profile.
type ProfileTxnFunc func(ctx context.Context, txn pgx.Tx, idProfile int) error

// CreateProfile creates an account with its profile. The database only accepts a normalized email. If onCreated is
// set and fails, neither is created.
func (p *ProfileRepository) CreateProfile(ctx context.Context, email, firstName, lastName string, password []byte, onCreated ProfileTxnFunc) (CreateProfileResult, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profileRepository.CreateProfile")
	defer span.End()
	txn, err := p.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return CreateProfileResult{}, err
	}

	defer txn.Rollback(ctx)

	res := CreateProfileResult{}

	res.AccountID, res.SessionVersion, err = p.createAccountWithTxn(ctx, txn, email, password)
	if err != nil {
		return CreateProfileResult{}, err
	}

	res.ProfileID, err = p.createProfileWithTxn(ctx, txn, firstName, lastName, res.AccountID)
	if err != nil {
		return CreateProfileResult{}, err
	}

	if onCreated != nil {
		err = onCreated(ctx, txn, res.ProfileID)
		if err != nil {
			return CreateProfileResult{}, err
		}
	}

	err = txn.Commit(ctx)
	if err != nil {
		return CreateProfileResult{}, err
	}

	return res, nil
}

const insertProfileQuery = `insert into profiles (first_name, last_name, id_account) values ($1, $2, $3) returning id_profile`

func (p *ProfileRepository) createProfileWithTxn(ctx context.Context, txn pgx.Tx, firstName, lastName string, accountID int) (int, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profileRepository.createProfileWithTxn")
	defer span.End()
	var profileID int

	err := txn.QueryRow(ctx, insertProfileQuery, firstName, lastName, accountID).Scan(&profileID)
	if err != nil {
		return 0, err
	}
	return profileID, nil
}

// insertAccountQuery returns no row if the email is taken. A unique violation would write the email to the Postgres log.
const insertAccountQuery = `
  insert into accounts (email, password) values ($1, $2)
  on conflict (email) do nothing
  returning id_account, session_version`

// createAccountWithTxn returns the ID and the session version of the new account, or ErrDuplicateEmailAddress if the email
// is taken.
func (p *ProfileRepository) createAccountWithTxn(ctx context.Context, txn pgx.Tx, email string, password []byte) (int, int, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profileRepository.createAccountWithTxn")
	defer span.End()
	var accountID, sessionVersion int

	err := txn.QueryRow(ctx, insertAccountQuery, email, password).Scan(&accountID, &sessionVersion)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, 0, ErrDuplicateEmailAddress
		}
		return 0, 0, err
	}

	return accountID, sessionVersion, nil
}

const isSessionCurrentQuery = `
  SELECT EXISTS(select 1 from accounts where id_account = $1 and session_version = $2)
  AND NOT EXISTS(select 1 from revoked_sessions where session_id_hash = $3)`

// IsSessionCurrent reports whether the account exists, still has the given session version, and the session is not revoked.
func (p *ProfileRepository) IsSessionCurrent(ctx context.Context, accountID, sessionVersion int, sessionIDHash []byte) (bool, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profileRepository.IsSessionCurrent")
	defer span.End()
	var current bool

	err := p.db.QueryRow(ctx, isSessionCurrentQuery, accountID, sessionVersion, sessionIDHash).Scan(&current)

	return current, err
}

const revokeSessionQuery = `
  INSERT INTO revoked_sessions (session_id_hash, expires_at) VALUES ($1, $2)
  ON CONFLICT (session_id_hash) DO UPDATE SET expires_at = greatest(revoked_sessions.expires_at, excluded.expires_at)`

// RevokeSession stores that the session may no longer be used. Revoking it again never shortens the revocation.
func (p *ProfileRepository) RevokeSession(ctx context.Context, sessionIDHash []byte, expiresAt time.Time) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profileRepository.RevokeSession")
	defer span.End()

	_, err := p.db.Exec(ctx, revokeSessionQuery, sessionIDHash, expiresAt)
	return err
}

// DeleteExpiredRevocations deletes the revocations that expired before now.
func (p *ProfileRepository) DeleteExpiredRevocations(ctx context.Context, now time.Time) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profileRepository.DeleteExpiredRevocations")
	defer span.End()

	_, err := p.db.Exec(ctx, `DELETE FROM revoked_sessions WHERE expires_at < $1`, now)
	return err
}

// AccountUpdateAttrs has the new values of an account. An empty Email or Password keeps the stored one, so that a save that
// does not change it cannot undo a change that was saved in the meantime.
type AccountUpdateAttrs struct {
	ID       int
	Email    string
	Password []byte
	// SessionVersion is the version that was loaded together with the password hash that the current password was checked
	// against. It is only used, and then required, when Email or Password is set.
	SessionVersion int
}

// LogValue implements slog.LogValuer so that logging the attributes never exposes the password hash or email.
func (a AccountUpdateAttrs) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("accountID", a.ID))
}

type ProfileUpdateAttrs struct {
	ID        int
	FirstName string
	LastName  string
}

// LogValue implements slog.LogValuer so that logging the attributes never exposes the name.
func (a ProfileUpdateAttrs) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("profileID", a.ID))
}

// UpdateProfileResult has the stored values of the account after an update.
type UpdateProfileResult struct {
	Email          string
	SessionVersion int
}

// LogValue implements slog.LogValuer so that logging the result never exposes the email.
func (r UpdateProfileResult) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("sessionVersion", r.SessionVersion))
}

const getUpdatedAccountQuery = `select email, session_version from accounts where id_account = $1`

// UpdateProfile updates the account and profile. The account's session version increases when the password is updated. The
// database only accepts a normalized email. If onUpdated is set and fails, neither is updated. Neither is updated either if
// the email or password is set and the account has another session version, which returns ErrSessionVersionChanged.
func (p *ProfileRepository) UpdateProfile(ctx context.Context, accountAttrs AccountUpdateAttrs, profileAttrs ProfileUpdateAttrs, onUpdated ProfileTxnFunc) (UpdateProfileResult, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profileRepository.UpdateProfile")
	defer span.End()
	txn, err := p.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return UpdateProfileResult{}, err
	}

	defer txn.Rollback(ctx)

	err = updateAccount(ctx, txn, accountAttrs)
	if err != nil {
		return UpdateProfileResult{}, err
	}

	err = updateProfile(ctx, txn, profileAttrs)
	if err != nil {
		return UpdateProfileResult{}, err
	}

	// Every update locks the profile until it commits, so this reads what the updates that commit before this one stored.
	res := UpdateProfileResult{}
	err = txn.QueryRow(ctx, getUpdatedAccountQuery, accountAttrs.ID).Scan(&res.Email, &res.SessionVersion)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return UpdateProfileResult{}, ErrNoRecord
		}
		return UpdateProfileResult{}, err
	}

	if onUpdated != nil {
		err = onUpdated(ctx, txn, profileAttrs.ID)
		if err != nil {
			return UpdateProfileResult{}, err
		}
	}

	err = txn.Commit(ctx)
	if err != nil {
		return UpdateProfileResult{}, err
	}

	return res, nil
}

// lockAccountQuery takes the lock that changing the email needs, so that it does not have to be upgraded.
const lockAccountQuery = `select session_version from accounts where id_account = $1 for update`

const isEmailTakenQuery = `select exists(select 1 from accounts where email = $1 and id_account <> $2)`

const updatePasswordQuery = `update accounts set password = $1, session_version = session_version + 1 where id_account = $2`

// updateAccount only writes the attributes that are set.
func updateAccount(ctx context.Context, txn pgx.Tx, attrs AccountUpdateAttrs) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profileRepository.updateAccount")
	defer span.End()

	if attrs.Email == "" && len(attrs.Password) == 0 {
		return nil
	}

	// The lock keeps the password from changing between this check and the commit.
	var sessionVersion int
	err := txn.QueryRow(ctx, lockAccountQuery, attrs.ID).Scan(&sessionVersion)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoRecord
		}
		return err
	}
	if sessionVersion != attrs.SessionVersion {
		return ErrSessionVersionChanged
	}

	if attrs.Email != "" {
		err := updateEmail(ctx, txn, attrs.ID, attrs.Email)
		if err != nil {
			return err
		}
	}

	if len(attrs.Password) > 0 {
		_, err := txn.Exec(ctx, updatePasswordQuery, attrs.Password, attrs.ID)
		if err != nil {
			return err
		}
	}

	return nil
}

func updateEmail(ctx context.Context, txn pgx.Tx, idAccount int, email string) error {
	// The unique constraint would also reject a taken email, but the violation writes the email to the Postgres log. That
	// can still happen, but only when another transaction takes the email at the same time.
	var taken bool
	err := txn.QueryRow(ctx, isEmailTakenQuery, email, idAccount).Scan(&taken)
	if err != nil {
		return err
	}
	if taken {
		return ErrDuplicateEmailAddress
	}

	_, err = txn.Exec(ctx, `update accounts set email = $1 where id_account = $2`, email, idAccount)
	return handleUniqueConstraintForEmail(err)
}

func handleUniqueConstraintForEmail(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if pgErr.Code == pgUniqueViolationCode {
			if pgErr.ConstraintName == "unique_email_addresses" {
				return ErrDuplicateEmailAddress
			}
		}
	}

	return err
}

func updateProfile(ctx context.Context, txn pgx.Tx, attrs ProfileUpdateAttrs) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "profileRepository.updateProfile")
	defer span.End()
	_, err := txn.Exec(ctx, `update profiles set first_name = $1, last_name = $2 where id_profile = $3`, attrs.FirstName, attrs.LastName, attrs.ID)
	if err != nil {
		return err
	}

	return nil
}
