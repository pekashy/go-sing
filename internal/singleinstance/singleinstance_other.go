//go:build !windows

package singleinstance

// Lock does nothing where go-sing is only built, not used.
type Lock struct{}

func Acquire() (first bool, lock *Lock, err error) { return true, nil, nil }

func (l *Lock) Calls() <-chan struct{} { return nil }

func (l *Lock) Release() {}
