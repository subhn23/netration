package dhcp

import "syscall"

// childAttr makes dnsmasq exit if the agent is killed.
func childAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM} }
