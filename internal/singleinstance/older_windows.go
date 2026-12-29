package singleinstance

import "golang.org/x/sys/windows"

// Tell shows the text in a box of its own, because it comes before go-sing has a window.
func Tell(text string) {
	title, _ := windows.UTF16PtrFromString("go-sing")
	body, _ := windows.UTF16PtrFromString(text)
	windows.MessageBox(0, body, title, windows.MB_OK|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
}
