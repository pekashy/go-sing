//go:build !windows

package singleinstance

func OlderRunning() (string, bool) { return "", false }

func Tell(string) {}
