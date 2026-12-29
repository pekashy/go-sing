package supervisor

// Running is a sing-box that a go-sing started: from this go-sing's sing-box.exe, or from the data folder of a
// go-sing in another folder.
type Running struct {
	PID  uint32
	Path string
}
