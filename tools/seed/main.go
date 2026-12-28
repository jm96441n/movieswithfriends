package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"math/rand"
	"net"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	iamstore "github.com/jm96441n/movieswithfriends/identityaccess/store"
	partymgmtstore "github.com/jm96441n/movieswithfriends/partymgmt/store"
)

// TODO: add subcommands to nuke the DB and make seeding configurable (maybe with a file)
func main() {
	var shouldDrop, allowRemoteDrop bool
	flag.BoolVar(&shouldDrop, "drop", false, "delete all data in the database before seeding")
	flag.BoolVar(&allowRemoteDrop, "allow-remote-drop", false, "let -drop delete the data of a database on a host that is not local")
	flag.Parse()

	cfg, err := dbConfigFromEnv()
	if err != nil {
		log.Fatalf("failed to setup db: %v", err)
	}

	if shouldDrop && !allowRemoteDrop {
		err = checkHostsAreLocal(cfg)
		if err != nil {
			log.Fatalf("refusing to delete all data in database %q: %v (to delete it anyway, add the flag -allow-remote-drop)", cfg.ConnConfig.Database, err)
		}
	}

	connPool, err := createConnPool(cfg)
	if err != nil {
		log.Fatalf("failed to setup db: failed to create connection pool: %v", err)
	}

	if shouldDrop {
		log.Printf("deleting all data in database %q on %s", cfg.ConnConfig.Database, strings.Join(hostAddrs(cfg), ", "))
		err = dropDB(context.Background(), connPool)
		if err != nil {
			log.Fatalf("failed to drop db: %v", err)
		}
	}

	accountOneProfileInfo, err := seedAccountAndProfile(connPool, "test1@test.com", "1Password")
	if err != nil {
		log.Fatalf("failed to seed user1: %v", err)
	}

	accountTwoProfileInfo, err := seedAccountAndProfile(connPool, "test2@test.com", "2Password")
	if err != nil {
		log.Fatalf("failed to seed user2: %v", err)
	}

	// profile not in any party
	_, err = seedAccountAndProfile(connPool, "test3@test.com", "3Password")
	if err != nil {
		log.Fatalf("failed to seed user2: %v", err)
	}

	party1ID, err := seedPartyWithOwner(connPool, "party1", accountOneProfileInfo.ProfileID)
	if err != nil {
		log.Fatalf("failed to seed party1: %v", err)
	}

	party2ID, err := seedPartyWithOwner(connPool, "party2", accountOneProfileInfo.ProfileID)
	if err != nil {
		log.Fatalf("failed to seed party2: %v", err)
	}

	party3ID, err := seedPartyWithOwner(connPool, "party3", accountOneProfileInfo.ProfileID)
	if err != nil {
		log.Fatalf("failed to seed party3: %v", err)
	}

	for _, partyID := range []int{party1ID, party2ID, party3ID} {
		err = seedPartyMember(connPool, accountTwoProfileInfo.ProfileID, partyID)
		if err != nil {
			if errors.Is(err, partymgmtstore.ErrMemberPartyCombinationNotUnique) {
				slog.Info("profile in party alread", slog.Int("party_id", partyID), slog.Int("profile_id", accountTwoProfileInfo.ProfileID))
				continue
			}
			log.Fatalf("failed to seed party member with party ID %d: %v", partyID, err)
		}
	}
}

func seedAccountAndProfile(db *pgxpool.Pool, email, pw string) (iamstore.CreateProfileResult, error) {
	repo := iamstore.NewProfileRepository(db)
	hashed, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return iamstore.CreateProfileResult{}, err
	}

	profile, err := repo.GetProfileByEmail(context.Background(), email)

	if errors.Is(err, iamstore.ErrNoRecord) {
		result, err := repo.CreateProfile(context.Background(), email, "User1", "LastName1", hashed, nil)
		if err != nil {
			return iamstore.CreateProfileResult{}, err
		}
		return result, nil
	}

	if err != nil {
		// profile doesn't exist so create it
		return iamstore.CreateProfileResult{}, err
	}

	return iamstore.CreateProfileResult{
		ProfileID:      profile.ID,
		AccountID:      profile.AccountID,
		SessionVersion: profile.SessionVersion,
	}, nil
}

func seedPartyWithOwner(db *pgxpool.Pool, partyName string, ownerID int) (int, error) {
	repo := partymgmtstore.NewPartyRepository(db)
	return repo.CreateParty(context.Background(), ownerID, partyName, generateRandomString())
}

func seedPartyMember(db *pgxpool.Pool, profileID, partyID int) error {
	repo := partymgmtstore.NewPartyRepository(db)
	return repo.CreatePartyMember(context.Background(), profileID, partyID)
}

const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// generate a random 6 character string
func generateRandomString() string {
	b := make([]byte, 6)
	for i := range b {
		b[i] = charset[rand.Intn(len(charset))]
	}
	return string(b)
}

