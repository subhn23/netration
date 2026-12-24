//go:build !linux

package logs

import "syscall"

func childAttr() *syscall.SysProcAttr { return nil }
