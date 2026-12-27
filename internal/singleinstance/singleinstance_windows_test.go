package singleinstance

import (
	"fmt"
	"os"
	"testing"
	"time"
)

func TestOnlyOneHoldsTheLock(t *testing.T) {
	// Names of the test's own, so that a go-sing that runs on this PC is left alone.
	lockName = fmt.Sprintf(`Local\go-sing-test-running-%d`, os.Getpid())
	callName = fmt.Sprintf(`Local\go-sing-test-show-window-%d`, os.Getpid())

	first, lock, err := Acquire()
	if err != nil || !first || lock == nil {
		t.Fatalf("the first Acquire: first=%v lock=%v err=%v", first, lock, err)
	}

	second, none, err := Acquire()
	if err != nil || second || none != nil {
		t.Fatalf("the second Acquire: first=%v lock=%v err=%v, want it to find the first", second, none, err)
	}
	select {
	case <-lock.Calls():
	case <-time.After(10 * time.Second):
		t.Error("the first one was not called when the second was started")
	}

	lock.Release()
	lock.Release()
	third, next, err := Acquire()
	if err != nil || !third {
		t.Fatalf("Acquire after Release: first=%v err=%v, want the lock to be free", third, err)
	}
	defer next.Release()

	fourth, _, err := Acquire()
	if err != nil || fourth {
		t.Errorf("Acquire while the third holds the lock: first=%v err=%v", fourth, err)
	}
	select {
	case <-next.Calls():
	case <-time.After(10 * time.Second):
		t.Error("the one that took the lock over was not called")
	}
}
