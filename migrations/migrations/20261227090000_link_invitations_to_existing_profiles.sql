-- +goose Up
-- +goose StatementBegin
-- Invitations sent to an address before it had an account were never linked to the profile created later.
-- Leftovers for parties the person has since joined stay unlinked, so that they don't show up as new invitations.
WITH matches AS (
    SELECT DISTINCT ON (i.id_invitation) i.id_invitation, i.id_party, p.id_profile
    FROM invitations i
    JOIN accounts a ON lower(trim(a.email)) = lower(trim(i.email))
    JOIN profiles p ON p.id_account = a.id_account
    WHERE i.id_profile IS NULL
    ORDER BY i.id_invitation, a.email = i.email DESC, a.id_account
)
UPDATE invitations
SET id_profile = matches.id_profile
FROM matches
WHERE invitations.id_invitation = matches.id_invitation
AND NOT EXISTS (
    SELECT 1 FROM party_members pm
    WHERE pm.id_party = matches.id_party AND pm.id_member = matches.id_profile
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- The linked invitations cannot be told apart from the others, and they are valid either way.
SELECT 'down SQL query';
-- +goose StatementEnd
