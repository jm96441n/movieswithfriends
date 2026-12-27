package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"runtime/debug"
	"time"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/jm96441n/movieswithfriends/identityaccess"
	identityaccesshttp "github.com/jm96441n/movieswithfriends/identityaccess/http"
	"github.com/jm96441n/movieswithfriends/identityaccess/services"
	iamstore "github.com/jm96441n/movieswithfriends/identityaccess/store"
	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/migrations"
	"github.com/jm96441n/movieswithfriends/partymgmt"
	partymgmthttp "github.com/jm96441n/movieswithfriends/partymgmt/http"
	partymgmtstore "github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/ui"
	"github.com/jm96441n/movieswithfriends/web"
)

const length = 32

// telemetryShutdownTimeout keeps an unreachable collector from holding up the exit.
const telemetryShutdownTimeout = 5 * time.Second

func logLevelFromString(level string) slog.Level {
	switch level {
	case "ERROR":
		return slog.LevelError
	case "WARN":
		return slog.LevelWarn
	case "DEBUG":
		return slog.LevelDebug
	default:
		return slog.LevelInfo
	}
}

func main() {
	level := logLevelFromString(os.Getenv("LOG_LEVEL"))
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	// run logs its own error, because only it can do so before telemetry is flushed.
	if err := run(context.Background(), logger, level); err != nil {
		os.Exit(1)
	}
}

// run sets up telemetry and serves the app until it fails. It returns instead of exiting so that telemetry,
// including the log of the error itself, is flushed first. stdoutLogger is used while telemetry is unavailable.
func run(ctx context.Context, stdoutLogger *slog.Logger, level slog.Level) error {
	telemetry, err := setupTelemetry(ctx, stdoutLogger, level)
	if err != nil {
		stdoutLogger.ErrorContext(ctx, err.Error())
		return err
	}

	defer func() {
		shutdownCtx, cancel := context.WithTimeout(ctx, telemetryShutdownTimeout)
		defer cancel()

		if err := telemetry.Shutdown(shutdownCtx); err != nil {
			stdoutLogger.ErrorContext(ctx, "failed to shut down telemetry", slog.Any("err", err))
		}
	}()

	err = serve(ctx, telemetry)
	if err != nil {
		telemetry.Logger().ErrorContext(ctx, err.Error())
	}

	return err
}

func setupTelemetry(ctx context.Context, logger *slog.Logger, level slog.Level) (metrics.TelemetryProvider, error) {
	var version string

	buildInfo, ok := debug.ReadBuildInfo()
	if !ok {
		return nil, errors.New("error reading build info")
	}

	for _, setting := range buildInfo.Settings {
		if setting.Key == "vcs.revision" {
			logger.InfoContext(ctx, "Git version", slog.Any("vcs.revision", setting.Value))
			version = setting.Value
			break
		}
	}

	if version == "" {
		slog.Error("Could not find version in buildinfo")
	}

	collectorEndpoint := os.Getenv("COLLECTOR_ENDPOINT")
	if collectorEndpoint == "" {
		return nil, errors.New("COLLECTOR_ENDPOINT is not set")
	}

	telemetry, err := metrics.NewTelemetry(ctx, metrics.Config{
		ServiceName:       "movieswithfriends",
		ServiceVersion:    version,
		Enabled:           true,
		CollectorEndpoint: collectorEndpoint,
		LogLevel:          level,
	})
	if err != nil {
		return nil, fmt.Errorf("error building telemetry: %w", err)
	}

	return telemetry, nil
}

