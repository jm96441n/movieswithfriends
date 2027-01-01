package partymgmt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jm96441n/movieswithfriends/metrics"
	"github.com/jm96441n/movieswithfriends/partymgmt/store"
)

var (
	ErrInvitationNotFound = errors.New("invitation not found")
	// ErrAlreadyMember is returned when inviting somebody who is in the party.
	ErrAlreadyMember = errors.New("already a member of the party")
	// ErrPartyNotFound also covers parties the watcher is not a member of, so that callers cannot tell them apart.
	ErrPartyNotFound = errors.New("party not found")
	ErrNotPartyOwner = errors.New("not the owner of the party")
	// ErrNotAMember is returned when somebody who is not in the party is removed or leaves. Nothing was changed, so the party still has
	// its invite link if it had one, see GetInviteToken.
	ErrNotAMember = errors.New("not a member of the party")
	// ErrOwnerCannotLeave is returned when the owner of the party is removed or leaves. Nothing was changed.
	ErrOwnerCannotLeave = errors.New("the owner cannot leave the party")

	ErrPartyNameRequired = errors.New("party name is required")
	ErrPartyNameTooLong  = fmt.Errorf("party name must be %d characters or fewer", MaxPartyNameLength)
)

// MaxPartyNameLength is the number of characters that fit in the database column.
const MaxPartyNameLength = 100

type PartyService struct {
	db store.PartyRepository
}

// PartyMovie has zero values for details of the movie that are not known.
type PartyMovie struct {
	ID    int    `json:"id_movie"`
	Title string `json:"title"`
	// ReleaseDate is formatted as YYYY-MM-DD.
	ReleaseDate string `json:"release_date"`
	TrailerURL  string `json:"trailer_url"`
	PosterURL   string `json:"poster_url"`
	Runtime     int    `json:"runtime"`
	// Rating is the average vote on TMDB, from 0 to 10.
	Rating    float64   `json:"rating"`
	Tagline   string    `json:"tagline"`
	Genres    []string  `json:"genres"`
	WatchDate time.Time `json:"watch_date"`
	AddedBy   FullName  `json:"added_by"`
	AddedOn   time.Time `json:"created_at"`
	PartyName string
}

// LogValue implements slog.LogValuer so that logging the movie never exposes the name of the user who added it or of the
// party.
func (p PartyMovie) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("movieID", p.ID))
}

type MoviesByStatus struct {
	WatchedMovies   []PartyMovie
	UnwatchedMovies []PartyMovie
	SelectedMovie   *PartyMovie
}

// LogValue implements slog.LogValuer so that logging the movies never exposes the names of the users who added them.
func (m MoviesByStatus) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("watchedMovies", len(m.WatchedMovies)),
		slog.Int("unwatchedMovies", len(m.UnwatchedMovies)),
		slog.Bool("hasSelectedMovie", m.SelectedMovie != nil),
	)
}

type PartyMember struct {
	FirstName string
	LastName  string
	ID        int
	IDWatcher int
	JoinedOn  time.Time
}

// LogValue implements slog.LogValuer so that logging the member never exposes the name.
func (p PartyMember) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("memberID", p.ID),
		slog.Int("watcherID", p.IDWatcher),
	)
}

// recentActivityLimit is the number of events shown on the party page.
const recentActivityLimit = 8

// PartyActivity is an event in the history of a party.
type PartyActivity struct {
	Kind       store.ActivityKind
	OccurredAt time.Time
	// Actor is empty for watched movies.
	Actor FullName
	// MovieID and MovieTitle are only set for added and watched movies.
	MovieID    int
	MovieTitle string
}

// LogValue implements slog.LogValuer so that logging the event never exposes the name of the user who caused it.
func (p PartyActivity) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("kind", string(p.Kind)),
		slog.Int("movieID", p.MovieID),
	)
}

type Party struct {
	ID           int
	Name         string
	Members      []PartyMember
	MemberCount  int
	MovieCount   int
	WatchedCount int
	IDOwner      int

	MoviesByStatus MoviesByStatus
	RecentActivity []PartyActivity
	db             store.PartyRepository
}

