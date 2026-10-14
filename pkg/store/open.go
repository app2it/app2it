package store

import (
	"context"
	"fmt"
)

// Open returns the Store selected by driver: "memory" or "postgres".
func Open(ctx context.Context, driver, databaseURL string) (Store, error) {
	switch driver {
	case "memory":
		return NewMemStore(), nil
	case "postgres":
		return NewPostgres(ctx, databaseURL)
	default:
		return nil, fmt.Errorf("unknown store driver %q", driver)
	}
}