// serve checks the config, templates and TMDB, runs migrations, wires up the app and listens for requests. It only
// returns on failure.
func serve(ctx context.Context, telemetry metrics.TelemetryProvider) error {
	logger := telemetry.Logger()
	logger.Info("successfully setup otel")

	// Check the config, templates and TMDB before running migrations, so that a broken build or deploy fails to start
	// without having changed the database.
	sessionKey := make([]byte, length)
	sessionKeyVar := os.Getenv("SESSION_KEY")
	if sessionKeyVar == "" {
		logger.Error("SESSION_KEY is not set")

		if _, err := io.ReadFull(rand.Reader, sessionKey); err != nil {
			return fmt.Errorf("could not generate secure key: %w", err)
		}
	} else {
		sessionKey = []byte(sessionKeyVar)
	}

	cookieStore := web.NewCookieStore(sessionKey)
	sessionAccessor := web.NewSessionAccessor(cookieStore, logger)

	assetDir, err := fs.Sub(ui.TemplateFS, "dist")
	if err != nil {
		return err
	}

	loader, err := web.NewLoader(assetDir, "manifest.json")
	if err != nil {
		return fmt.Errorf("error loading manifest: %w", err)
	}

	renderer, err := web.NewRenderer(logger, sessionAccessor, loader)
	if err != nil {
		return fmt.Errorf("error building renderer: %w", err)
	}

	migrationUser := os.Getenv("DB_MIGRATION_USER")
	if migrationUser == "" {
		return errors.New("DB_MIGRATION_USER is not set")
	}

	migrationPassword := os.Getenv("DB_MIGRATION_PASSWORD")
	if migrationPassword == "" {
		return errors.New("DB_MIGRATION_PASSWORD is not set")
	}

	migrationCreds, err := newDBCreds(migrationUser, migrationPassword)
	if err != nil {
		return err
	}

	dbUser := os.Getenv("DB_USERNAME")
	if dbUser == "" {
		return errors.New("DB_USERNAME is not set")
	}

	dbPassword := os.Getenv("DB_PASSWORD")
	if dbPassword == "" {
		return errors.New("DB_PASSWORD is not set")
	}

	creds, err := newDBCreds(dbUser, dbPassword)
	if err != nil {
		return err
	}

	dbHost := os.Getenv("DB_HOST")
	if dbHost == "" {
		return ErrMissingDBHost
	}

	dbName := os.Getenv("DB_DATABASE_NAME")
	if dbName == "" {
		return ErrMissingDBDatabaseName
	}

	tmdbApiKey := os.Getenv("TMDB_API_KEY")
	if tmdbApiKey == "" {
		return errors.New("TMDB_API_KEY is not set")
	}

	tmdbClient, err := partymgmt.NewTMDBClient("https://api.themoviedb.org/3", tmdbApiKey, logger)
	if err != nil {
		return err
	}

	logger.Info("running migrations")

	err = runMigrations(ctx, logger, dbHost, dbName, migrationCreds)
	if err != nil {
		return err
	}

	logger.Info("setting up postgres store")
	connPool, err := createConnPool(dbHost, dbName, creds)
	if err != nil {
		return err
	}
	logger.Info("completed postgres store setup")

	// Create the base template data factory function
	newBaseTemplateData := web.NewBaseTemplateDataFactory(sessionAccessor)

	moviesRepo := partymgmtstore.NewMoviesRepository(connPool)

	flashMessager := web.NewFlashMessager(logger, cookieStore)

	profileRepo := iamstore.NewProfileRepository(connPool)
	watcherRepo := partymgmtstore.NewWatcherRepository(connPool)
	partyRepo := partymgmtstore.NewPartyRepository(connPool)
	invitationsRepo := partymgmtstore.NewInvitationsRepository(connPool)
	notificationsRepo := partymgmtstore.NewNotificationsRepository(connPool)

	partySvc := partymgmt.NewPartyService(logger, partyRepo)
	watcherSvc := partymgmt.NewWatcherService(watcherRepo)
	moviesSvc := partymgmt.NewMovieService(tmdbClient, moviesRepo)
	invitationsSvc := partymgmt.NewInvitationsService(invitationsRepo)
	notificationsSvc := partymgmt.NewNotificationsService(notificationsRepo)
	profileAggregatorSvc := services.NewProfileAggregatorService(
		profileRepo,
		watcherRepo,
		partySvc,
		watcherSvc,
	)

	profilesSvc := identityaccess.NewProfileService(profileRepo, invitationsRepo)
	auth := &identityaccess.Authenticator{
		ProfileRepository: profileRepo,
	}
	sessionStore := identityaccesshttp.NewSessionStore(sessionAccessor, auth, logger)

	// Initialize domain-specific handlers first to pass to app config
	partyMgmtHandlers := partymgmthttp.NewHandlers(partymgmthttp.Config{
		Logger:                   logger,
		Renderer:                 renderer,
		FlashMessager:            flashMessager,
		SessionStore:             sessionStore,
		NewBaseTemplateData:      newBaseTemplateData,
		MoviesService:            moviesSvc,
		PartyService:             partySvc,
		WatcherService:           watcherSvc,
		InvitationsService:       invitationsSvc,
		NotificationsService:     notificationsSvc,
		PartiesRepository:        partyRepo,
		ProfileAggregatorService: profileAggregatorSvc,
		Telemetry:                telemetry,
	})

	// Initialize identity access handlers
	identityAccessHandlers := identityaccesshttp.NewHandlers(
		renderer,
		flashMessager,
		sessionStore,
		newBaseTemplateData,
		profilesSvc,
		profileAggregatorSvc,
		auth,
		telemetry,
		logger,
	)

	staticRoutes := &web.StaticRoutes{
		Renderer:            renderer,
		NewBaseTemplateData: newBaseTemplateData,
	}

	addr := os.Getenv("ADDR")
	if addr == "" {
		logger.Info("ADDR is not set, defaulting to :4000")
		addr = ":4000"
	}

	authMW := identityaccesshttp.NewAuthMiddlewares(
		logger,
		sessionStore,
		auth,
		renderer,
		profilesSvc,
		flashMessager,
	)

	server := http.Server{
		Addr: addr,
		Handler: otelhttp.NewHandler(web.Routes(
			logger,
			assetDir,
			authMW,
			staticRoutes,
			identityAccessHandlers,
			partyMgmtHandlers,
		), "movieswithfriends",
			otelhttp.WithMessageEvents(otelhttp.ReadEvents, otelhttp.WriteEvents),
			otelhttp.WithMeterProvider(telemetry.MeterProvider()),
			otelhttp.WithTracerProvider(telemetry.TracerProvider()),
		),
		ErrorLog:     slog.NewLogLogger(logger.Handler(), slog.LevelError),
		IdleTimeout:  time.Minute,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 10 * time.Second,
	}

	logger.Info("starting server", slog.String("addr", addr))

	return server.ListenAndServe()
}

