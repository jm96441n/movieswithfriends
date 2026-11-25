package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type NotificationsRepository struct {
	db *pgxpool.Pool
}

func NewNotificationsRepository(db *pgxpool.Pool) NotificationsRepository {
	return NotificationsRepository{db: db}
}

const createNotificationQuery = `
INSERT INTO notifications (id_profile, message) VALUES ($1, $2)
`

func (n NotificationsRepository) CreateNotification(ctx context.Context, idProfile int, message string) error {
	_, err := n.db.Exec(ctx, createNotificationQuery, idProfile, message)
	return err
}

type NotificationAssignFunc func(message string, createdAt time.Time)

const getRecentNotificationsQuery = `
  SELECT message, created_at
  FROM notifications
  WHERE id_profile = $1
  ORDER BY created_at DESC
  LIMIT $2`

func (n NotificationsRepository) GetRecentNotifications(ctx context.Context, idProfile, limit int, assignFn NotificationAssignFunc) error {
	rows, err := n.db.Query(ctx, getRecentNotificationsQuery, idProfile, limit)
	if err != nil {
		return err
	}

	defer rows.Close()
	for rows.Next() {
		var (
			message   string
			createdAt time.Time
		)
		err = rows.Scan(&message, &createdAt)
		if err != nil {
			return err
		}

		assignFn(message, createdAt)
	}

	return rows.Err()
}

const getUnreadNotificationCountQuery = `
  SELECT count(*)
  FROM notifications
  WHERE id_profile = $1 AND read_at IS NULL`

func (n NotificationsRepository) GetUnreadCount(ctx context.Context, idProfile int) (int, error) {
	var count int
	err := n.db.QueryRow(ctx, getUnreadNotificationCountQuery, idProfile).Scan(&count)
	return count, err
}

const markAllNotificationsReadQuery = `
  UPDATE notifications
  SET read_at = clock_timestamp() AT TIME ZONE 'UTC'
  WHERE id_profile = $1 AND read_at IS NULL`

func (n NotificationsRepository) MarkAllRead(ctx context.Context, idProfile int) error {
	_, err := n.db.Exec(ctx, markAllNotificationsReadQuery, idProfile)
	return err
}
