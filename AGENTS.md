# Agent Guidelines for movieswithfriends

This document provides essential information for AI coding agents working in this repository.

## Project Overview

**Tech Stack:** Go 1.27, PostgreSQL 17, htmx, Bootstrap 5, OpenTelemetry  
**Architecture:** Domain-Driven Design with clear bounded contexts  
**Domains:** `identityaccess` (users/auth), `partymgmt` (parties/movies)

## Build, Test, and Lint Commands

### Development
```bash
make run                    # Start app with docker-compose + hot reload
make build-assets           # Build & minify JavaScript assets with fingerprinting
make migrate                # Run database migrations (goose); the app also applies them at startup
make seed                   # Empty the database, then fill it with test data
make psql                   # Connect to PostgreSQL via docker
```

`make migrate` and `make seed` use the database from `docker-compose.yml` by default. To use another one, set `DB_HOST` (`host` or `host:port`), `DB_MIGRATION_USER`, `DB_MIGRATION_PASSWORD` and `DB_DATABASE_NAME` in the environment. `make seed` deletes all data in that database, so it refuses a host that is not local (`localhost`, a loopback address, `0.0.0.0` or a unix socket). To empty and seed a remote database, set all four variables and run `go run ./tools/seed -drop -allow-remote-drop`. A tunnel to a remote database counts as local, so check `DB_HOST` first.

### Testing
```bash
go test ./...               # Run all Go unit tests
go test ./path/to/package   # Run tests for specific package
go test -run TestName       # Run single test by name
make e2e                    # Run all Playwright e2e tests
make e2e TEST=testname      # Run single e2e test (e.g., TEST=Login; -run is case-sensitive)
make e2e headless=false     # Run e2e tests with visible browser
```

### Linting
```bash
make lint                   # Run vet + staticcheck
make vet                    # Run go vet only
make staticcheck            # Run staticcheck only
```

## Code Style Guidelines

### Go Conventions

#### Imports
- Group imports: stdlib → third-party → local
- Separate groups with blank lines
- Use goimports for automatic formatting

```go
import (
    "context"
    "errors"
    "fmt"
    
    "github.com/jackc/pgx/v5/pgxpool"
    "go.opentelemetry.io/otel"
    
    "github.com/jm96441n/movieswithfriends/identityaccess"
    "github.com/jm96441n/movieswithfriends/metrics"
)
```

#### Naming Conventions
- **Packages:** Lowercase, single word (`partymgmt`, `identityaccess`)
- **Files:** Snake_case (`party_repository.go`, `tmdb_client.go`)
- **Structs/Interfaces:** PascalCase (`PartyService`, `UserRepository`)
- **Functions/Methods:** PascalCase for exported, camelCase for unexported
- **Variables:** camelCase
- **Constants:** camelCase or UPPER_CASE for package-level

#### Error Handling
- Define custom error variables at package level:
  ```go
  var ErrPartyNotFound = errors.New("party not found")
  ```
- Wrap errors with context:
  ```go
  return fmt.Errorf("failed to create party: %w", err)
  ```
- Return errors as last return value
- Use custom error types for validation errors with multiple fields

#### Context Usage
- Always pass `context.Context` as first parameter
- Propagate context through all layers (handlers → services → repositories)
- Use context for cancellation, timeouts, and request-scoped values

#### Testing Patterns
- Use `t.Parallel()` for parallel test execution
- Table-driven tests with map[string]func pattern:
  ```go
  tests := map[string]func(t *testing.T){
      "success case": func(t *testing.T) { /* ... */ },
      "error case": func(t *testing.T) { /* ... */ },
  }
  ```
- Use testhelpers for common setup (database, user creation)
- `testhelpers.SetupConnPool(ctx, t, schemaName)` creates the schema and removes it (and closes the pool) when the test ends; each test needs its own schema name of at most 63 bytes
- Subtests that share a pool can empty its tables with `testhelpers.CleanupAndResetDB(ctx, t, connPool, schemaName)`
- E2E tests use Playwright with page object pattern

### Database Patterns

#### Repository Layer
- Use repository pattern for data access (`*Repository` structs)
- Interface type `Querier` abstracts pgx.Tx and pgxpool.Pool
- Transaction wrapper pattern for atomic operations
- Callback pattern for row scanning:
  ```go
  func (r *Repository) GetItems(ctx context.Context, fn func(item Item)) error
  ```

#### Queries
- Write raw SQL (no ORM)
- Use parameter placeholders: `$1`, `$2`, etc.
- Migrations live in `migrations/migrations/` (Goose format)
- Test isolation: schema-per-test with Testcontainers

### Observability

#### Telemetry
- Create spans for all significant operations:
  ```go
  ctx, span, _ := metrics.SpanFromContext(ctx, "operation.name")
  defer span.End()
  ```
- Add attributes to spans for debugging:
  ```go
  span.SetAttributes(attribute.String("user.id", userID))
  ```
- Use structured logging with `slog`
- `newHTTPServer` wraps the whole app in the telemetry middleware; do not wrap routes again, because each request would be counted twice

### Web Layer

#### HTTP Handlers
- Handlers are plain `net/http` handler methods:
  ```go
  func (h *Handlers) Name(w http.ResponseWriter, r *http.Request)
  ```
