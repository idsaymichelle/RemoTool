//go:build !windows

package main

import (
	"errors"
	"os/exec"
)

const tssNL = "\n"

var tssKindList = []string{"sh", "py"}

func tssSpawn(kind string) (args, env []string, init string, err error) {
	switch kind {
	case "sh":
		return []string{"/bin/sh"}, nil, "", nil
	case "py":
		exe, e := exec.LookPath("python3")
		if e != nil {
			if exe, e = exec.LookPath("python"); e != nil {
				return nil, nil, "", errors.New("Python not found on the system")
			}
		}
		return []string{exe, "-i", "-u", "-q", "-c", tssPyInit}, tssPyEnv, "", nil
	}
	return nil, nil, "", errors.New("unknown session type")
}
