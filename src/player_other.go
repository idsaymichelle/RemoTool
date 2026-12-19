//go:build !windows

package main

import "errors"

const plSupported = false

func plSpawn(path string, onLine func(string), onExit func()) (func(string) error, func(), error) {
	return nil, nil, errors.New(plNoWin)
}
