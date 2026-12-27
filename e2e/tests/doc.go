// Package e2e holds the end-to-end tests of go-sing. They run on Windows, in an
// interactive desktop session, against the real go-sing.exe: they start it the way
// a user would, press its buttons, and check what happens to the sing-box process,
// to the network, and to the files next to the executable.
//
// See e2e/README.md for how to run them in a virtual machine.
package e2e
