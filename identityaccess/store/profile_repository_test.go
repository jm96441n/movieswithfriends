package store_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jm96441n/movieswithfriends/identityaccess/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

const baseSchemaName = "profile_repository"

func TestGetProfileByID(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	schemaName := fmt.Sprintf("%s_get_profile_by_id_schema", baseSchemaName)
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)

	t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })
	expectedFirstName := "FistName"
	expectedLastName := "LastName"
	expectedEmail := "email@email.com"
	expectedPassword := []byte("password")

	existingProfileID, existingAccountID, createdAt := seedProfile(ctx, t, connPool, expectedFirstName, expectedLastName, expectedEmail, []byte(expectedPassword))
	cases := map[string]struct {
		profileID   int
		expectedErr error
		want        store.GetProfileResult
	}{
		"profileExists": {
			profileID:   existingProfileID,
			expectedErr: nil,
			want: store.GetProfileResult{
				ID:              existingProfileID,
				FirstName:       expectedFirstName,
				LastName:        expectedLastName,
				CreatedAt:       createdAt,
				AccountEmail:    expectedEmail,
				AccountID:       existingAccountID,
				AccountPassword: expectedPassword,
			},
		},
		"profileDoesNotExist": {
			profileID:   0,
			expectedErr: store.ErrNoRecord,
		},
	}

	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			repo := store.NewProfileRepository(connPool)

			got, err := repo.GetProfileByID(ctx, testCase.profileID)

			testhelpers.Assert(t, errors.Is(err, testCase.expectedErr), "expected error %v, got %v", testCase.expectedErr, err)

			testhelpers.Assert(t, got.FirstName == testCase.want.FirstName, "expected %v, got %v", testCase.want.FirstName, got.FirstName)
			testhelpers.Assert(t, got.LastName == testCase.want.LastName, "expected %v, got %v", testCase.want.LastName, got.LastName)
			testhelpers.Assert(t, got.AccountEmail == testCase.want.AccountEmail, "expected %v, got %v", testCase.want.AccountEmail, got.AccountEmail)
			testhelpers.Assert(t, got.CreatedAt.Equal(testCase.want.CreatedAt), "expected %v, got %v", testCase.want.CreatedAt, got.CreatedAt)
			testhelpers.Assert(t, bytes.Equal(got.AccountPassword, testCase.want.AccountPassword), "expected %v, got %v", testCase.want.AccountPassword, got.AccountPassword)
		})
	}
}

func TestGetProfileByEmail(t *testing.T) {
	t.Parallel()
	schemaName := fmt.Sprintf("%s_get_profile_by_email_schema", baseSchemaName)
	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)

	t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })

	existingProfileID, existingAccountID, _ := seedProfile(ctx, t, connPool, "FirstName", "LastName", "email@email.com", []byte("password"))
	cases := map[string]struct {
		profileEmail string
		expectedErr  error
		want         store.GetProfileResult
	}{
		"profileExists": {
			profileEmail: "email@email.com",
			expectedErr:  nil,
			want: store.GetProfileResult{
				ID:              existingProfileID,
				AccountEmail:    "email@email.com",
				AccountID:       existingAccountID,
				AccountPassword: []byte("password"),
			},
		},
		"profileDoesNotExist": {
			profileEmail: "doesnotExist@none.com",
			expectedErr:  store.ErrNoRecord,
		},
	}

	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			repo := store.NewProfileRepository(connPool)

			got, err := repo.GetProfileByEmail(ctx, testCase.profileEmail)

			testhelpers.Assert(t, errors.Is(err, testCase.expectedErr), "expected error %v, got %v", testCase.expectedErr, err)

			resultEqual := func(g, w store.GetProfileResult) bool {
				return g.ID == w.ID &&
					g.AccountEmail == w.AccountEmail &&
					g.AccountID == w.AccountID &&
					bytes.Equal(g.AccountPassword, w.AccountPassword)
			}

			testhelpers.Assert(t, resultEqual(got, testCase.want), "expected %v, got %v", testCase.want, got)
		})
	}
}

