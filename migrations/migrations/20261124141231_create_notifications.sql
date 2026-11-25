-- +goose Up
-- +goose StatementBegin
CREATE TABLE notifications (
    id_notification INT GENERATED ALWAYS AS IDENTITY,
    id_profile INT NOT NULL,
    message TEXT NOT NULL,
    read_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT (clock_timestamp() AT TIME ZONE 'UTC'),
    PRIMARY KEY(id_notification),
    FOREIGN KEY (id_profile) REFERENCES profiles(id_profile)
);

CREATE INDEX idx_notifications_profile_unread ON notifications (id_profile) WHERE read_at IS NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS notifications;
-- +goose StatementEnd
