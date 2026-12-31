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
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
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

const readTimeout = 5 * time.Second

// migrationTimeout keeps a migration that waits for a lock from holding up startup forever. It is long because nothing
// restarts the app when it exits, so cutting off a slow migration leaves it down, while nothing stops an app that is slow
// to start.
const migrationTimeout = 5 * time.Minute

// The shutdown timeouts must add up to less than the 10 seconds that docker stop waits before killing the process.
const (
	// serverShutdownTimeout limits how long requests in flight get to finish. It must exceed readTimeout, because a
	// connection that has not sent a request yet, such as a browser's preconnect, counts as active until then.
	serverShutdownTimeout = 6 * time.Second
	// poolCloseTimeout is needed because closing the pool waits for every connection that is still in use.
	poolCloseTimeout = 500 * time.Millisecond
	// telemetryShutdownTimeout keeps an unreachable collector from holding up the exit.
	telemetryShutdownTimeout = 2500 * time.Millisecond
)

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

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	// Only the first signal is handled, so that a second one kills an app that is slow to stop.
	context.AfterFunc(ctx, stop)

	// run logs its own error, because only it can do so before telemetry is flushed.
	if err := run(ctx, logger, level); err != nil {
		os.Exit(1)
	}
}

// run sets up telemetry and serves the app until it fails or ctx is done. It returns instead of exiting so that
// telemetry, including the log of the error or panic itself, is flushed first. stdoutLogger is used while telemetry is
// unavailable.
func run(ctx context.Context, stdoutLogger *slog.Logger, level slog.Level) error {
	telemetry, err := setupTelemetry(ctx, stdoutLogger, level)
	if err != nil {
		stdoutLogger.ErrorContext(ctx, err.Error())
		return err
	}

	defer func() {
		// ctx is already done when the app was told to stop.
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), telemetryShutdownTimeout)
		defer cancel()

		if err := telemetry.Shutdown(shutdownCtx); err != nil {
			stdoutLogger.ErrorContext(ctx, "failed to shut down telemetry", slog.Any("err", err))
		}
	}()

	// Deferred after the shutdown, so that it runs first and the log is flushed.
	defer func() {
		if v := recover(); v != nil {
			// The stack needs no redaction, because it shows arguments only as addresses and numbers.
			telemetry.Logger().ErrorContext(ctx, newSecretRedactor().Replace(fmt.Sprintf("panic: %v", v)),
				slog.String("stack", string(debug.Stack())))

			// The runtime still prints the panic and its original stack to stderr, in case the export fails.
			panic(v)
		}
	}()

	err = serve(ctx, telemetry)
	if err != nil {
		telemetry.Logger().ErrorContext(ctx, err.Error())
	}

	return err
}

// newSecretRedactor returns a replacer that hides the secrets in the environment, because a panic value can contain
// anything, such as a connection string.
func newSecretRedactor() *strings.Replacer {
	var secrets []string
	for _, key := range []string{"SESSION_KEY", "DB_PASSWORD", "DB_MIGRATION_PASSWORD", "TMDB_API_KEY"} {
		if value := os.Getenv(key); value != "" {
			quoted := strconv.Quote(value)
			// This is how connString escapes a password.
			userinfo := strings.TrimPrefix(url.UserPassword("", value).String(), ":")
			secrets = append(secrets, value, url.QueryEscape(value), userinfo, quoted[1:len(quoted)-1])
		}
	}

	// Longest first, so that a secret that starts with another one is hidden completely.
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })

	oldnew := make([]string, 0, 2*len(secrets))
	for _, secret := range secrets {
		oldnew = append(oldnew, secret, "[redacted]")
	}

	return strings.NewReplacer(oldnew...)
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
		CollectorEndpoint: collectorEndpoint,
		LogLevel:          level,
	})
	if err != nil {
		return nil, fmt.Errorf("error building telemetry: %w", err)
	}

	return telemetry, nil
}

