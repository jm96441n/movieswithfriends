-- +goose Up
-- Linking compares invitations with a normalized email, so an invitation stored in another form would never be linked.
-- No other spelling may be added between the update and the constraint.
LOCK TABLE invitations IN ACCESS EXCLUSIVE MODE;

-- This is the rule of accounts_email_normalized.
UPDATE invitations
SET email = lower(btrim(email, E' \t\n\x0B\f\r') COLLATE "C")
WHERE email <> lower(btrim(email, E' \t\n\x0B\f\r') COLLATE "C");

ALTER TABLE invitations ADD CONSTRAINT invitations_email_normalized
    CHECK (email = lower(btrim(email, E' \t\n\x0B\f\r') COLLATE "C"));

-- +goose Down
-- The original case and spaces of the emails are lost, so they stay normalized.
ALTER TABLE invitations DROP CONSTRAINT invitations_email_normalized;
