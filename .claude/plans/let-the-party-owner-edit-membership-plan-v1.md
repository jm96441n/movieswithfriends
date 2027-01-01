---
title: Let the party owner edit membership
version: 1
created: 2026-12-31
---

# Let the party owner edit membership

Bead: `movieswithfriends-4po`

## Approach
- The party settings page gets a **Members** card where the owner removes members. The party page gets a **Leave Party** button for everyone except the owner.
- Both actions run the same store transaction, `RemoveMember`. It deletes the person's invitations to the party, their membership, and the movies they added that are not watched. An owner removal also turns off the invite link. Notifications are sent after the commit, as for accepted invitations.
- Confirmation uses `hx-confirm` on an `hx-post` button, as Decline and Reset Link already do.
- Rejected alternatives:
  - **Remove controls on the party page's member rows.** Bead `arj` removed menus there, and a test asserts that they stay away. Settings is already owner-only.
  - **One Bootstrap dialog per member.** More markup, and no gain over the confirmation pattern in use.
  - **Soft-deleting members (`removed_at`).** Every membership query would need a filter, and nothing needs the history.
  - **A list of blocked people.** The user chose to turn off the link instead.

## Goal And Scope
- Goal: the owner can remove a member, and a member can leave, without leftovers that reappear later.
- Scope in:
  - Owner removes a member from `/parties/{id}/edit`.
  - Member leaves from `/parties/{id}`.
  - Deleting that person's unwatched and selected movies and their invitations to the party.
  - Turning off the invite link on removal, but not on leaving.
  - Notifying the removed member, and notifying the owner when somebody leaves.
  - Closing the race in which a movie is added while its adder is being removed.
- Scope out:
  - Transferring ownership (user decision, separate bead) and deleting a party.
  - Blocking people from rejoining.
  - Cancelling pending invitations of people who never joined.
  - "Left" or "removed" events in Recent Activity.
- Success criteria:
  - After removal the person gets a 404 for the party, and it is gone from their party list, watch history and stats.
  - The old invite link gives the "not found" page. The owner can create a new link and can invite the person again by email.
  - Movies the person added stay only if watched. Everyone else's movies are untouched.
  - The owner can never be removed or leave, even with a hand-written request.
  - No invitation to this party for the removed person is left, with or without a linked profile.

