package store

import "errors"

type WatchStatusEnum string

const (
	pgForeignKeyViolationCode = "23503"
	pgUniqueViolationCode     = "23505"
)

// errors
var (
	ErrNoRecord                        = errors.New("store: no matching record found")
	ErrMemberPartyCombinationNotUnique = errors.New("store: member party combination not unique")
	ErrNoMovieToPick                   = errors.New("store: party has no unwatched movie to pick")
	ErrDuplicatePartyName              = errors.New("party name already exists")
	ErrDuplicatePartyShortID           = errors.New("party short id already exists")
	ErrDuplicateEmailAddress           = errors.New("email address already exists")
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
