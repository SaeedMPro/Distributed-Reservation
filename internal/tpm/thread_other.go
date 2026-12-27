//go:build !linux

package tpm

func threadID() int { return 0 }
