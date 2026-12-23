package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/vislake/speed/pkg/db"
)

// listen opens the connection outside the pool that pkg/db's Listen hands to its
// caller.
func listen(ctx context.Context, dsn, channel string) (db.Notifications, error) {
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("%w: reading the %s listening connection's locator failed: %w",
			db.ErrConnectFailed, Dialect, err)
	}
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("%w: opening a %s listening connection failed: %w",
			db.ErrConnectFailed, Dialect, err)
	}
	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{channel}.Sanitize()); err != nil {
		_ = conn.Close(context.Background())
		return nil, fmt.Errorf("%w: listening on channel %q of the %s listening connection failed: %w",
			db.ErrConnectFailed, channel, Dialect, err)
	}
	return &notifications{conn: conn}, nil
}

type notifications struct {
	conn   *pgx.Conn
	closed bool
}

var _ db.Notifications = (*notifications)(nil)

func (n *notifications) Wait(ctx context.Context) (string, error) {
	if n.closed {
		return "", errors.New("postgres: waiting on a closed listening connection")
	}
	notification, err := n.conn.WaitForNotification(ctx)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return "", err
	}
	return notification.Payload, nil
}

func (n *notifications) Close(ctx context.Context) error {
	if n.closed {
		return nil
	}
	n.closed = true
	if err := n.conn.Close(ctx); err != nil {
		return fmt.Errorf("postgres: closing the listening connection failed: %w", err)
	}
	return nil
}