func TestCreateProfile(t *testing.T) {
	ctx := context.Background()

	testCases := map[string]struct {
		expectedErr     error
		newProfileEmail string
	}{
		"sucessfullyCreateProfile": {
			expectedErr:     nil,
			newProfileEmail: "newemail@email.com",
		},
		"duplicateEmailCausesError": {
			expectedErr:     store.ErrDuplicateEmailAddress,
			newProfileEmail: "email@email.com",
		},
	}

	for name, testCase := range testCases {
		t.Run(name, func(tt *testing.T) {
			tt.Parallel()
			schemaName := fmt.Sprintf("%s_create_%s", baseSchemaName, name)
			connPool := testhelpers.SetupConnPool(ctx, tt, schemaName)
			tt.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, tt, connPool, schemaName) })

			// seed existing profile
			_, _, _ = seedProfile(ctx, tt, connPool, "FirstName", "LastName", "email@email.com", []byte("password"))
			repo := store.NewProfileRepository(connPool)

			actual, err := repo.CreateProfile(ctx, testCase.newProfileEmail, "FirstName", "LastName", []byte("password"), nil)

			testhelpers.Assert(tt, errors.Is(err, testCase.expectedErr), "expected error %v, got %v", testCase.expectedErr, err)

			// ensure we get some id > 0 back
			if err == nil {
				testhelpers.Assert(tt, actual.AccountID > 0, "expected AccountID > 0, got %v", actual.AccountID)
				testhelpers.Assert(tt, actual.ProfileID > 0, "expected ProfileID > 0, got %v", actual.ProfileID)

				saved, err := repo.GetProfileByID(ctx, actual.ProfileID)
				testhelpers.Ok(tt, err, "failed to get the new profile")
				testhelpers.Equals(tt, 1, actual.SessionVersion)
				testhelpers.Equals(tt, saved.SessionVersion, actual.SessionVersion)
			}
		})
	}
}

func TestIsSessionCurrent(t *testing.T) {
	t.Parallel()
	schemaName := fmt.Sprintf("%s_is_session_current_schema", baseSchemaName)
	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	t.Cleanup(func() { testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName) })

	_, existingAccountID, _ := seedProfile(ctx, t, connPool, "FirstName", "LastName", "email@email.com", []byte("password"))

	testCases := map[string]struct {
		want           bool
		accountID      int
		sessionVersion int
		sessionIDHash  []byte
	}{
		"currentVersion": {
			want:           true,
			accountID:      existingAccountID,
			sessionVersion: 1,
		},
		"otherVersion": {
			want:           false,
			accountID:      existingAccountID,
			sessionVersion: 2,
		},
		"revokedSession": {
			want:           false,
			accountID:      existingAccountID,
			sessionVersion: 1,
			sessionIDHash:  []byte("revoked"),
		},
		"zeroVersion": {
			want:           false,
			accountID:      existingAccountID,
			sessionVersion: 0,
		},
		"accountDoesNotExist": {
			want:           false,
			accountID:      0,
			sessionVersion: 1,
		},
	}

	err := store.NewProfileRepository(connPool).RevokeSession(ctx, []byte("revoked"), time.Now().Add(time.Hour))
	testhelpers.Ok(t, err, "failed to revoke session")

	for name, testCase := range testCases {
		t.Run(name, func(t *testing.T) {
			repo := store.NewProfileRepository(connPool)

			got, err := repo.IsSessionCurrent(ctx, testCase.accountID, testCase.sessionVersion, testCase.sessionIDHash)

			testhelpers.Ok(t, err, "failed to check the session version")
			testhelpers.Assert(t, got == testCase.want, "expected %v, got %v", testCase.want, got)
		})
	}
}

