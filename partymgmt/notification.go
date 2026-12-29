package partymgmt

import (
	"context"
	"log/slog"
	"time"

	"github.com/jm96441n/movieswithfriends/partymgmt/store"
)

type NotificationsService struct {
	db store.NotificationsRepository
}

func NewNotificationsService(db store.NotificationsRepository) NotificationsService {
	return NotificationsService{db: db}
}

type Notification struct {
	Message   string
	CreatedAt time.Time
}

// LogValue implements slog.LogValuer so that logging the notification never exposes the names in its message.
func (n Notification) LogValue() slog.Value {
	return slog.GroupValue(slog.Time("createdAt", n.CreatedAt))
}

func (n NotificationsService) CreateNotification(ctx context.Context, idProfile int, message string) error {
	return n.db.CreateNotification(ctx, idProfile, message)
}

func (n NotificationsService) GetRecentNotifications(ctx context.Context, idProfile, limit int) ([]Notification, error) {
	var notifications []Notification
	err := n.db.GetRecentNotifications(ctx, idProfile, limit, func(message string, createdAt time.Time) {
		notifications = append(notifications, Notification{
			Message:   message,
			CreatedAt: createdAt,
		})
	})
	if err != nil {
		return nil, err
	}

	return notifications, nil
}

func (n NotificationsService) GetUnreadCount(ctx context.Context, idProfile int) (int, error) {
	return n.db.GetUnreadCount(ctx, idProfile)
}

func (n NotificationsService) MarkAllRead(ctx context.Context, idProfile int) error {
	return n.db.MarkAllRead(ctx, idProfile)
}