- Handlers for routes that take a party ID have a third parameter, `partyRequest`; register them through `membersOnly` or `ownerOnly`, which check access (routes for invited people are the exception)
- `web.Routes` adds the auth middleware; set `AuthenticatedRoute` on routes that need a login
- `web.Routes` parses the query and form and rejects invalid ones (a GET with a malformed query still loads); read values with `r.FormValue`, or `r.PostFormValue` for credentials
- Redirect with `web.Redirect(w, r, "/path")` in every handler that an htmx request can reach, because htmx follows an `http.Redirect` and swaps the whole target page into the current one; `http.Redirect` with `http.StatusSeeOther` is fine for handlers that only plain forms reach
- Choose between a page and a fragment with `web.WantsFragment(w, r)` instead of reading `HX-Request`; it also sets `Vary`, so call it before writing the response

#### Templates
- Use Go html/template with `.gohtml` extension
- Base template pattern with blocks: `{{ define "base" }}`
- Template functions registered (e.g., `assetPath` for fingerprinted assets)
- Flash messages for user feedback via sessions

#### Frontend
- Vanilla JavaScript (no frameworks)
- htmx for AJAX interactions (v1.9.9)
- Bootstrap 5.3.2 for UI components
- Event-driven architecture with custom events
- Asset pipeline: custom Go tool for minification + fingerprinting; third-party files live in `ui/static/vendor/` as released upstream, except that the Google Fonts stylesheets point to local font files. The tool rewrites the relative `url()` references of every stylesheet, and minifies each `.js` and `.css` file without `.min` in its name, vendored ones such as `inter.css` included

### Configuration

- All config via environment variables (use `.envrc` for local dev)
- No hardcoded secrets in code
- `CLIENT_IP_HEADER` (optional) names the request header with the client's address, such as `CF-Connecting-IP`, and turns on the limits of failed logins and of signups per client. Set it only if every request passes a proxy that sets this header itself, because otherwise clients can choose their address
- Docker Compose for local development
- Multi-stage Dockerfile (dev and prod targets)
- `.github/workflows/ci.yml` tests pull requests and pushes to `main`; a push to `main` that passes publishes `ghcr.io/jm96441n/movieswithfriends:main`, which goes live by itself

## Architecture Principles

1. **Domain-Driven Design:** Keep domain logic in domain packages
   - HTTP handlers live in `<domain>/http/` subdirectories
   - Each domain exposes routes through a `RegisterRoutes()` method
   - Each domain declares a small `renderer` interface, which `web.Renderer` implements (see `web/RENDERING.md`)
2. **Repository Pattern:** Data access abstraction in `store/` directories
3. **Service Layer:** Business logic in `*Service` structs
4. **No ORM:** Direct SQL with pgx driver for clarity and performance
5. **Embedded Assets:** Use `//go:embed` for templates and static files
6. **Test Isolation:** Schema-per-test pattern prevents test interference
7. **Observability-First:** Instrument everything for production debugging

## Key Files and Directories

```
cmd/movieswithfriends/      # Application entry point
config/                     # Configuration loading
identityaccess/             # User authentication domain
  ├── http/                 # Domain HTTP handlers (sessions, signup, profiles)
  └── store/                # User repository
partymgmt/                  # Party management domain
  ├── http/                 # Domain HTTP handlers (parties, movies, invitations)
  └── store/                # Party repository
migrations/migrations/      # Database migrations
web/                        # Web layer (routing, middleware, rendering)
ui/html/                    # Go templates
ui/static/js/               # JavaScript source files
ui/dist/                    # Built/fingerprinted assets
tools/                      # Dev tools (asset builder, keygen, seed)
testhelpers/                # Shared test utilities
e2e/                        # Playwright e2e tests (11 tests)
infra/                      # Local-dev support (postgres init script, otel collector config)
```

## Common Tasks

### Adding a New Feature
1. Identify the domain (identityaccess or partymgmt)
2. Add domain logic to domain package
3. Create/update repository methods in `store/`
4. Add service methods if needed
5. Create HTTP handler in `<domain>/http/`
6. Register route in domain's `RegisterRoutes()` method
7. Add template in `ui/html/`
8. Write tests at each layer
9. Add e2e test if user-facing

### Database Changes
1. Create migration: `goose -dir migrations/migrations create migration_name sql`
2. Write up migration SQL
3. Write down migration SQL
4. Run migrations: `make migrate`, or restart the app, which applies them at startup
5. Update repository layer to use new schema

### Adding Dependencies
```bash
go get github.com/package/name
go mod tidy
```

## Notes for Agents

- Always run tests after changes: `go test ./...`
- Use `make lint` before committing
- Format Go templates with Prettier: `make setupprettier` first
- Database tests require Docker (Testcontainers)
- E2E tests require Playwright: see `e2e/README.md`
- Asset changes require rebuild: `make build-assets`

## Landing the Plane (Session Completion)

**When ending a work session**, you MUST complete ALL steps below. Work is NOT complete until `git push` succeeds.

**MANDATORY WORKFLOW:**

1. **File issues for remaining work** - Create issues for anything that needs follow-up
2. **Run quality gates** (if code changed) - Tests, linters, builds
3. **Update issue status** - Close finished work, update in-progress items
4. **PUSH TO REMOTE** - This is MANDATORY:
   ```bash
   git pull --rebase
   bd sync
   git push
   git status  # MUST show "up to date with origin"
   ```
5. **Clean up** - Clear stashes, prune remote branches
6. **Verify** - All changes committed AND pushed
7. **Hand off** - Provide context for next session

**CRITICAL RULES:**
- Work is NOT complete until `git push` succeeds
- NEVER stop before pushing - that leaves work stranded locally
- NEVER say "ready to push when you are" - YOU must push
- If push fails, resolve and retry until it succeeds
