### LOCAL DEV
.DEFAULT_GOAL := run

.PHONY: setupprettier
setupprettier:
	npm install --save-dev prettier prettier-plugin-go-template

.PHONY: migrate
migrate:
	cd migrations && GOOSE_DBSTRING="user=$$DB_USERNAME password=$$DB_PASSWORD host=$$DB_HOST sslmode=disable dbname=movieswithfriends" GOOSE_DRIVER="postgres" goose up && cd ..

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
