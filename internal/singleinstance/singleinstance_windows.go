// Package singleinstance lets one go-sing run in a user's session, and lets a
// second start call the first one's window up.
package singleinstance

import (
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// asfwAny is ASFW_ANY: any process may take the foreground.
const asfwAny = ^uintptr(0)

var (
	lockName = `Local\go-sing-running`
	callName = `Local\go-sing-show-window`

	procAllowSetForegroundWindow = windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow")
)

type Lock struct {
	event    windows.Handle
	calls    chan struct{}
	released atomic.Bool
	// deaf is closed when nothing listens for calls any more.
	deaf chan struct{}
	// free tells the thread that owns the mutex to give it up, and freed is closed when it has.
	free, freed chan struct{}
}

var errHeld = errors.New("another go-sing holds the lock")

// Acquire reports whether this is the only go-sing; a later one has called the first one's window up before it returns, and gets no lock.
func Acquire() (first bool, lock *Lock, err error) {
	attributes, err := sharedWithTheSession()
	if err != nil {
		return false, nil, err
	}
	name, _ := windows.UTF16PtrFromString(lockName)
	call, _ := windows.UTF16PtrFromString(callName)

	lock = &Lock{calls: make(chan struct{}, 1), deaf: make(chan struct{}), free: make(chan struct{}), freed: make(chan struct{})}
	taken := make(chan error, 1)
	go lock.own(name, attributes, taken)
	switch err := <-taken; err {
	case nil:
	case errHeld:
		callFirst(call)
		return false, nil, nil
	default:
		return false, nil, err
	}

	lock.event, err = windows.CreateEvent(attributes, 0, 0, call)
	if err != nil && err != windows.ERROR_ALREADY_EXISTS {
		close(lock.deaf)
		return true, lock, fmt.Errorf("CreateEvent: %w", err)
	}
	go lock.listen()
	return true, lock, nil
}

// own holds the mutex on a thread of its own: Windows frees a mutex when the thread that took it ends, also in a go-sing that hangs while it exits and so keeps its handles.
func (l *Lock) own(name *uint16, attributes *windows.SecurityAttributes, taken chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	mutex, err := windows.CreateMutex(attributes, false, name)
	switch err {
	case nil, windows.ERROR_ALREADY_EXISTS:
	case windows.ERROR_ACCESS_DENIED:
		taken <- errHeld
		return
	default:
		taken <- fmt.Errorf("CreateMutex: %w", err)
		return
	}
	switch state, err := windows.WaitForSingleObject(mutex, 0); state {
	case windows.WAIT_OBJECT_0, windows.WAIT_ABANDONED:
	case uint32(windows.WAIT_TIMEOUT):
		windows.CloseHandle(mutex)
		taken <- errHeld
		return
	default:
		windows.CloseHandle(mutex)
		taken <- fmt.Errorf("WaitForSingleObject: %w", err)
		return
	}
	taken <- nil

	<-l.free
	windows.ReleaseMutex(mutex)
	windows.CloseHandle(mutex)
	close(l.freed)
}

func (l *Lock) listen() {
	defer close(l.deaf)
	for {
		state, err := windows.WaitForSingleObject(l.event, windows.INFINITE)
		if err != nil || state != windows.WAIT_OBJECT_0 || l.released.Load() {
			windows.CloseHandle(l.event)
			return
		}
		select {
		case l.calls <- struct{}{}:
		default:
		}
	}
}

// Calls receives a value whenever another go-sing is started.
func (l *Lock) Calls() <-chan struct{} {
	if l == nil {
		return nil
	}
	return l.calls
}

// Release lets the next go-sing start while this one is still on its way out.
func (l *Lock) Release() {
	if l == nil || !l.released.CompareAndSwap(false, true) {
		return
	}
	// The event goes first, and by its listener's hand: the next go-sing must not come to share it.
	windows.SetEvent(l.event)
	select {
	case <-l.deaf:
	case <-time.After(time.Second):
	}
	close(l.free)
	select {
	case <-l.freed:
	case <-time.After(time.Second):
	}
}

// sharedWithTheSession lets a go-sing without administrator rights reach the
// objects of one that has them, which the default protection would not.
func sharedWithTheSession() (*windows.SecurityAttributes, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	// Full access for the user, the system and administrators; anybody in the session may wait and signal.
	descriptor, err := windows.SecurityDescriptorFromString(
		"D:(A;;GA;;;" + user.User.Sid.String() + ")(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x100002;;;IU)")
	if err != nil {
		return nil, err
	}
	attributes := &windows.SecurityAttributes{SecurityDescriptor: descriptor}
	attributes.Length = uint32(unsafe.Sizeof(*attributes))
	return attributes, nil
}

func callFirst(call *uint16) {
	// The first go-sing may be between taking the lock and making the event.
	for attempt := 0; attempt < 20; attempt++ {
		event, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, call)
		if err == nil {
			// Only the program the user has just started may hand the foreground on.
			procAllowSetForegroundWindow.Call(asfwAny)
			windows.SetEvent(event)
			windows.CloseHandle(event)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}
