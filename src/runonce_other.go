//go:build !windows

package main

import "os/exec"

func roStart(path, dir string) (wait func(), err error) {
	c := exec.Command(path)
	c.Dir, c.Env = dir, childEnv()
	if err := c.Start(); err != nil {
		return nil, err
	}
	return func() { c.Wait() }, nil
}
