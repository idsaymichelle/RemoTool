//go:build !windows

package main

import (
	"errors"
	"time"
)

var errSyWin = errors.New("Windows only")

func syRegDwordOS(path, name string) (uint32, bool) { return 0, false }
func syRegStrOS(path, name string) (string, bool)   { return "", false }
func syRegKeyOS(path string) bool                   { return false }

func syWinTemp() string                             { return "" }
func syRecycleInfo() (items, size int64, ok bool)   { return 0, 0, false }
func syRecycleEmpty() error                         { return errSyWin }
func syRunPS(string, time.Duration) (string, error) { return "", errSyWin }
func syDefenderScan() (int, string, error)          { return 0, "", errSyWin }
func syDefenderUpdate() (int, string, error)        { return 0, "", errSyWin }
func syRegBinOS(path, name string) ([]byte, bool)   { return nil, false }
func syRegHasOS(path, name string) bool             { return false }
func syFetchEvents(days int) ([]syEvt, error)       { return nil, errSyWin }
