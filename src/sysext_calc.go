package main

import (
	"io/fs"
	"path/filepath"
)

func sxHardwareIf(flags uint8, ifType uint32) bool {
	switch ifType {
	case 24, 131, 53, 150:
		return false
	}
	return flags&1 != 0 && flags&2 == 0
}

func sxRecycleLimit(volTotal uint64) int64 { return int64(volTotal / 20) }

func sxTreeExceeds(path string, limit int64) bool {
	var sum int64
	over := false
	filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, e := d.Info(); e == nil {
			if sum += fi.Size(); sum > limit {
				over = true
				return fs.SkipAll
			}
		}
		return nil
	})
	return over
}

func sxEffLimit(volTotal uint64, maxMB uint32, have bool) int64 {
	lim := sxRecycleLimit(volTotal)
	if have && maxMB > 0 {
		lim = min(lim, int64(maxMB)<<20)
	}
	return lim
}
