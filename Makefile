### LOCAL DEV
.DEFAULT_GOAL := run

.PHONY: setupprettier
setupprettier:
	npm install --save-dev prettier prettier-plugin-go-template

# The defaults match docker-compose.yml. The shell expands the variables, so that make does not print their values.
define export_db_env
export DB_HOST="$${DB_HOST:-localhost}" \
	DB_MIGRATION_USER="$${DB_MIGRATION_USER:-migration_user}" \
	DB_MIGRATION_PASSWORD="$${DB_MIGRATION_PASSWORD:-migration_password}" \
	DB_DATABASE_NAME="$${DB_DATABASE_NAME:-movieswithfriends}"
endef

# The credentials are not in GOOSE_DBSTRING, where they would need escaping and could end up in error messages.
.PHONY: migrate
migrate:
	$(export_db_env); \
	PGUSER="$$DB_MIGRATION_USER" PGPASSWORD="$$DB_MIGRATION_PASSWORD" PGDATABASE="$$DB_DATABASE_NAME" \
	GOOSE_DRIVER=postgres GOOSE_DBSTRING="postgres://$$DB_HOST/" \
	goose -dir migrations/migrations -table goose_db_version up

.PHONY: build-assets
build-assets:
	go run ./tools/assetbuilder/

.PHONY: psql
psql:
	docker compose exec -it db psql -U postgres movieswithfriends

.PHONY: run
run:
	docker compose up --build

.PHONY: seed
seed:
	$(export_db_env); \
	go run ./tools/seed -drop

### TESTS
headless ?= true

.PHONY: e2e
e2e:
	cd ./e2e && gotestsum -- ./... -count=1 -run="$(TEST)" -headless=$(headless)


### LINT
.PHONY: staticcheck
staticcheck:
	@staticcheck ./...

.PHONY: vet
vet:
	@go vet ./...

.PHONY: lint
lint: vet staticcheck
