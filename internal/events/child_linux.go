package events

import "syscall"

// childAttr makes the child exit if the agent is killed.
func childAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM} }
