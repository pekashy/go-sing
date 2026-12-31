package layout

import "path/filepath"

// AdminDir is the folder of an installed go-sing in ProgramData. Only administrators can write to it, which matters
// because the process that runs sing-box writes there with administrator rights: in a folder that others can write
// to, they could make it write wherever they like. EnsureAdminDir and TrustedAdminDir are the two ways to it.
type AdminDir struct {
	Root string
}

// Logs holds sing-box's log. Every user may see which files are there, and each file can be read by the user whose
// VPN it tells about.
func (a AdminDir) Logs() string {
	return filepath.Join(a.Root, LogDir)
}

// Run holds a folder for each user who starts the VPN: sing-box's working folder, which also gets the config that
// sing-box runs with. The config names the user's servers and their passwords, so only administrators can read here.
func (a AdminDir) Run() string {
	return filepath.Join(a.Root, "run")
}

// Older is the note that go-sing's installer leaves for go-sing's window about the go-sings that it stopped.
func (a AdminDir) Older() string {
	return filepath.Join(a.Root, "older.json")
}

// SetupLog is where go-sing says what it did for its installer.
func (a AdminDir) SetupLog() string {
	return filepath.Join(a.Root, "setup.log")
}