// serve starts the app and handles requests until it fails or ctx is done. Being told to stop is not a failure, unless
// requests had to be cut off.
func serve(ctx context.Context, telemetry metrics.TelemetryProvider) error {
	logger := telemetry.Logger()

	server, connPool, err := newServer(ctx, telemetry)
	if err != nil {
		if isCancellation(ctx, err) {
			logger.InfoContext(ctx, "stopped during startup", slog.Any("err", err))
			return nil
		}

		return err
	}

	return serveAndClosePool(ctx, logger, server, connPool, serverShutdownTimeout)
}

// serveAndClosePool listens on the server's address and handles requests until it fails or ctx is done. It closes the
// pool before it returns, even when it fails.
func serveAndClosePool(ctx context.Context, logger *slog.Logger, server *http.Server, connPool *pgxpool.Pool, timeout time.Duration) error {
	defer func() {
		if !finishesWithin(poolCloseTimeout, connPool.Close) {
			logger.WarnContext(ctx, "database connections were still in use at shutdown")
		}
	}()

	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return err
	}

	logger.InfoContext(ctx, "starting server", slog.String("addr", server.Addr))

	return serveUntilDone(ctx, logger, server, listener, timeout)
}

// isCancellation reports whether err was caused by ctx being canceled. Other errors can occur after that too.
func isCancellation(ctx context.Context, err error) bool {
	return ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.Cause(ctx)))
}

// serveUntilDone serves requests until ctx is done, then gives those in flight up to timeout to finish. It returns an
// error if some did not.
func serveUntilDone(ctx context.Context, logger *slog.Logger, server *http.Server, listener net.Listener, timeout time.Duration) error {
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	logger.InfoContext(ctx, "shutting down server")

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		// This cuts the remaining connections, but does not wait for their handlers.
		return fmt.Errorf("failed to finish all requests before shutting down: %w", errors.Join(err, server.Close()))
	}

	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	logger.InfoContext(ctx, "server shut down")

	return nil
}

// finishesWithin runs fn and reports whether it finished before the timeout. It does not stop fn.
func finishesWithin(timeout time.Duration, fn func()) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()

	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// newServer checks the config, templates and TMDB, runs migrations and wires up the app. The caller must close the
