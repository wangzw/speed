package db

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

const maxChannelBytes = 63

// Notifications is a listening connection a caller holds outside the pool and
// closes in its stop or close stage. A lost connection is reopened by its
// caller, which assumes the notifications in between are lost. Wait and Close
// are not safe for concurrent use.
type Notifications interface {
	// Wait blocks until the next notification arrives on the listened channel,
	// returning its payload. It returns ctx.Err() when ctx ends without a
	// notification; any other error means the connection is lost.
	Wait(ctx context.Context) (payload string, err error)
	// Close ends the listening and closes the connection. It is reentrant:
	// closing an already closed Notifications reports no error.
	Close(ctx context.Context) error
}

// Listen opens a connection outside database's pool on channel, for receiving
// PostgreSQL notifications delivered when a transaction commits. channel is 1
// to 63 bytes of [a-z0-9_] starting with a letter or underscore; any other
// channel is refused with a plain error before any connection. database must
// be an instance this package's New built from a Spec that sets Listen;
// otherwise the error wraps errors.ErrUnsupported. A connection or LISTEN
// failure wraps ErrConnectFailed and never echoes the locator. ctx bounds
// opening the connection and issuing LISTEN only; the caller owns and closes
// the returned connection.
func Listen(ctx context.Context, database Database, channel string) (Notifications, error) {
	if !validChannel(channel) {
		return nil, fmt.Errorf("db: Listen was handed channel %q, and a channel name is 1 to 63 bytes "+
			"of lowercase ASCII letters, digits and underscores, starting with a letter or an underscore",
			channel)
	}
	product, ok := listeningProduct(database)
	if !ok || product.spec.Listen == nil {
		return nil, fmt.Errorf("%w: Listen needs a database this package's New built from an engine that "+
			"opens a listening connection outside the pool, and the delivered instance has none to open",
			errors.ErrUnsupported)
	}
	notifications, err := product.spec.Listen(ctx, strings.TrimSpace(product.cfg.DSN), channel)
	if err != nil {
		return nil, err
	}
	if notifications == nil {
		return nil, fmt.Errorf("%w: the %s listening connection was handed back empty",
			ErrConnectFailed, product.spec.Dialect)
	}
	return notifications, nil
}

func listeningProduct(delivered Database) (*database, bool) {
	product, ok := delivered.(*database)
	if !ok || product == nil {
		return nil, false
	}
	return product, true
}

func validChannel(channel string) bool {
	if len(channel) == 0 || len(channel) > maxChannelBytes {
		return false
	}
	for i := 0; i < len(channel); i++ {
		c := channel[i]
		switch {
		case c >= 'a' && c <= 'z', c == '_':
		case i > 0 && c >= '0' && c <= '9':
		default:
			return false
		}
	}
	return true
}
