// Package setup is what go-sing does for its installer, with the administrator rights that the installer has.
//
// "go-sing.exe setup prepare" runs before the installer copies its files. It stops every go-sing and the sing-boxes
// that they started, so that their files can be replaced and no older go-sing runs beside the new one, and leaves a
// note about the go-sings that no installer had put in place: the window of the new go-sing takes their
// subscriptions over.
//
// "go-sing.exe setup uninstall" runs before the uninstaller removes go-sing's files. It stops the installed go-sing
// and removes what go-sing made while it ran.
//
// Either prints what kept it from its work, a line for each thing, which the installer shows to its user.
package setup

const (
	Command = "setup"

	prepare   = "prepare"
	uninstall = "uninstall"
)

// The installer tells the user what went wrong by these.
const (
	exitDone = iota
	exitFailed
	exitUsage
	// exitNotElevated is the answer to whoever runs the command without administrator rights.
	exitNotElevated
	// exitNoFolder says that go-sing's folder in ProgramData could not be made or is not go-sing's own.
	exitNoFolder
	// exitStillRunning says that a go-sing or its sing-box could not be stopped.
	exitStillRunning
)
