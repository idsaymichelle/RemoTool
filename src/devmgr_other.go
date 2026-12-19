//go:build !windows

package main

import "errors"

func dmEnumerate(includeHidden bool) []dmDev    { return nil }
func dmSetEnabled(id string, enable bool) error { return errors.New(dvOnlyWin) }
func dmRescan() error                           { return errors.New(dvOnlyWin) }
