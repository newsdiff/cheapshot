//go:build !unix

package process

import "os/exec"

func InOwnGroup(*exec.Cmd) {}
