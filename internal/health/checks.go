package health

import (
	"context"
	"fmt"

	"firebase.google.com/go/v4/auth"
	"github.com/jmoiron/sqlx"
	"github.com/redis/go-redis/v9"
)

// Database reads from a real table, so it also fails when the database answers
// but is not ours: never migrated, or not readable by this user.
func Database(db *sqlx.DB) Check {
	return func(ctx context.Context) error {
		var found bool
		if err := db.GetContext(ctx, &found, `SELECT EXISTS (SELECT 1 FROM tracks)`); err != nil {
			return fmt.Errorf("read tracks: %w", err)
		}
		return nil
	}
}

// probeUID belongs to nobody: Firebase makes its own ids, and none look like this.
const probeUID = "perseus-health-check"

// Auth looks up a user who does not exist. Being told so by Firebase proves the
// project id, the service account and the connection all work. With
// FIREBASE_AUTH_EMULATOR_HOST set, the client asks the emulator instead.
func Auth(client *auth.Client) Check {
	return func(ctx context.Context) error {
		if _, err := client.GetUser(ctx, probeUID); err != nil && !auth.IsUserNotFound(err) {
			return fmt.Errorf("look up user: %w", err)
		}
		return nil
	}
}

// Redis pings the rate limiter's store. It counts towards health because the
// limiter fails every request it cannot count.
func Redis(client *redis.Client) Check {
	return func(ctx context.Context) error {
		if err := client.Ping(ctx).Err(); err != nil {
			return fmt.Errorf("ping: %w", err)
		}
		return nil
	}
}
