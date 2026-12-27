//go:build windows

package e2e

import (
	"fmt"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func isElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// runElevated starts a program with the "runas" verb, which is how Explorer's
// "Run as administrator" starts it.
func runElevated(exe, args, dir string) error {
	verb, _ := windows.UTF16PtrFromString("runas")
	exePtr, _ := windows.UTF16PtrFromString(exe)
	argsPtr, _ := windows.UTF16PtrFromString(args)
	dirPtr, _ := windows.UTF16PtrFromString(dir)
	return windows.ShellExecute(0, verb, exePtr, argsPtr, dirPtr, windows.SW_HIDE)
}

const uacPolicyKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`

// setConsentPrompt switches between Windows' default (ask before elevating) and
// the silent elevation the test VM normally runs with.
func setConsentPrompt(prompt bool) error {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, uacPolicyKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open UAC policy: %w", err)
	}
	defer key.Close()

	value := uint32(0)
	if prompt {
		value = 5
	}
	return key.SetDWordValue("ConsentPromptBehaviorAdmin", value)
}

func consentPromptEnabled() (bool, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, uacPolicyKey, registry.QUERY_VALUE)
	if err != nil {
		return false, fmt.Errorf("open UAC policy: %w", err)
	}
	defer key.Close()
	value, _, err := key.GetIntegerValue("ConsentPromptBehaviorAdmin")
	if err != nil {
		return false, err
	}
	return value != 0, nil
}