func TestUpdateProfile(t *testing.T) {
	ctx := context.Background()

	originalFirstName := "FirstName"
	originalLastName := "LastName"
	originalEmail := "email@email.com"
	originalPassword := []byte("password")

	newFirstName := "newName"
	newLastName := "newLastName"
	newEmail := "new@email.com"
	newPassword := []byte("newpassword")

	dupeEmail := "dupe@email.com"

	testCases := map[string]struct {
		accountUpdateAttrs store.AccountUpdateAttrs
		profileUpdateAttrs store.ProfileUpdateAttrs
		expectedErr        error
		want               store.GetProfileResult
	}{
		"updateSucceedsNoPasswordChange": {
			expectedErr: nil,
			accountUpdateAttrs: store.AccountUpdateAttrs{
				SessionVersion: 1,
				Email:          newEmail,
			},
			profileUpdateAttrs: store.ProfileUpdateAttrs{
				FirstName: newFirstName,
				LastName:  newLastName,
			},
			want: store.GetProfileResult{
				FirstName:       newFirstName,
				LastName:        newLastName,
				AccountEmail:    newEmail,
				AccountPassword: originalPassword,
				SessionVersion:  1,
			},
		},
		"updateSucceedsWithPasswordChange": {
			expectedErr: nil,
			accountUpdateAttrs: store.AccountUpdateAttrs{
				SessionVersion: 1,
				Email:          newEmail,
				Password:       newPassword,
			},
			profileUpdateAttrs: store.ProfileUpdateAttrs{
				FirstName: newFirstName,
				LastName:  newLastName,
			},
			want: store.GetProfileResult{
				FirstName:       newFirstName,
				LastName:        newLastName,
				AccountEmail:    newEmail,
				AccountPassword: newPassword,
				SessionVersion:  2,
			},
		},
		"updateKeepsEmailAndPassword": {
			profileUpdateAttrs: store.ProfileUpdateAttrs{
				FirstName: newFirstName,
				LastName:  newLastName,
			},
			want: store.GetProfileResult{
				FirstName:       newFirstName,
				LastName:        newLastName,
				AccountEmail:    originalEmail,
				AccountPassword: originalPassword,
				SessionVersion:  1,
			},
		},
		"updateKeepsEmailWithPasswordChange": {
			accountUpdateAttrs: store.AccountUpdateAttrs{
				SessionVersion: 1,
				Password:       newPassword,
			},
			profileUpdateAttrs: store.ProfileUpdateAttrs{
				FirstName: newFirstName,
				LastName:  newLastName,
			},
			want: store.GetProfileResult{
				FirstName:       newFirstName,
				LastName:        newLastName,
				AccountEmail:    originalEmail,
				AccountPassword: newPassword,
				SessionVersion:  2,
			},
		},
		"updateFailsOldVersionPassword": {
			expectedErr:        store.ErrSessionVersionChanged,
			accountUpdateAttrs: store.AccountUpdateAttrs{Password: newPassword},
			profileUpdateAttrs: store.ProfileUpdateAttrs{
				FirstName: newFirstName,
				LastName:  newLastName,
			},
			want: store.GetProfileResult{
				FirstName:       originalFirstName,
				LastName:        originalLastName,
				AccountEmail:    originalEmail,
				AccountPassword: originalPassword,
				SessionVersion:  1,
			},
		},
		"updateFailsOldVersionDupeEmail": {
			expectedErr:        store.ErrSessionVersionChanged,
			accountUpdateAttrs: store.AccountUpdateAttrs{Email: dupeEmail},
			profileUpdateAttrs: store.ProfileUpdateAttrs{
				FirstName: newFirstName,
				LastName:  newLastName,
			},
			want: store.GetProfileResult{
				FirstName:       originalFirstName,
				LastName:        originalLastName,
				AccountEmail:    originalEmail,
				AccountPassword: originalPassword,
				SessionVersion:  1,
			},
		},
		"updateFailsWithoutPasswordDupeEmail": {
			expectedErr: store.ErrDuplicateEmailAddress,
			accountUpdateAttrs: store.AccountUpdateAttrs{
				SessionVersion: 1,
				Email:          dupeEmail,
			},
			profileUpdateAttrs: store.ProfileUpdateAttrs{
				FirstName: "newName",
				LastName:  "newLastName",
			},
			want: store.GetProfileResult{
				FirstName:       originalFirstName,
				LastName:        originalLastName,
				AccountEmail:    originalEmail,
				AccountPassword: originalPassword,
				SessionVersion:  1,
			},
		},
		"updateFailsWithPasswordDupeEmail": {
			expectedErr: store.ErrDuplicateEmailAddress,
			accountUpdateAttrs: store.AccountUpdateAttrs{
				SessionVersion: 1,
				Email:          dupeEmail,
				Password:       []byte("newPassword"),
			},
			profileUpdateAttrs: store.ProfileUpdateAttrs{
				FirstName: "newName",
				LastName:  "newLastName",
			},
			want: store.GetProfileResult{
				FirstName:       originalFirstName,
				LastName:        originalLastName,
				AccountEmail:    originalEmail,
				AccountPassword: originalPassword,
				SessionVersion:  1,
			},
		},
	}

	for name, testCase := range testCases {
		t.Run(name, func(tt *testing.T) {
			tt.Parallel()
			schemaName := fmt.Sprintf("%s_update_%s", baseSchemaName, name)
			connPool := testhelpers.SetupConnPool(ctx, tt, schemaName)
			tt.Cleanup(func() {
				testhelpers.CleanupAndResetDB(ctx, tt, connPool, schemaName)
				connPool.Close()
			})

			existingProfileID, existingAccountID, _ := seedProfile(ctx, tt, connPool, originalFirstName, originalLastName, originalEmail, originalPassword)

			// seed dupe for duplicate email check
			seedProfile(ctx, tt, connPool, "another", "name", dupeEmail, []byte("anotherpassword"))

			testCase.accountUpdateAttrs.ID = existingAccountID
			testCase.profileUpdateAttrs.ID = existingProfileID
			testCase.want.AccountID = existingAccountID

			repo := store.NewProfileRepository(connPool)

			updated, err := repo.UpdateProfile(ctx, testCase.accountUpdateAttrs, testCase.profileUpdateAttrs, nil)
			testhelpers.Assert(tt, errors.Is(err, testCase.expectedErr), "expected %v error, got %v", testCase.expectedErr, err)

			got, err := repo.GetProfileByID(ctx, existingProfileID)
			testhelpers.Ok(tt, err, "failed to get updated profile")

			testhelpers.Assert(tt, got.SessionVersion == testCase.want.SessionVersion, "expected session version %v, got %v", testCase.want.SessionVersion, got.SessionVersion)
			if testCase.expectedErr == nil {
				testhelpers.Equals(tt, store.UpdateProfileResult{Email: got.AccountEmail, SessionVersion: got.SessionVersion}, updated)
			}

			testhelpers.Assert(tt, got.FirstName == testCase.want.FirstName, "expected %v, got %v", testCase.want.FirstName, got.FirstName)
			testhelpers.Assert(tt, got.LastName == testCase.want.LastName, "expected %v, got %v", testCase.want.LastName, got.LastName)
			testhelpers.Assert(tt, got.AccountEmail == testCase.want.AccountEmail, "expected %v, got %v", testCase.want.AccountEmail, got.AccountEmail)
			testhelpers.Assert(tt, got.AccountID == testCase.want.AccountID, "expected %v, got %v", testCase.want.AccountID, got.AccountID)
			testhelpers.Assert(tt, bytes.Equal(got.AccountPassword, testCase.want.AccountPassword), "expected %v, got %v", testCase.want.AccountPassword, got.AccountPassword)
		})
	}
}