// LogValue implements slog.LogValuer so that logging the party never exposes its name or those of its members.
func (p Party) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("partyID", p.ID),
		slog.Int("ownerID", p.IDOwner),
		slog.Int("memberCount", p.MemberCount),
		slog.Int("movieCount", p.MovieCount),
		slog.Int("watchedCount", p.WatchedCount),
	)
}

func NewPartyService(db store.PartyRepository) PartyService {
	return PartyService{
		db: db,
	}
}

// TODO: group these args so they can't be mixed up
func (s PartyService) NewParty(ctx context.Context, id int, name string, movieCount, memberCount, idOwner int) Party {
	_, span, _ := metrics.SpanFromContext(ctx, "PartyService.NewParty")
	defer span.End()
	return Party{
		ID:          id,
		Name:        name,
		MovieCount:  movieCount,
		MemberCount: memberCount,
		IDOwner:     idOwner,
		db:          s.db,
	}
}

// CreateParty creates a party owned by the member. It returns ErrPartyNameRequired or ErrPartyNameTooLong for an invalid
// name.
func (s PartyService) CreateParty(ctx context.Context, idMember int, name string) (int, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyService.CreateParty")
	defer span.End()

	name, err := cleanPartyName(name)
	if err != nil {
		return 0, err
	}

	return s.db.CreateParty(ctx, idMember, name)
}

// cleanPartyName returns the name without surrounding whitespace, or ErrPartyNameRequired or ErrPartyNameTooLong. Like
// Postgres, it counts characters rather than bytes.
func cleanPartyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", ErrPartyNameRequired
	}
	if utf8.RuneCountInString(name) > MaxPartyNameLength {
		return "", ErrPartyNameTooLong
	}
	return name, nil
}

// RenameParty does not check who is asking, see RequireOwner. It returns ErrPartyNameRequired or ErrPartyNameTooLong for
// an invalid name, and ErrPartyNotFound when the party does not exist.
func (s PartyService) RenameParty(ctx context.Context, idParty int, name string) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyService.RenameParty")
	defer span.End()

	name, err := cleanPartyName(name)
	if err != nil {
		return err
	}

	err = s.db.RenameParty(ctx, idParty, name)
	if errors.Is(err, store.ErrNoRecord) {
		return ErrPartyNotFound
	}
	if err != nil {
		return fmt.Errorf("failed to rename party %d: %w", idParty, err)
	}
	return nil
}

// RemoveMember does not check who is asking, see RequireOwner. It removes the member with their invitations to the party
// and the movies they added that are not watched, and turns off the party's invite link, because the person could rejoin
// with it. It returns ErrNotAMember when the person is not in the party, and ErrOwnerCannotLeave for the owner.
func (s PartyService) RemoveMember(ctx context.Context, idParty, idMember int) (store.RemovedMember, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyService.RemoveMember")
	defer span.End()

	removed, err := s.db.RemoveMember(ctx, idParty, idMember, true)
	return removed, removeMemberError(idParty, idMember, err)
}

// LeaveParty removes the watcher like RemoveMember, with the same errors, but keeps the party's invite link: nobody was
// thrown out, so the others and the person who left may go on using it.
func (s PartyService) LeaveParty(ctx context.Context, idWatcher, idParty int) (store.RemovedMember, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyService.LeaveParty")
	defer span.End()

	removed, err := s.db.RemoveMember(ctx, idParty, idWatcher, false)
	return removed, removeMemberError(idParty, idWatcher, err)
}

func removeMemberError(idParty, idMember int, err error) error {
	if errors.Is(err, store.ErrNoRecord) {
		return ErrNotAMember
	}
	if errors.Is(err, store.ErrMemberIsOwner) {
		return ErrOwnerCannotLeave
	}
	if err != nil {
		return fmt.Errorf("failed to remove member %d from party %d: %w", idMember, idParty, err)
	}
	return nil
}

