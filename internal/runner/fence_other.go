//go:build !darwin && !linux

package runner

import (
	"errors"
	"runtime"
)

func fenceFault() error {
	return errors.New("it takes the sandbox-exec of macOS or the Landlock of Linux, and " + runtime.GOOS + " has neither")
}

func (*bounds) confine([]string) []string { panic("newCaller refuses agy here") }