func TestUpdateProfile_OnUpdated(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_update_profile_on_updated_schema", baseSchemaName))
	t.Cleanup(connPool.Close)
	repo := store.NewProfileRepository(connPool)
	idProfile, idAccount, _ := seedProfile(ctx, t, connPool, "Jane", "Doe", "jane@example.com", []byte("password"))

	errCallback := errors.New("callback failed")
	update := func(result error) error {
		called := false
		_, err := repo.UpdateProfile(ctx,
			store.AccountUpdateAttrs{ID: idAccount, SessionVersion: 1, Email: "new@example.com", Password: []byte("new")},
			store.ProfileUpdateAttrs{ID: idProfile, FirstName: "Janet", LastName: "Smith"},
			func(ctx context.Context, txn pgx.Tx, id int) error {
				called = true
				testhelpers.Equals(t, idProfile, id)
				var email string
				testhelpers.Ok(t, txn.QueryRow(ctx, "select email from accounts where id_account = $1", idAccount).Scan(&email), "failed to get email")
				testhelpers.Equals(t, "new@example.com", email)
				return result
			})
		testhelpers.Assert(t, called, "expected the callback to run")
		return err
	}
	assertSaved := func(email, firstName string, sessionVersion int) {
		t.Helper()
		got, err := repo.GetProfileByID(ctx, idProfile)
		testhelpers.Ok(t, err, "failed to get profile")
		testhelpers.Equals(t, email, got.AccountEmail)
		testhelpers.Equals(t, firstName, got.FirstName)
		testhelpers.Equals(t, sessionVersion, got.SessionVersion)
	}

	err := update(errCallback)
	testhelpers.Assert(t, errors.Is(err, errCallback), "expected the callback's error, got %v", err)
	assertSaved("jane@example.com", "Jane", 1)

	testhelpers.Ok(t, update(nil), "failed to update")
	assertSaved("new@example.com", "Janet", 2)
}

