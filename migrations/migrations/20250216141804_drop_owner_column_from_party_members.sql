-- +goose Up
-- +goose StatementBegin
SELECT 'up SQL query';
ALTER TABLE party_members DROP COLUMN owner;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SELECT 'down SQL query';
ALTER TABLE party_members ADD COLUMN owner BOOLEAN NOT NULL DEFAULT FALSE;
UPDATE party_members
SET owner = TRUE
FROM parties
WHERE parties.id_party = party_members.id_party
AND parties.id_owner = party_members.id_member;
-- +goose StatementEnd