type DBCreds struct {
	Username string
	Password string
}

func dbConfigFromEnv() (*pgxpool.Config, error) {
	dbUser := os.Getenv("DB_MIGRATION_USER")
	if dbUser == "" {
		return nil, ErrMissingDBUsername
	}

	dbPassword := os.Getenv("DB_MIGRATION_PASSWORD")
	if dbPassword == "" {
		return nil, ErrMissingDBPassword
	}

	creds, err := newDBCreds(dbUser, dbPassword)
	if err != nil {
		return nil, fmt.Errorf("failed to create new db creds: %w", err)
	}

	return newDBConfig(os.Getenv("DB_HOST"), os.Getenv("DB_DATABASE_NAME"), creds)
}

func newDBCreds(username, pw string) (DBCreds, error) {
	if username == "" {
		return DBCreds{}, ErrMissingDBUsername
	}

	if pw == "" {
		return DBCreds{}, ErrMissingDBPassword
	}
	return DBCreds{
		Username: username,
		Password: pw,
	}, nil
}

func newDBConfig(host string, dbname string, creds DBCreds) (*pgxpool.Config, error) {
	if host == "" {
		return nil, ErrMissingDBHost
	}

	if dbname == "" {
		return nil, ErrMissingDBDatabaseName
	}

	// pgx would take part of a URL, with its password, as the database name, which the tool prints
	if strings.Contains(host, "@") || strings.Contains(host, "://") {
		return nil, ErrDBHostIsURL
	}

	connString := fmt.Sprintf("postgres://%s@%s/%s", url.UserPassword(creds.Username, creds.Password), host, url.PathEscape(dbname))
	cfg, err := pgxpool.ParseConfig(connString)
	if err != nil {
		return nil, fmt.Errorf("failed to parse db config: %w", err)
	}
	return cfg, nil
}

// checkHostsAreLocal returns ErrRemoteHost if cfg can connect to a host that is not local. It reads the parsed config and
// not DB_HOST, because DB_HOST can hold several hosts or a query that replaces the host.
func checkHostsAreLocal(cfg *pgxpool.Config) error {
	if !isLocalHost(cfg.ConnConfig.Host) {
		return fmt.Errorf("%w: %q", ErrRemoteHost, cfg.ConnConfig.Host)
	}
	for _, fallback := range cfg.ConnConfig.Fallbacks {
		if !isLocalHost(fallback.Host) {
			return fmt.Errorf("%w: %q", ErrRemoteHost, fallback.Host)
		}
	}
	return nil
}

func isLocalHost(host string) bool {
	// pgx takes a host that starts with a slash as the directory of a unix socket
	if strings.EqualFold(host, "localhost") || strings.HasPrefix(host, "/") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsUnspecified()
}

// hostAddrs lists each host and port that cfg can connect to, without the duplicates that pgx adds to retry without TLS.
func hostAddrs(cfg *pgxpool.Config) []string {
	addrs := []string{hostAddr(cfg.ConnConfig.Host, cfg.ConnConfig.Port)}
	for _, fallback := range cfg.ConnConfig.Fallbacks {
		addr := hostAddr(fallback.Host, fallback.Port)
		if !slices.Contains(addrs, addr) {
			addrs = append(addrs, addr)
		}
	}
	return addrs
}

func hostAddr(host string, port uint16) string {
	return net.JoinHostPort(host, strconv.Itoa(int(port)))
}

func createConnPool(cfg *pgxpool.Config) (*pgxpool.Pool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*2)
	defer cancel()

	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}

	err = db.Ping(ctx)
	if err != nil {
		return nil, err
	}
	return db, nil
}

func dropDB(ctx context.Context, conn *pgxpool.Pool) error {
	_, err := conn.Exec(ctx, `DO $$ 
DECLARE 
    r RECORD;
BEGIN
    -- Disable foreign key checks temporarily
    SET CONSTRAINTS ALL DEFERRED;
    
    FOR r IN (SELECT tablename 
              FROM pg_tables 
              WHERE schemaname = 'public' 
              AND tablename != 'goose_db_version') LOOP
        EXECUTE 'TRUNCATE TABLE ' || quote_ident(r.tablename) || ' CASCADE';
    END LOOP;
END $$;`)
	if err != nil {
		return err
	}

	return nil
}

var (
	ErrMissingDBUsername     = errors.New("DB_MIGRATION_USER env var is missing")
	ErrMissingDBPassword     = errors.New("DB_MIGRATION_PASSWORD env var is missing")
	ErrMissingDBHost         = errors.New("DB_HOST env var is missing")
	ErrMissingDBDatabaseName = errors.New("DB_DATABASE_NAME env var is missing")
	ErrDBHostIsURL           = errors.New("DB_HOST must be host or host:port, without a scheme, username or password")
	ErrRemoteHost            = errors.New("host is not local")
)
