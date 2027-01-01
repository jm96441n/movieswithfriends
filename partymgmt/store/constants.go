package store

import "errors"

type WatchStatusEnum string

const pgForeignKeyViolationCode = "23503"

// errors
var (
	ErrNoRecord                        = errors.New("store: no matching record found")
	ErrMemberIsOwner                   = errors.New("store: member is the owner of the party")
	ErrMemberPartyCombinationNotUnique = errors.New("store: member party combination not unique")
	ErrAlreadyMember                   = errors.New("store: already a member of the party")
	ErrNoMovieToPick                   = errors.New("store: party has no unwatched movie to pick")
)

const (
	WatchStatusUnwatched WatchStatusEnum = "unwatched"
	WatchStatusSelected  WatchStatusEnum = "selected"
	WatchStatusWatched   WatchStatusEnum = "watched"
)

// ActivityKind is a type of event in the history of a party.
type ActivityKind string

const (
	ActivityPartyCreated ActivityKind = "created"
	ActivityMemberJoined ActivityKind = "joined"
	ActivityMovieAdded   ActivityKind = "added"
	ActivityMovieWatched ActivityKind = "watched"
)
