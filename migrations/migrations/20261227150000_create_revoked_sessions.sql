-- +goose Up
-- +goose StatementBegin
-- Sessions live in signed cookies, so logging out has to be remembered for as long as a copy of the cookie could be used.
CREATE TABLE revoked_sessions (
    session_id_hash BYTEA PRIMARY KEY,
    expires_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_revoked_sessions_expires_at ON revoked_sessions (expires_at);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS revoked_sessions;
-- +goose StatementEnd
