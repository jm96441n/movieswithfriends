package http

import (
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jm96441n/movieswithfriends/metrics"
)

const recentNotificationsLimit = 10

type notificationItem struct {
	Message   string
	CreatedAt time.Time
}

// LogValue implements slog.LogValuer so that logging the notification never exposes the names in its message.
func (n notificationItem) LogValue() slog.Value {
	return slog.GroupValue(slog.Time("createdAt", n.CreatedAt))
}

type NotificationsListTemplateData struct {
	Notifications []notificationItem
}

// LogValue implements slog.LogValuer so that logging the data never exposes the names in the messages.
func (d NotificationsListTemplateData) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("notifications", len(d.Notifications)))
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
		h.renderer.ServerError(w, r, fmt.Errorf("failed to get notifications of watcher %d: %w", watcher.ID, err))
		return
	}

	err = h.notificationsService.MarkAllRead(ctx, watcher.ID)
	if err != nil {
		h.renderer.ServerError(w, r, fmt.Errorf("failed to mark notifications of watcher %d read: %w", watcher.ID, err))
		return
	}

	templateData := NotificationsListTemplateData{
		Notifications: make([]notificationItem, 0, len(notifications)),
	}
	for _, n := range notifications {
		templateData.Notifications = append(templateData.Notifications, notificationItem{
			Message:   n.Message,
			CreatedAt: n.CreatedAt,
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
		h.renderer.ServerError(w, r, fmt.Errorf("failed to get unread notification count of watcher %d: %w", watcher.ID, err))
		return
	}

	w.Header().Set("Content-Type", "text/html")
	if count == 0 {
		fmt.Fprint(w, `<span id="notification-badge"></span>`)
		return
	}
	fmt.Fprintf(w, `<span id="notification-badge" class="position-absolute top-0 start-100 translate-middle badge rounded-pill bg-danger">%d</span>`, count)
}