// AddMovieToParties adds the movie to all of the parties or, when it fails, to none. Parties that already have the movie
// are skipped. It returns ErrPartyNotFound unless the watcher is a member of every party, and ErrMovieDoesNotExist for an
// unknown movie.
func (s PartyService) AddMovieToParties(ctx context.Context, idWatcher, idMovie int, idParties []int) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyService.AddMovieToParties")
	defer span.End()

	distinct := slices.Compact(slices.Sorted(slices.Values(idParties)))
	err := s.db.RunInTransaction(ctx, func(ctx context.Context, db store.PartyRepository) error {
		// An earlier check is not enough: a member who was removed since then would leave a movie that nobody can clean up.
		// With the lock, a removal that comes later waits, and then deletes the movie too.
		locked, err := db.LockMemberships(ctx, idWatcher, distinct)
		if err != nil {
			return fmt.Errorf("failed to lock memberships: %w", err)
		}
		if locked < len(distinct) {
			return ErrPartyNotFound
		}

		err = db.AddMovieToParties(ctx, distinct, idMovie, idWatcher)
		if errors.Is(err, store.ErrNoRecord) {
			return ErrMovieDoesNotExist
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("failed to add movie to parties: %w", err)
	}
	return nil
}

// RequireMember returns ErrPartyNotFound unless the watcher is a member of the party. Being invited is not enough.
func (s PartyService) RequireMember(ctx context.Context, idWatcher, idParty int) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyService.RequireMember")
	defer span.End()

	isMember, err := s.db.IsPartyMember(ctx, idWatcher, idParty)
	if err != nil {
		return fmt.Errorf("failed to check membership of watcher %d in party %d: %w", idWatcher, idParty, err)
	}
	if !isMember {
		return ErrPartyNotFound
	}
	return nil
}

// RequireOwner returns ErrNotPartyOwner for members who do not own the party, and ErrPartyNotFound for anyone else.
func (s PartyService) RequireOwner(ctx context.Context, idWatcher, idParty int) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyService.RequireOwner")
	defer span.End()

	err := s.RequireMember(ctx, idWatcher, idParty)
	if err != nil {
		return err
	}

	idOwner, _, err := s.db.GetPartyOwnerAndName(ctx, idParty)
	if err != nil {
		return fmt.Errorf("failed to get owner of party %d for watcher %d: %w", idParty, idWatcher, err)
	}
	if idOwner != idWatcher {
		return ErrNotPartyOwner
	}
	return nil
}

func (s PartyService) GetPartyWithMovies(ctx context.Context, logger *slog.Logger, id int) (Party, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "PartyService.GetPartyWithMovies")
	defer span.End()

	var party Party
	err := s.db.GetPartyByIDWithStats(ctx, id, func(id int, name string, ownerID int, memberCount, movieCount, watchedCount int) {
		party = s.NewParty(ctx, id, name, movieCount, memberCount, ownerID)
		party.WatchedCount = watchedCount
	})
	if err != nil {
		return Party{}, fmt.Errorf("failed to get party by id: %w", err)
	}

	err = party.GetPartyMembers(ctx)
	if err != nil {
		return Party{}, fmt.Errorf("failed to get party members: %w", err)
	}

	moviesByStatus, err := party.GetMoviesByStatus(ctx)
	if err != nil {
		return Party{}, fmt.Errorf("failed to get movies for party: %w", err)
	}

	party.MoviesByStatus = moviesByStatus

	// The party page is still useful without its activity.
	err = party.loadRecentActivity(ctx)
	if err != nil {
		logger.ErrorContext(ctx, "failed to get recent activity for party", slog.Any("error", err))
	}

	return party, nil
}

// AcceptInvite uses up the watcher's invitation to the party and makes them a member. It reports false when they
// already were one, and returns ErrInvitationNotFound when they are neither invited nor a member.
func (p Party) AcceptInvite(ctx context.Context, logger *slog.Logger, watcherID int) (bool, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "Party.AcceptInvite")
	defer span.End()

	joined := false
	err := p.db.RunInTransaction(ctx, func(ctx context.Context, db store.PartyRepository) error {
		invited, err := db.DeleteInvite(ctx, watcherID, p.ID)
		if err != nil {
			return fmt.Errorf("failed to delete invite: %w", err)
		}

		if !invited {
			// The delete waits for a concurrent accept to finish, so its membership is visible by now.
			isMember, err := db.IsPartyMember(ctx, watcherID, p.ID)
			if err != nil {
				return err
			}
			if !isMember {
				return ErrInvitationNotFound
			}
			return nil
		}

		err = db.CreatePartyMember(ctx, watcherID, p.ID)
		if errors.Is(err, store.ErrMemberPartyCombinationNotUnique) {
			// Still commit, to remove the leftover invitation.
			logger.DebugContext(ctx, "watcher already in party", slog.Any("watcher_id", watcherID), slog.Any("party_id", p.ID))
			return nil
		}
		if err != nil {
			return err
		}

		joined = true
		return nil
	})
	if err != nil {
		return false, err
	}

	return joined, nil
}

