package http

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/jm96441n/movieswithfriends/metrics"
)

const recentNotificationsLimit = 10

type notificationItem struct {
	Message   string
	CreatedAt string
}

type NotificationsListTemplateData struct {
	Notifications []notificationItem
}

// GetNotificationsHandler returns the notification dropdown contents and marks
// all notifications as read (auto-read on view).
func (h *Handlers) GetNotificationsHandler(w http.ResponseWriter, r *http.Request) {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "GetNotificationsHandler")
	defer span.End()
	logger := h.logger.With("handler", "NotificationsHandler")

	watcher, err := h.getWatcherFromSession(ctx, r)
	if err != nil {
		h.handleFailedToGetWatcherFromSession(ctx, logger, w, r, err)
		return
	}

	notifications, err := h.notificationsService.GetRecentNotifications(ctx, watcher.ID, recentNotificationsLimit)
	if err != nil {
		logger.ErrorContext(ctx, "failed to get notifications", slog.Any("error", err))
		h.renderer.ServerError(w, r, err)
		return
	}

	err = h.notificationsService.MarkAllRead(ctx, watcher.ID)
	if err != nil {
		logger.ErrorContext(ctx, "failed to mark notifications read", slog.Any("error", err))
		h.renderer.ServerError(w, r, err)
		return
	}

	templateData := NotificationsListTemplateData{
		Notifications: make([]notificationItem, 0, len(notifications)),
	}
	for _, n := range notifications {
		templateData.Notifications = append(templateData.Notifications, notificationItem{
			Message:   n.Message,
			CreatedAt: n.CreatedAt.Format("Jan 2, 2006 3:04 PM"),
		})
	}

	h.renderer.RenderPartial(w, r, http.StatusOK, "partials/notifications_list.gohtml", templateData)
}

// GetUnreadNotificationCountHandler returns the notification badge with the
// unread count, or an empty badge when there are no unread notifications.
func (h *Handlers) GetUnreadNotificationCountHandler(w http.ResponseWriter, r *http.Request) {
	ctx, span, _ := metrics.SpanFromContext(r.Context(), "GetUnreadNotificationCountHandler")
	defer span.End()
	logger := h.logger.With("handler", "NotificationsHandler")

	watcher, err := h.getWatcherFromSession(ctx, r)
	if err != nil {
		h.handleFailedToGetWatcherFromSession(ctx, logger, w, r, err)
		return
	}

	count, err := h.notificationsService.GetUnreadCount(ctx, watcher.ID)
	if err != nil {
		logger.ErrorContext(ctx, "failed to get unread notification count", slog.Any("error", err))
		h.renderer.ServerError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "text/html")
	if count == 0 {
		fmt.Fprint(w, `<span id="notification-badge"></span>`)
		return
	}
	fmt.Fprintf(w, `<span id="notification-badge" class="position-absolute top-0 start-100 translate-middle badge rounded-pill bg-danger">%d</span>`, count)
}
