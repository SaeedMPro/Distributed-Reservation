package tpm

import "syscall"

// threadID returns the kernel id of the calling OS thread.
func threadID() int { return syscall.Gettid() }