// DeclineInvite removes the watcher's invitation to the party. It reports false when there was none, for example
// because it was already declined.
func (p Party) DeclineInvite(ctx context.Context, watcherID int) (bool, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "Party.DeclineInvite")
	defer span.End()

	declined, err := p.db.DeleteInvite(ctx, watcherID, p.ID)
	if err != nil {
		return false, fmt.Errorf("failed to delete invite: %w", err)
	}

	return declined, nil
}

// isWebURL reports whether the URL is an absolute http or https URL.
func isWebURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func (p Party) GetMoviesByStatus(ctx context.Context) (MoviesByStatus, error) {
	ctx, span, _ := metrics.SpanFromContext(ctx, "Party.GetMoviesByStatus")
	defer span.End()

	moviesByStatus := MoviesByStatus{
		WatchedMovies:   make([]PartyMovie, 0, 10),
		UnwatchedMovies: make([]PartyMovie, 0, 10),
		SelectedMovie:   nil,
	}
	err := p.db.GetMoviesForParty(ctx, p.ID, 0, func(status store.WatchStatusEnum, movieJSON []byte) error {
		switch status {
		case store.WatchStatusUnwatched:
			err := json.Unmarshal(movieJSON, &moviesByStatus.UnwatchedMovies)
			if err != nil {
				return fmt.Errorf("failed to unmarshal unwatchedMovies: %w", err)
			}
		case store.WatchStatusSelected:
			// this will always be 1 movie, but we have an array from the agg so we'll just always take the first one
			selectedMovies := []*PartyMovie{}
			err := json.Unmarshal(movieJSON, &selectedMovies)
			if err != nil {
				return fmt.Errorf("failed to unmarshal selectedMovie: %w", err)
			}
			if len(selectedMovies) > 0 {
				moviesByStatus.SelectedMovie = selectedMovies[0]
				if !isWebURL(selectedMovies[0].TrailerURL) {
					moviesByStatus.SelectedMovie.TrailerURL = ""
				}
			}
		case store.WatchStatusWatched:
			err := json.Unmarshal(movieJSON, &moviesByStatus.WatchedMovies)
			if err != nil {
				return fmt.Errorf("failed to unmarshal watchedMovies: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return MoviesByStatus{}, err
	}

	return moviesByStatus, nil
}

func (p *Party) GetPartyMembers(ctx context.Context) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "Party.GetPartyMembers")
	defer span.End()

	err := p.db.GetPartyMembers(ctx, p.ID, func(firstName, lastName string, id int, joinedAt time.Time, idWatcher int) {
		p.Members = append(p.Members, PartyMember{
			FirstName: firstName,
			LastName:  lastName,
			ID:        id,
			JoinedOn:  joinedAt,
			IDWatcher: idWatcher,
		})
	})
	if err != nil {
		return err
	}
	return nil
}

func (p *Party) loadRecentActivity(ctx context.Context) error {
	ctx, span, _ := metrics.SpanFromContext(ctx, "Party.loadRecentActivity")
	defer span.End()

	return p.db.GetRecentActivity(ctx, p.ID, recentActivityLimit, func(kind store.ActivityKind, occurredAt time.Time, firstName, lastName string, idMovie int, title string) {
		p.RecentActivity = append(p.RecentActivity, PartyActivity{
			Kind:       kind,
			OccurredAt: occurredAt,
			Actor:      FullName{FirstName: firstName, LastName: lastName},
			MovieID:    idMovie,
			MovieTitle: title,
		})
	})
}
