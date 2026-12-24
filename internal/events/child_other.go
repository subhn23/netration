//go:build !linux

package events

import "syscall"

func childAttr() *syscall.SysProcAttr { return nil }