type DBCreds struct {
	Username string
	Password string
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
		Password: url.QueryEscape(pw),
	}, nil
}

func createConnPool(host string, dbname string, creds DBCreds) (*pgxpool.Pool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*2)
	defer cancel()

	connString := fmt.Sprintf("postgres://%s:%s@%s/%s", creds.Username, creds.Password, host, dbname)
	cfg, err := pgxpool.ParseConfig(connString)
	if err != nil {
		return nil, fmt.Errorf("create connection pool: %w", err)
	}

	cfg.ConnConfig.Tracer = otelpgx.NewTracer()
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

type gooseLogger struct {
	ctx    context.Context
	logger *slog.Logger
}

// Fatalf is required by goose.Logger, but the goose library only returns errors and never calls it. It does not
// exit, because that would skip the telemetry flush.
func (n gooseLogger) Fatalf(format string, v ...interface{}) {
	n.logger.ErrorContext(n.ctx, fmt.Sprintf(format, v...))
}

func (n gooseLogger) Printf(format string, v ...interface{}) {
	n.logger.DebugContext(n.ctx, fmt.Sprintf(format, v...))
}

func runMigrations(ctx context.Context, logger *slog.Logger, host, dbname string, creds DBCreds) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second*2)
	defer cancel()

	goose.SetLogger(gooseLogger{ctx: ctx, logger: logger})

	goose.SetBaseFS(migrations.MigrationsFS)

	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	connString := fmt.Sprintf("postgres://%s:%s@%s/%s", creds.Username, creds.Password, host, dbname)

	db, err := sql.Open("pgx", connString)
	if err != nil {
		return err
	}

	logger.Info("opened db, starting ping")

	err = db.PingContext(ctx)
	if err != nil {
		return err
	}
	logger.Info("pinged db, running goose up")

	err = goose.Up(db, "migrations")
	if err != nil {
		return err
	}

	logger.Info("ran goose up, closing db")
	err = db.Close()
	if err != nil {
		return err
	}

	logger.Info("closed db for migrations")

	return nil
}

var (
	ErrMissingDBUsername     = errors.New("DB_USERNAME env var is missing")
	ErrMissingDBPassword     = errors.New("DB_PASSWORD env var is missing")
	ErrMissingDBHost         = errors.New("DB_HOST env var is missing")
	ErrMissingDBDatabaseName = errors.New("DB_DATABASE_NAME env var is missing")
)
