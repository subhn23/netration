//go:build !linux

package dhcp

import "syscall"

func childAttr() *syscall.SysProcAttr { return nil }
