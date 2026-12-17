//go:build !windows

package main

func showError(title, msg string) {}

func hideOwnConsole() bool { return false }
