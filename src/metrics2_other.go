//go:build !windows

package main

import "syscall"

func extMetrics(dst []Metric) []Metric { return dst }

func fsDrives() []fsDrive {
	if d, ok := fsDriveOf("/"); ok {
		return []fsDrive{d}
	}
	return nil
}

func fsDriveOf(path string) (fsDrive, bool) {
	var s syscall.Statfs_t
	if syscall.Statfs("/", &s) != nil {
		return fsDrive{}, false
	}
	return fsDrive{Root: "/", Free: uint64(s.Bavail) * uint64(s.Bsize), Total: uint64(s.Blocks) * uint64(s.Bsize)}, true
}
