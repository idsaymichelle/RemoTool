//go:build !windows

package main

func invCollect() invData { return invData{} }

func evlFetch(days int) ([]evEntry, error) { return nil, errSyWin }
func evlMessage(e evEntry) string          { return "" }
