//go:build !windows

package main

import (
	"context"
	"errors"
)

func wuRunOS(ctx context.Context, script string, env map[string]string, onLine func(string)) error {
	return errors.New("Windows only")
}
