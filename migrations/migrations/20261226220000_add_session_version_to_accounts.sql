-- +goose Up
-- +goose StatementBegin
ALTER TABLE accounts ADD COLUMN session_version INT NOT NULL DEFAULT 1;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE accounts DROP COLUMN session_version;
-- +goose StatementEnd
