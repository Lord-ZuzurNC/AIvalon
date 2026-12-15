//go:build !linux && !windows

package main

func interactiveInput() bool { return false }
