//go:build !windows

package main

import (
	"context"
	"io"
	"time"
)

func waStream(ctx context.Context, w io.Writer, pcSound, mic bool, micID string) error {
	m := waMixer{start: time.Now()}
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		if _, err := w.Write(m.mix(time.Now(), nil, nil)); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

func waMics() ([]waDev, string, error) { return nil, "", nil }
