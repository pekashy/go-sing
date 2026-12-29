package singleinstance

import (
	"net"
	"time"
)

// olderAddress is where go-sing 1.1 listens to tell whether it runs already, which is all that it has of a lock.
var olderAddress = "127.0.0.1:29582"

// OlderRunning tells whether an older go-sing runs, which cannot see this one: its Stop ends every sing-box with
// "taskkill /F /IM sing-box.exe", and two of them can share one data folder.
func OlderRunning() bool {
	conn, err := net.DialTimeout("tcp", olderAddress, time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}