// returned pool.
func newServer(ctx context.Context, telemetry metrics.TelemetryProvider) (*http.Server, *pgxpool.Pool, error) {
	logger := telemetry.Logger()
	logger.Info("successfully setup otel")

	// Check the config, templates and TMDB before running migrations, so that a broken build or deploy fails to start
	// without having changed the database.
	sessionKey := make([]byte, length)
	sessionKeyVar := os.Getenv("SESSION_KEY")
	if sessionKeyVar == "" {
		logger.Error("SESSION_KEY is not set")

		if _, err := io.ReadFull(rand.Reader, sessionKey); err != nil {
			return nil, nil, fmt.Errorf("could not generate secure key: %w", err)
		}
	} else {
		sessionKey = []byte(sessionKeyVar)
	}

	cookieStore := web.NewCookieStore(sessionKey)
	sessionAccessor := web.NewSessionAccessor(cookieStore, logger)

	assetDir, err := fs.Sub(ui.TemplateFS, "dist")
	if err != nil {
		return nil, nil, err
	}

	loader, err := web.NewLoader(assetDir, "manifest.json")
	if err != nil {
		return nil, nil, fmt.Errorf("error loading manifest: %w", err)
	}

	renderer, err := web.NewRenderer(logger, sessionAccessor, loader)
	if err != nil {
		return nil, nil, fmt.Errorf("error building renderer: %w", err)
	}

	migrationUser := os.Getenv("DB_MIGRATION_USER")
	if migrationUser == "" {
		return nil, nil, errors.New("DB_MIGRATION_USER is not set")
	}

	migrationPassword := os.Getenv("DB_MIGRATION_PASSWORD")
	if migrationPassword == "" {
		return nil, nil, errors.New("DB_MIGRATION_PASSWORD is not set")
	}

	migrationCreds, err := newDBCreds(migrationUser, migrationPassword)
	if err != nil {
		return nil, nil, err
	}

	dbUser := os.Getenv("DB_USERNAME")
	if dbUser == "" {
		return nil, nil, errors.New("DB_USERNAME is not set")
	}

	dbPassword := os.Getenv("DB_PASSWORD")
	if dbPassword == "" {
		return nil, nil, errors.New("DB_PASSWORD is not set")
	}

	creds, err := newDBCreds(dbUser, dbPassword)
	if err != nil {
		return nil, nil, err
	}

	dbHost := os.Getenv("DB_HOST")
	if dbHost == "" {
		return nil, nil, ErrMissingDBHost
	}

	dbName := os.Getenv("DB_DATABASE_NAME")
	if dbName == "" {
		return nil, nil, ErrMissingDBDatabaseName
	}

	tmdbApiKey := os.Getenv("TMDB_API_KEY")
	if tmdbApiKey == "" {
		return nil, nil, errors.New("TMDB_API_KEY is not set")
	}

	tmdbClient, err := partymgmt.NewTMDBClient(ctx, "https://api.themoviedb.org/3", tmdbApiKey, logger)
	if err != nil {
		return nil, nil, err
	}

	logger.Info("running migrations")

	err = runMigrations(ctx, logger, dbHost, dbName, migrationCreds, migrationTimeout)
	if err != nil {
		return nil, nil, err
	}

	logger.Info("setting up postgres store")
	connPool, err := createConnPool(ctx, dbHost, dbName, creds)
	if err != nil {
		return nil, nil, err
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

	partySvc := partymgmt.NewPartyService(partyRepo)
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

	auth := &identityaccess.Authenticator{
		ProfileRepository: profileRepo,
	}
	profilesSvc := identityaccess.NewProfileService(profileRepo, invitationsRepo, auth)
	sessionStore := identityaccesshttp.NewSessionStore(sessionAccessor, auth, logger)

	// Initialize party management handlers
	partyMgmtHandlers := partymgmthttp.NewHandlers(partymgmthttp.Config{
		Logger:               logger,
		Renderer:             renderer,
		FlashMessager:        flashMessager,
		SessionStore:         sessionStore,
		NewBaseTemplateData:  newBaseTemplateData,
		MoviesService:        moviesSvc,
		PartyService:         partySvc,
		WatcherService:       watcherSvc,
		InvitationsService:   invitationsSvc,
		NotificationsService: notificationsSvc,
		PartiesRepository:    partyRepo,
		Telemetry:            telemetry,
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
	identityAccessHandlers.ClientIPHeader = os.Getenv("CLIENT_IP_HEADER")
	if identityAccessHandlers.ClientIPHeader == "" {
		logger.Info("CLIENT_IP_HEADER is not set, failed logins and signups are not limited per client")
	}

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

	handler := web.Routes(
		logger,
		assetDir,
		authMW,
		staticRoutes,
		identityAccessHandlers,
		partyMgmtHandlers,
	)

	return newHTTPServer(addr, handler, logger, telemetry), connPool, nil
}

// newHTTPServer wraps the handler in telemetry and sets the time limits of the server.
func newHTTPServer(addr string, handler http.Handler, logger *slog.Logger, telemetry metrics.TelemetryProvider) *http.Server {
	return &http.Server{
		Addr: addr,
		Handler: otelhttp.NewHandler(handler, "movieswithfriends",
			// Write events are left out, because compressed responses are written in many tiny pieces.
			otelhttp.WithMessageEvents(otelhttp.ReadEvents),
			otelhttp.WithMeterProvider(telemetry.MeterProvider()),
			otelhttp.WithTracerProvider(telemetry.TracerProvider()),
			// Without it, spans have no http.route, because the route is only known after they start.
			otelhttp.WithRouteTracking(),
			web.WithoutPrivateDataInSpan(),
		),
		ErrorLog:    newServerErrorLog(logger),
		IdleTimeout: time.Minute,
		ReadTimeout: readTimeout,
		// The time limits on calls during a request in partymgmt/tmdb_client.go, maxPasswordCheckWait in
		// identityaccess/login.go and defaultSignUpTimeout in identityaccess/http/signup.go must stay well below this.
		WriteTimeout: 10 * time.Second,
	}
}

// panicPrefix matches how net/http starts the log of a panic in a handler, up to the address of the client.
var panicPrefix = regexp.MustCompile(`^http: panic serving \S+: `)

// newServerErrorLog returns the logger for net/http. It hides the client's address, because logs are exported too. The
// other messages that name a client are about TLS and HTTP/2, which the server does not use.
func newServerErrorLog(logger *slog.Logger) *log.Logger {
	errorLog := slog.NewLogLogger(logger.Handler(), slog.LevelError)
	errorLog.SetOutput(clientAddressHider{errorLog.Writer()})
	return errorLog
}

type clientAddressHider struct{ next io.Writer }

func (h clientAddressHider) Write(msg []byte) (int, error) {
	if _, err := h.next.Write(panicPrefix.ReplaceAll(msg, []byte("http: panic serving a client: "))); err != nil {
		return 0, err
	}
	return len(msg), nil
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
		Password: pw,
	}, nil
}

// connString builds the URL to connect to the database. The host is not escaped, and url.URL is not used because it would
// do so: the host may contain ports, several hosts, or a socket directory that is already escaped.
func connString(host, dbname string, creds DBCreds) string {
	return fmt.Sprintf("postgres://%s@%s/%s", url.UserPassword(creds.Username, creds.Password), host, url.PathEscape(dbname))
}

func createConnPool(ctx context.Context, host string, dbname string, creds DBCreds) (*pgxpool.Pool, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second*2)
	defer cancel()

	cfg, err := pgxpool.ParseConfig(connString(host, dbname, creds))
	if err != nil {
		return nil, fmt.Errorf("create connection pool: %w", err)
	}

	// Without the query parameters, because they contain secrets such as the tokens of invite links.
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

// runMigrations applies the pending migrations. If they take longer than the timeout or ctx is done, the one that is
// running is rolled back, and those before it stay applied. A migration marked NO TRANSACTION keeps the statements that
// finished instead, and runs again from its first statement at the next start.
func runMigrations(ctx context.Context, logger *slog.Logger, host, dbname string, creds DBCreds, timeout time.Duration) (err error) {
	db, err := sql.Open("pgx", connString(host, dbname, creds))
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
			return
		}
		logger.Info("closed db for migrations")
	}()

	logger.Info("opened db, starting ping")

	pingCtx, cancelPing := context.WithTimeout(ctx, 2*time.Second)
	defer cancelPing()

	if err := db.PingContext(pingCtx); err != nil {
		return err
	}
	logger.Info("pinged db, running goose up")

	migrationsFS, err := fs.Sub(migrations.MigrationsFS, "migrations")
	if err != nil {
		return err
	}

	// The provider logs only when it is verbose.
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrationsFS,
		goose.WithLogger(gooseLogger{ctx: ctx, logger: logger}), goose.WithVerbose(true))
	if err != nil {
		return err
	}

	upCtx, cancelUp := context.WithTimeout(ctx, timeout)
	defer cancelUp()

	if _, err := provider.Up(upCtx); err != nil {
		return fmt.Errorf("failed to run migrations: %w", err)
	}

	logger.Info("ran goose up, closing db")

	return nil
}

var (
	ErrMissingDBUsername     = errors.New("DB_USERNAME env var is missing")
	ErrMissingDBPassword     = errors.New("DB_PASSWORD env var is missing")
	ErrMissingDBHost         = errors.New("DB_HOST env var is missing")
	ErrMissingDBDatabaseName = errors.New("DB_DATABASE_NAME env var is missing")
)