## Repo Context
- `partymgmt/http/party_access.go`: `membersOnly` gives a 404 to non-members, and `ownerOnly` also gives a 403 to other members. Access is checked before the handler, outside any later transaction.
- `partymgmt/http/routes.go:62-71`: the settings routes. `partymgmt/http/party_members.go` holds only a comment that reserves the file for "remove member, leave party".
- `partymgmt/http/parties.go:22-54`: `editParty` and `updateParty`. The latter renders the same page again for an invalid name, so it also needs the members.
- `partymgmt/http/invitations.go:159-177`: `notifyPartyOwner`. Failures are logged and do not fail the request.
- `partymgmt/party.go`: `RequireMember`, `RequireOwner`, `AddMovieToParties`, `AcceptInvite`, `Party.GetPartyMembers`.
- `partymgmt/store/party_repository.go:25-39` `RunInTransaction`; `:234-250` `lockParty` (`FOR NO KEY UPDATE`, held while picking and watching); `:325-344` `CreatePartyMember`; `:450-469` `AddMovieToParties`; `:593-606` `DeleteInvite`, which matches `id_profile` only.
- `partymgmt/store/invite_links.go:66-75`: joining by link takes `FOR SHARE` on the party, so it waits for `lockParty` and the other way around.
- `partymgmt/store/invitations_repository.go:41-43, 128-129`: members can have leftover invitations, including some with no profile but the member's email. They are hidden only while the person is a member.
- `partymgmt/store/watcher_repository.go`: party list, watch history and stats all join `party_members`, so they follow membership without changes.
- `migrations/migrations/20231229140429_create_party_members.sql`: nothing references `party_members`, so a row can be deleted. `party_movies.id_added_by` references `profiles`.
- `migrations/migrations/20261228120000_add_invite_token_to_parties.sql`: `invite_token` is nullable and unique. `NULL` means no link.
- `ui/html/pages/parties/edit.gohtml`, `show.gohtml:33-39` (the owner's Party Settings button), `partials/invite_link.gohtml` (Create button when there is no token, and the `hx-confirm` pattern).
- `web.Redirect` sends `HX-Redirect` to htmx and a 303 to plain requests.
- Tests: `partymgmt/http/party_access_test.go` fails for any route missing from `partyRoutes`/`noPartyRoutes`, and has `seedPartyFixture` (Mia has one selected and one unwatched movie), `databaseState` and `newPartyApp`. Browser tests are in `e2e/party_management_test.go`.

## Assumptions
- id: A1
  statement: The feature covers removing and leaving. Ownership transfer is a separate bead.
  materiality: material
  grounded_in: user answer in round 1
- id: A2
  statement: The person's unwatched movies are deleted, including the selected one, and do not return if they rejoin. Watched movies stay with their name. This applies to removing and leaving.
  materiality: material
  grounded_in: user answer in round 1
- id: A3
  statement: Removing turns off the current invite link and the page says so. Leaving does not affect it.
  materiality: material
  grounded_in: user answer in round 1
- id: A4
  statement: The removed member and, when somebody leaves, the owner get an in-app notification.
  materiality: material
  grounded_in: user answer in round 1
- id: A5
  statement: A removed person can be invited by email again with no extra code, because `createInviteQuery` only rejects current members.
  materiality: material
  grounded_in: verified via partymgmt/store/invitations_repository.go:91-118
- id: A6
  statement: The owner is always a member and `id_owner` never changes, so a check inside the transaction is enough to protect the owner.
  materiality: material
  grounded_in: verified via partymgmt/store/party_repository.go:177-201 (CreateParty adds the owner; no query updates id_owner)
- id: A7
  statement: No migration is needed.
  materiality: material
  grounded_in: verified via migrations/migrations/20231229140429_create_party_members.sql and 20261228120000_add_invite_token_to_parties.sql
- id: A8
  statement: Changing `invite_token`, a uniquely constrained column, takes the strongest row lock on the party, which conflicts with the `KEY SHARE` lock of foreign key checks. It therefore has to be the last statement of the transaction.
  materiality: material
  grounded_in: default — see NQ1 (documented PostgreSQL row locking; the concurrency test in step 2 checks it)
- id: A9
  statement: `hx-confirm` is an acceptable confirmation for a destructive action here.
  materiality: non-material
  grounded_in: verified via ui/html/partials/party_list.gohtml (Decline) and partials/invite_link.gohtml (Reset Link)

## Proposed Plan

### Slice 1: The owner removes a member from the settings page

1. **Store: remove a member in one transaction**
   - What: in `partymgmt/store/party_repository.go` add
     `RemoveMember(ctx, idParty, idMember int, disableInviteLink bool) (RemovedMember, error)`.
     `RemovedMember` has `FirstName`, `LastName` and `InviteLinkDisabled`, and a `LogValue` that leaves out the names. Inside `RunInTransaction`, in this order:
     1. `lockParty`. `ErrNoRecord` if the party does not exist.
     2. Read the owner with `GetPartyOwnerAndName`. If it is `idMember`, return the new `store.ErrMemberIsOwner`.
     3. Delete from `invitations` for the party where `id_profile` is the member, or where `id_profile IS NULL` and `email` is that of the member's account.
     4. Delete the `party_members` row, returning the name from `profiles`. No row: `ErrNoRecord`, which rolls everything back.
     5. Delete from `party_movies` where `id_added_by` is the member and `watch_status <> 'watched'`.
     6. If `disableInviteLink`, set `invite_token = NULL` where it is not null. `InviteLinkDisabled` is whether a row changed.
   - Why: a partial removal would leave movies or invitations that show up again later. The order matters:
     - Invitations before membership is the order of `AcceptInvite`, so the two cannot deadlock.
     - Movies after membership lets the delete see a movie committed while it waited (step 2).
     - The link last, because of A8.
   - Depends on: steps [], assumptions [A2, A3, A6, A7, A8]
   - Unblocks: steps [2, 3, 6]
   - How to verify: `TestRemoveMember` in `party_repository_test.go`, table-driven. Cases: unwatched and selected movies gone, watched kept; another member's movies, and the same person's movies and membership in a second party, kept; linked and unlinked invitations gone, someone else's kept; link disabled, kept when the flag is false, `InviteLinkDisabled` false when there was none; owner, non-member and missing party change nothing.
   - Failure modes: an unlinked invitation survives and the party still lists a pending invite. The unlinked-invitation case catches it.

2. **Close the race between adding a movie and being removed**
   - What: add `PartyRepository.LockMemberships(ctx, idWatcher int, idParties []int) (int, error)`, which selects the watcher's `party_members` rows `ORDER BY id_party FOR KEY SHARE` and returns how many it locked. `PartyService.AddMovieToParties` runs it and the existing insert in one `RunInTransaction`, and returns `ErrPartyNotFound` if the count is lower than the number of distinct parties. `addMovieToParties` in `http/party_movies.go` answers that error with `renderNotFound`.
   - Why: `membersOnly` checks access before the insert. A removal in between would leave an unwatched movie from a non-member that nobody can clean up. The repository's own `AddMovieToParties` stays as it is, because its tests add movies for non-members on purpose.
   - Depends on: steps [1], assumptions [A2, A8]
   - Unblocks: steps [7]
   - How to verify:
     - Service test: adding as a non-member returns `ErrPartyNotFound` and adds nothing, also when only one of two parties is affected.
     - `TestRemoveMember_Concurrent`, modelled on `TestSelectMovieForParty_Concurrent`: run removal beside adding, picking, watching, and joining by link, for 30 rounds under a context timeout. Expect no deadlock (`40P01`) and never an unwatched movie by a non-member. A person who joined again by link must have done so before the link was turned off, so after the removal they are not a member.
     - The existing "does not wait for a pick" test still passes.
   - Failure modes: deadlock from a wrong lock order, seen as `40P01` or a timeout in the concurrent test.

3. **Service: `PartyService.RemoveMember`**
   - What: in `partymgmt/party.go` add `RemoveMember(ctx, idParty, idMember) (RemovedMember, error)`, which calls the store with `disableInviteLink = true`. New errors: `ErrNotAMember` from `store.ErrNoRecord`, and `ErrOwnerCannotLeave` from `store.ErrMemberIsOwner`. The comment says that it does not check who is asking, see `RequireOwner`, as for `RenameParty`.
   - Why: keeps store errors out of the handler and the link rule (A3) in the domain.
   - Depends on: steps [1], assumptions [A3]
   - Unblocks: steps [4]
   - How to verify: covered by the handler tests in step 4. `go vet` and staticcheck pass.
   - Failure modes: a non-member reported as a 500. The "already removed" handler test catches it.

4. **Route and handler: `POST /parties/{id}/members/{member_id}/remove`**
   - What: register with `h.ownerOnly(partyIDFromPath("id"), h.removeMember)` and `AuthenticatedRoute: true`. Implement in `partymgmt/http/party_members.go`, replacing its outdated comment. `{member_id}` is the profile ID.
     - Invalid ID: `renderNotFound`.
     - `ErrOwnerCannotLeave`: 403 through `ClientError`.
     - `ErrNotAMember`: error flash "This person is no longer in the party.", back to settings.
     - Success: info flash "Mia Smith was removed from the party.", plus "The old invite link no longer works." if `InviteLinkDisabled`. Then notify the member with "You were removed from <party>", and go back to settings with `web.Redirect`.
     - A failed notification is logged and does not fail the request. Logs and span attributes hold IDs, never names.
   - Why: this is the owner's action. A friendly answer for someone already gone covers a second tab and a member who just left.
   - Depends on: steps [3], assumptions [A4]
   - Unblocks: steps [5]
   - How to verify: add the route to `partyRoutes` (owner 303, member 403); the existing access test then covers outsiders, invited people and missing parties. New `party_members_test.go`: success for plain and htmx requests, flash text with and without a link, one notification for the member and none for the owner, already removed, owner's own ID, member of another party, invalid IDs, old link gives a 404, inviting the person again works and they can accept.
   - Failure modes: an ID from another party removes someone. `databaseState` before and after catches it.

5. **Settings page: the Members card**
   - What: give `partyEditTemplateData` the members, loaded by one helper that `editParty` and the invalid-name branch of `updateParty` share, through `Party.GetPartyMembers`. In `edit.gohtml` add a card below the name form: avatar, name, join date, an Owner badge on the owner's row, and on every other row a `btn-outline-danger btn-sm` Remove button with `aria-label="Remove Mia Smith"`, `hx-post` and
     `hx-confirm="Remove Mia Smith from the party? The movies they added that you have not watched are deleted, and the current invite link stops working."`
     With no other members, show "Nobody else has joined yet."
   - Why: this is the page the bead asks for, and the confirmation names everything that cannot be undone.
   - Depends on: steps [4], assumptions [A9]
   - Unblocks: steps [7]
   - How to verify: extend `party_edit_test.go`: both members listed, exactly one Remove button, none for the owner, names escaped in text and attributes, and the card is still there after an invalid rename. Screenshot at 390px.
   - Failure modes: a long name pushes the button off a phone screen. Extend e2e `testLongWordsFitOnPhones` to the settings page.

### Slice 2: A member leaves the party

6. **Leave: service, route, handler and button**
   - What:
     - `PartyService.LeaveParty(ctx, idWatcher, idParty) error`, which calls the store with `disableInviteLink = false`.
     - `POST /parties/{id}/leave` with `membersOnly`. The handler reads the party name first. On success: info flash "You left <party>.", `notifyPartyOwner(..., "left")`, and `web.Redirect` to `/parties`. `ErrOwnerCannotLeave` gives a 403. `ErrNotAMember` (lost a race) goes to `/parties` without a message.
     - In `show.gohtml`, in the place where the owner has Party Settings, a `btn-outline-light` Leave Party button with
       `hx-confirm="Leave this party? The movies you added that are not watched yet are deleted. You need a new invitation or the invite link to come back."`
   - Why: members no longer depend on the owner. The button never shows for the owner, and the server refuses them too.
   - Depends on: steps [1], assumptions [A1, A2, A3, A4, A6]
   - Unblocks: steps [7]
   - How to verify: add the route to `partyRoutes` (member 303, owner 403). Handler tests: one notification for the owner ("Mia Smith left Movie Club", or "Someone" without a name in the context) and none for the member, the link still works, movies as in A2, owner's request changes nothing. Page test: members see the button and not Settings, the owner the other way around.
   - Failure modes: the button also shows for the owner, who then gets an error. The page test catches it.

7. **Browser tests and final checks**
   - What: in `e2e/party_management_test.go` add
     - `testRemoveMember`: dismissing the confirmation changes nothing; accepting it shows the message, the row is gone, and the party page shows one member fewer and the old link gone from the invite dialog.
     - `testLeaveParty`: after confirming, the party list opens with the message and without the party, and the party's address gives the 404 page.
   - Why: `hx-confirm` and `HX-Redirect` only work together in a real browser.
   - Depends on: steps [2, 5, 6], assumptions [A9]
   - Unblocks: steps []
   - How to verify: `make e2e TEST=TestCreateParty`, then the commands under Validation.
   - Failure modes: Playwright dismisses dialogs unless a handler accepts them, so a test without one fails at the message.

## Blocking Questions
- None.

## Non-Blocking Questions
- id: NQ1
  question: Does turning off the link take a lock that could deadlock with members joining or adding movies?
  why_it_matters: It fixes the order of the statements in step 1.
  default_assumption: Yes, so it comes last. The concurrent test in step 2 has to confirm that there is no deadlock.
- id: NQ2
  question: Should removals and departures be counted in telemetry, as accepted and declined invitations are?
  why_it_matters: It would add methods to `TelemetryProvider` and its test doubles.
  default_assumption: No. Spans and info logs with IDs are enough.
- id: NQ3
  question: Should the removal notification name the owner?
  why_it_matters: Wording only.
  default_assumption: No, "You were removed from Movie Club".
- id: NQ4
  question: Should the party cards on `/parties` also offer Leave?
  why_it_matters: Bead arj removed a dead Leave Party item there.
  default_assumption: No, only the party page, where people see what they give up.

## Risks
- risk: The owner removes the wrong person, whose unwatched movies cannot be restored.
  likelihood: Low
  impact: Medium
  mitigation: The confirmation has the name and says what is deleted. The person can be invited again.
- risk: Deadlocks with picking, adding or joining.
  likelihood: Low
  impact: Medium
  mitigation: A fixed statement order and the concurrent test. Postgres aborts one side, so no half-finished removal is saved.
- risk: The selected movie disappears shortly before movie night.
  likelihood: Medium
  impact: Low
  mitigation: Chosen by the user. The party page falls back to "No Movie Selected" and offers a new pick.
- risk: The owner does not notice that the shared link stopped working.
  likelihood: Medium
  impact: Low
  mitigation: Both the confirmation and the message say it. The invite dialog offers a new link.

## Rollout And Migration
- No schema change, feature flag or new configuration.
- Slice 1 and slice 2 can each go to `main` on their own, in that order. A push to `main` that passes CI goes live.
- Rollback is a code revert. Rows that were already deleted do not come back.
- File a standalone bead for transferring ownership when this plan becomes beads (A1).

## Validation
- `go test -count=1 -p 2 ./...`
- `go test -race ./partymgmt/...`
- `make lint`, and `go vet ./...` in `e2e`
- `make e2e TEST=TestCreateParty`, then the full `make e2e`
- `make build-assets` only if `ui/static` changes, which is not planned
- Screenshots at 390px: settings page with a long member name, party page as a member
- By hand with two accounts: remove, open the old link, invite again, accept, leave
- Diagnosis: spans `PartyRepository.RemoveMember`, `PartyService.RemoveMember` and `PartyService.LeaveParty`, and one info log per success with `party_id` and `watcher_id`. No names, emails or tokens.

## Self-Critique Summary
- Pass 1 found / fixed:
  - `DeleteInvite` misses invitations without a profile, so `RemoveMember` has its own query that also matches the account's email.
  - An invalid rename renders the settings page again and would have lost the Members card. Both paths now share a helper.
  - A movie could be added after the access check but before the removal. Step 2 closes this.
- Pass 2 found / fixed:
  - Filtering by membership inside the store's `AddMovieToParties` would have broken its tests and reported success without adding anything. The check moved to the service and returns an error.
  - Turning off the link first could deadlock with a movie being added, so it is now last.
  - An owner could send the leave request by hand, so the store refuses it as well.
- Not fixed and why:
  - Movies added by people whose membership was deleted directly in the database stay. There is no such path in the app.

## Confidence
- level: High
- rationale: The code involved was read, all product decisions are answered, no migration is needed, and every step has a named test.
- what_would_increase_confidence: Running the concurrent test from step 2 against real Postgres, since the lock order is reasoned and not yet tested.

## Revision Log
- v1: initial plan
