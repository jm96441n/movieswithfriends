package http

import "github.com/jm96441n/movieswithfriends/web"

// RegisterRoutes registers all party management routes.
// This includes movies, parties, party movies, invitations, and party members.
// Routes that take a party ID must check access to it with membersOnly or ownerOnly, unless they are for invited people.
func (h *Handlers) RegisterRoutes() []web.Route {
	return []web.Route{
		// Movie routes
		{
			Path:               "GET /movies",
			Handler:            h.MoviesIndexHandler,
			AuthenticatedRoute: false,
		},
		{
			Path:               "GET /movies/{id}",
			Handler:            h.MoviesShowHandler,
			AuthenticatedRoute: false,
		},
		{
			Path:               "POST /movies/create",
			Handler:            h.MoviesCreateHandler,
			AuthenticatedRoute: false,
		},
		{
			Path:               "GET /movies/{id}/modal",
			Handler:            h.GetAddMovieToPartyModal,
			AuthenticatedRoute: true,
		},
		// Party routes
		{
			Path:               "GET /parties/",
			Handler:            h.PartiesIndexHandler,
			AuthenticatedRoute: true,
		},
		{
			Path:               "GET /parties/new",
			Handler:            h.NewPartyHandler,
			AuthenticatedRoute: true,
		},
		{
			Path:               "GET /parties/{id}",
			Handler:            h.membersOnly(partyIDFromPath("id"), h.showParty),
			AuthenticatedRoute: true,
		},
		{
			Path:               "POST /parties/{party_id}/movies/{id}",
			Handler:            h.membersOnly(partyIDFromPath("party_id"), h.markMovieAsWatched),
			AuthenticatedRoute: true,
		},
		{
			Path:               "POST /parties/{party_id}/movies",
			Handler:            h.membersOnly(partyIDFromPath("party_id"), h.selectMovieForParty),
			AuthenticatedRoute: true,
		},
		{
			Path:               "POST /parties",
			Handler:            h.CreatePartyHandler,
			AuthenticatedRoute: true,
		},
		{
			Path:               "GET /parties/{id}/edit",
			Handler:            h.ownerOnly(partyIDFromPath("id"), h.editParty),
			AuthenticatedRoute: true,
		},
		{
			Path:               "POST /parties/{id}/edit",
			Handler:            h.ownerOnly(partyIDFromPath("id"), h.updateParty),
			AuthenticatedRoute: true,
		},
		// Party movie routes
		{
			Path:               "POST /party_movies",
			Handler:            h.membersOnly(partyIDsFromForm("party_ids[]"), h.addMovieToParties),
			AuthenticatedRoute: true,
		},
		// Invitation routes
		{
			Path:               "POST /invitations",
			Handler:            h.ownerOnly(partyIDFromForm("partyID"), h.createInvite),
			AuthenticatedRoute: true,
		},
		{
			Path:               "DELETE /invitations",
			Handler:            h.DeclineInviteHandler,
			AuthenticatedRoute: true,
		},
		{
			Path:               "POST /parties/{id}/invitations/{invitation_id}/revoke",
			Handler:            h.ownerOnly(partyIDFromPath("id"), h.revokeInvite),
			AuthenticatedRoute: true,
		},
		// Invite link routes
		{
			Path:               "POST /parties/{id}/invite_link",
			Handler:            h.ownerOnly(partyIDFromPath("id"), h.createInviteLink),
			AuthenticatedRoute: true,
		},
		{
			Path:               "POST /parties/{id}/invite_link/reset",
			Handler:            h.ownerOnly(partyIDFromPath("id"), h.resetInviteLink),
			AuthenticatedRoute: true,
		},
		// These handle logged out people themselves, to bring them back to the link after logging in.
		{
			Path:               "GET /join",
			Handler:            keepInviteLinkPrivate(h.ShowInviteLinkHandler),
			AuthenticatedRoute: false,
		},
		{
			Path:               "POST /join",
			Handler:            keepInviteLinkPrivate(h.JoinByInviteLinkHandler),
			AuthenticatedRoute: false,
		},
		// Notification routes
		{
			Path:               "GET /notifications",
			Handler:            h.GetNotificationsHandler,
			AuthenticatedRoute: true,
		},
		{
			Path:               "GET /notifications/count",
			Handler:            h.GetUnreadNotificationCountHandler,
			AuthenticatedRoute: true,
		},
		// Party member routes
		{
			Path:               "POST /party_members",
			Handler:            h.AcceptInviteHandler,
			AuthenticatedRoute: true,
		},
		{
			Path:               "POST /parties/{id}/members/{member_id}/remove",
			Handler:            h.ownerOnly(partyIDFromPath("id"), h.removeMember),
			AuthenticatedRoute: true,
		},
		{
			Path:               "POST /parties/{id}/leave",
			Handler:            h.membersOnly(partyIDFromPath("id"), h.leaveParty),
			AuthenticatedRoute: true,
		},
	}
}
