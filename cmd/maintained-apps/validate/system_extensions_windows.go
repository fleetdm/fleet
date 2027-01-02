//go:build windows

package main

import (
	"context"
	"log/slog"
)

// Windows has no system extensions.
func checkSystemExtensions(context.Context, *slog.Logger, *AppCommander, []string) error {
	return nil
}
