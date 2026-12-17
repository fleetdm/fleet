//go:build !darwin || !cgo

package entratoken

import (
	"context"
	"time"
)

// TokenTimeout bounds the user-session command.
const TokenTimeout = 30 * time.Second

func getPlatformIDToken(ctx context.Context, r Request) (string, error) {
	return getIDToken(ctx, r, authorize)
}
