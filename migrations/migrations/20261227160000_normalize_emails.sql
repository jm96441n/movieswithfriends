-- +goose Up
-- +goose StatementBegin
-- Store emails the way identityaccess.NormalizeEmail returns them. COLLATE "C" lowercases only ASCII letters, and \x0B is
-- the vertical tab, for which Postgres has no \v.
DO $$
DECLARE
    conflicts TEXT;
BEGIN
    -- A signup between the check and the update could cause a unique violation, whose detail contains the email.
    LOCK TABLE accounts, invitations IN ACCESS EXCLUSIVE MODE;

    SELECT string_agg(ids, '; ' ORDER BY first_id) INTO conflicts
    FROM (
        SELECT string_agg(id_account::TEXT, ', ' ORDER BY id_account) AS ids, min(id_account) AS first_id
        FROM accounts
        GROUP BY lower(btrim(email, E' \t\n\x0B\f\r') COLLATE "C")
        HAVING count(*) > 1
    ) duplicates;

    -- Migration errors are logged, so this names the accounts by ID only.
    IF conflicts IS NOT NULL THEN
        RAISE EXCEPTION 'accounts have emails that differ only in case or surrounding spaces, change or remove all but one of each group and migrate again (id_account, groups separated by semicolons): %', conflicts;
    END IF;

    UPDATE accounts
    SET email = lower(btrim(email, E' \t\n\x0B\f\r') COLLATE "C")
    WHERE email <> lower(btrim(email, E' \t\n\x0B\f\r') COLLATE "C");

    UPDATE invitations
    SET email = lower(btrim(email, E' \t\n\x0B\f\r') COLLATE "C")
    WHERE email <> lower(btrim(email, E' \t\n\x0B\f\r') COLLATE "C");
END $$;
-- +goose StatementEnd

-- With only normalized emails in the table, unique_email_addresses also rejects those that differ in case or spaces.
ALTER TABLE accounts ADD CONSTRAINT accounts_email_normalized
    CHECK (email = lower(btrim(email, E' \t\n\x0B\f\r') COLLATE "C"));

-- Signing up and changing the email look for the invitations to link.
CREATE INDEX idx_invitations_unlinked_email ON invitations (email) WHERE id_profile IS NULL;

-- +goose Down
-- unique_email_addresses was never dropped, so emails are again unique only as typed. The original case and spaces of the
-- emails are lost, so they stay normalized.
DROP INDEX idx_invitations_unlinked_email;
ALTER TABLE accounts DROP CONSTRAINT accounts_email_normalized;