func TestUpdateProfile_MissingAccount(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_update_missing_account_schema", baseSchemaName))
	repo := store.NewProfileRepository(connPool)
	idProfile, idAccount, _ := seedProfile(ctx, t, connPool, "Jane", "Doe", "jane@example.com", []byte("password"))

	for name, email := range map[string]string{"free email": "new@example.com", "taken email": "jane@example.com", "no email": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := repo.UpdateProfile(ctx,
				store.AccountUpdateAttrs{ID: idAccount + 1, Email: email},
				store.ProfileUpdateAttrs{ID: idProfile, FirstName: "Janet", LastName: "Doe"}, nil)
			testhelpers.Assert(t, errors.Is(err, store.ErrNoRecord), "expected error %v, got %v", store.ErrNoRecord, err)
		})
	}
}

// Postgres logs the detail of a unique violation, which contains the email.
func TestTakenEmailIsNotInDBLog(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_taken_email_log_schema", baseSchemaName))
	repo := store.NewProfileRepository(connPool)

	run := time.Now().UnixNano()
	takenEmail := fmt.Sprintf("taken-%d@example.com", run)
	controlEmail := fmt.Sprintf("control-%d@example.com", run)
	seedProfile(ctx, t, connPool, "Jane", "Doe", takenEmail, []byte("password"))
	idProfile, idAccount, _ := seedProfile(ctx, t, connPool, "Sam", "Doe", controlEmail, []byte("password"))

	_, err := repo.CreateProfile(ctx, takenEmail, "Kim", "Doe", []byte("password"), nil)
	testhelpers.Assert(t, errors.Is(err, store.ErrDuplicateEmailAddress), "expected error %v, got %v", store.ErrDuplicateEmailAddress, err)

	for _, password := range [][]byte{nil, []byte("new")} {
		_, err = repo.UpdateProfile(ctx,
			store.AccountUpdateAttrs{ID: idAccount, SessionVersion: 1, Email: takenEmail, Password: password},
			store.ProfileUpdateAttrs{ID: idProfile, FirstName: "Sam", LastName: "Doe"}, nil)
		testhelpers.Assert(t, errors.Is(err, store.ErrDuplicateEmailAddress), "expected error %v, got %v", store.ErrDuplicateEmailAddress, err)
	}

	// This violation comes last, so once it is in the log, any earlier one is too.
	_, err = connPool.Exec(ctx, "insert into accounts (email, password) values ($1, 'password')", controlEmail)
	testhelpers.Assert(t, err != nil, "expected a unique violation")
	log := testhelpers.WaitForDBLog(ctx, t, controlEmail)
	testhelpers.Assert(t, !strings.Contains(log, takenEmail), "expected the db log not to contain the taken email")
}

