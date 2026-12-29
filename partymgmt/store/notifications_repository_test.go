package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jm96441n/movieswithfriends/partymgmt/store"
	"github.com/jm96441n/movieswithfriends/testhelpers"
)

func TestNotificationsRepository(t *testing.T) {
	ctx := context.Background()

	t.Parallel()
	schemaName := fmt.Sprintf("%s_notifications_schema", baseSchemaName)
	connPool := testhelpers.SetupConnPool(ctx, t, schemaName)
	repo := store.NewNotificationsRepository(connPool)
	idProfile := seedProfile(ctx, t, connPool)

	t.Run("create and get recent notifications", func(t *testing.T) {
		err := repo.CreateNotification(ctx, idProfile, "alice accepted your invitation to movie-night")
		testhelpers.Ok(t, err, "failed to create notification")

		err = repo.CreateNotification(ctx, idProfile, "bob declined your invitation to movie-night")
		testhelpers.Ok(t, err, "failed to create notification")

		var got []string
		err = repo.GetRecentNotifications(ctx, idProfile, 10, func(message string, createdAt time.Time) {
			got = append(got, message)
		})
		testhelpers.Ok(t, err, "failed to get notifications")

		testhelpers.Assert(t, len(got) == 2, "expected 2 notifications, got %d", len(got))
		// newest first
		testhelpers.Assert(t, got[0] == "bob declined your invitation to movie-night", "unexpected first notification: %s", got[0])
		testhelpers.Assert(t, got[1] == "alice accepted your invitation to movie-night", "unexpected second notification: %s", got[1])
	})

	t.Run("unread count and mark all read", func(t *testing.T) {
		count, err := repo.GetUnreadCount(ctx, idProfile)
		testhelpers.Ok(t, err, "failed to get unread count")
		testhelpers.Assert(t, count == 2, "expected 2 unread, got %d", count)

		err = repo.MarkAllRead(ctx, idProfile)
		testhelpers.Ok(t, err, "failed to mark all read")

		count, err = repo.GetUnreadCount(ctx, idProfile)
		testhelpers.Ok(t, err, "failed to get unread count after mark read")
		testhelpers.Assert(t, count == 0, "expected 0 unread, got %d", count)
	})

	t.Run("get recent respects limit", func(t *testing.T) {
		var got []string
		err := repo.GetRecentNotifications(ctx, idProfile, 1, func(message string, createdAt time.Time) {
			got = append(got, message)
		})
		testhelpers.Ok(t, err, "failed to get notifications")
		testhelpers.Assert(t, len(got) == 1, "expected 1 notification, got %d", len(got))
	})
}

func TestNotificationsRepository_MarkAllReadInAnotherTimeZone(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	config := testhelpers.SetupConnPool(ctx, t, baseSchemaName+"_notifications_time_zone").Config()
	config.ConnConfig.RuntimeParams["timezone"] = "America/New_York"
	connPool, err := pgxpool.NewWithConfig(ctx, config)
	testhelpers.Ok(t, err, "failed to create a pool in another time zone")
	t.Cleanup(connPool.Close)

	repo := store.NewNotificationsRepository(connPool)
	idProfile := seedProfile(ctx, t, connPool)
	err = repo.CreateNotification(ctx, idProfile, "alice accepted your invitation to movie-night")
	testhelpers.Ok(t, err, "failed to create notification")
	err = repo.MarkAllRead(ctx, idProfile)
	testhelpers.Ok(t, err, "failed to mark all read")

	var createdAt, readAt time.Time
	err = connPool.QueryRow(ctx, "select created_at, read_at from notifications where id_profile = $1", idProfile).Scan(&createdAt, &readAt)
	testhelpers.Ok(t, err, "failed to get notification")
	testhelpers.Assert(t, time.Since(createdAt).Abs() < time.Minute, "expected created_at to be now, got %s", createdAt)
	testhelpers.Assert(t, time.Since(readAt).Abs() < time.Minute, "expected read_at to be now, got %s", readAt)
}
