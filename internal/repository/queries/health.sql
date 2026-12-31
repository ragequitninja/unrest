-- name: ListAttention :many
SELECT * FROM attention;

-- name: DeleteAttention :exec
DELETE FROM attention;

-- name: AddAttention :exec
INSERT INTO attention (id, since) VALUES (?, ?);

-- name: ListNotifications :many
SELECT * FROM notifications;

-- name: DeleteNotifications :exec
DELETE FROM notifications;

-- name: AddNotification :exec
INSERT INTO notifications (key, said) VALUES (?, ?);