// The second transaction finds the email free, and then has to wait for the first one, which has not committed it yet.
func TestSimultaneousUseOfEmail(t *testing.T) {
	t.Parallel()

	const email = "wanted@example.com"
	errRollback := errors.New("roll back")

	signUp := func(ctx context.Context, repo *store.ProfileRepository, _, _ int) error {
		_, err := repo.CreateProfile(ctx, email, "Second", "Doe", []byte("password"), nil)
		return err
	}
	changeEmail := func(ctx context.Context, repo *store.ProfileRepository, idProfile, idAccount int) error {
		_, err := repo.UpdateProfile(ctx,
			store.AccountUpdateAttrs{ID: idAccount, SessionVersion: 1, Email: email},
			store.ProfileUpdateAttrs{ID: idProfile, FirstName: "Second", LastName: "Doe"}, nil)
		return err
	}

	tests := map[string]struct {
		schema   string
		second   func(ctx context.Context, repo *store.ProfileRepository, idProfile, idAccount int) error
		firstErr error
		wantErr  error
		// wantName is the first name of the profile that ends up with the email.
		wantName string
	}{
		"signup, first commits":          {schema: "signup_commit", second: signUp, wantErr: store.ErrDuplicateEmailAddress, wantName: "First"},
		"signup, first rolls back":       {schema: "signup_rollback", second: signUp, firstErr: errRollback, wantName: "Second"},
		"email change, first commits":    {schema: "change_commit", second: changeEmail, wantErr: store.ErrDuplicateEmailAddress, wantName: "First"},
		"email change, first rolls back": {schema: "change_rollback", second: changeEmail, firstErr: errRollback, wantName: "Second"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			t.Cleanup(cancel)
			connPool := testhelpers.SetupConnPool(ctx, t, fmt.Sprintf("%s_same_email_%s", baseSchemaName, tc.schema))
			repo := store.NewProfileRepository(connPool)
			idProfile, idAccount, _ := seedProfile(ctx, t, connPool, "Existing", "Doe", "existing@example.com", []byte("password"))

			secondErr := make(chan error, 1)
			_, err := repo.CreateProfile(ctx, email, "First", "Doe", []byte("password"), func(ctx context.Context, txn pgx.Tx, _ int) error {
				go func() { secondErr <- tc.second(ctx, repo, idProfile, idAccount) }()
				testhelpers.WaitForBlockedBy(ctx, t, connPool, txn.Conn().PgConn().PID())
				return tc.firstErr
			})
			testhelpers.Assert(t, errors.Is(err, tc.firstErr), "expected error %v from the first, got %v", tc.firstErr, err)
			err = <-secondErr
			testhelpers.Assert(t, errors.Is(err, tc.wantErr), "expected error %v from the second, got %v", tc.wantErr, err)

			rows, err := connPool.Query(ctx, "select first_name from accounts left join profiles using (id_account) where email = $1", email)
			testhelpers.Ok(t, err, "failed to get profiles")
			names, err := pgx.CollectRows(rows, pgx.RowTo[string])
			testhelpers.Ok(t, err, "failed to read profiles")
			testhelpers.Equals(t, []string{tc.wantName}, names)
		})
	}
}

func TestGetProfileStats(t *testing.T) {
	// TODO: Add tests
}

func seedProfile(ctx context.Context, t *testing.T, connPool *pgxpool.Pool, firstName, lastName, email string, password []byte) (int, int, time.Time) {
	t.Helper()
	var (
		accountID int
		profileID int
		createdAt time.Time
	)

	err := connPool.QueryRow(ctx, "INSERT INTO accounts (email, password) VALUES ($1, $2) RETURNING id_account", email, password).Scan(&accountID)
	testhelpers.Ok(t, err, "failed to insert account")

	err = connPool.QueryRow(ctx, "INSERT INTO profiles (first_name, last_name, id_account) VALUES ($1, $2, $3) RETURNING id_profile, created_at", firstName, lastName, accountID).Scan(&profileID, &createdAt)
	testhelpers.Ok(t, err, "failed to insert account")

	return profileID, accountID, createdAt
}

// func getProfileCount(ctx context.Context, t *testing.T, connPool *pgxpool.Pool) int {
// 	t.Helper()
// 	var count int
//
// 	err := connPool.QueryRow(ctx, "SELECT COUNT(*) FROM profiles").Scan(&count)
// 	testhelpers.Ok(t, err, "failed to get profile count")
//
// 	return count
// }
