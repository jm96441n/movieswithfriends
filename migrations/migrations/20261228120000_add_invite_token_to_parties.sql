-- +goose Up
-- Parties have no invite link until their owner creates one. The token is not hashed, because the owner can copy the link
-- again later.
ALTER TABLE parties ADD COLUMN invite_token TEXT;
ALTER TABLE parties ADD CONSTRAINT unique_parties_invite_token UNIQUE (invite_token);

-- +goose Down
ALTER TABLE parties DROP COLUMN invite_token;
