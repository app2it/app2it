//go:build !unix

package builder

import "os/exec"

// killProcessGroupOnCancel falls back to killing only the direct child.
func killProcessGroupOnCancel(*exec.Cmd) {}
