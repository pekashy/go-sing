package singleinstance

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Go never ends the program's first thread, and one test needs a thread that ends: with this, no test runs on the first.
func init() { runtime.LockOSThread() }

// ownNames keeps the test away from a go-sing that runs on this PC.
func ownNames(t *testing.T) {
	lockName = fmt.Sprintf(`Local\go-sing-test-running-%d-%s`, os.Getpid(), t.Name())
	callName = fmt.Sprintf(`Local\go-sing-test-show-window-%d-%s`, os.Getpid(), t.Name())
}

func TestOnlyOneHoldsTheLock(t *testing.T) {
	ownNames(t)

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

// A go-sing that hangs while it exits has lost its threads and kept its handles; this process plays it with one thread.
func TestLockOfAGoSingThatHangsInItsExitIsTakenOver(t *testing.T) {
	ownNames(t)
	attributes, err := sharedWithTheSession()
	if err != nil {
		t.Fatal(err)
	}
	name, _ := windows.UTF16PtrFromString(lockName)
	taken := make(chan error, 1)
	go func() {
		// The thread ends with this goroutine, because the goroutine never unlocks it.
		runtime.LockOSThread()
		mutex, err := windows.CreateMutex(attributes, false, name)
		if err == nil {
			_, err = windows.WaitForSingleObject(mutex, 0)
		}
		taken <- err
	}()
	if err := <-taken; err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(20 * time.Second)
	for {
		first, lock, err := Acquire()
		if err != nil {
			t.Fatal(err)
		}
		if first {
			lock.Release()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the lock of a thread that has ended still keeps the next go-sing out")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
