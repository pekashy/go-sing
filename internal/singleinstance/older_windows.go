package singleinstance

import (
	"go-sing/config"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// olderPort is where go-sing 1.1 listens to tell whether it runs already, which is all that it has of a lock.
var olderPort uint16 = 29582

var procGetExtendedTcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

const tcpTableOwnerPIDListener = 3

// OlderRunning returns the program of an older go-sing that runs in this Windows session. Such a go-sing cannot see
// this one: its Stop ends every sing-box with "taskkill /F /IM sing-box.exe", and two of them can share one data folder.
func OlderRunning() (string, bool) {
	var mine uint32
	windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &mine)
	for _, pid := range listeners(olderPort) {
		var theirs uint32
		// The user can quit only a go-sing of their own session.
		if windows.ProcessIdToSessionId(pid, &theirs) == nil && theirs != mine {
			continue
		}
		if program, err := programOf(pid); err == nil && isGoSing(program) {
			return program, true
		}
	}
	return "", false
}

// listeners reads Windows' table of listening ports instead of calling the port: any program can listen there, and a
// call to a port where nothing listens takes Windows about a second, which every start would wait.
func listeners(port uint16) []uint32 {
	if procGetExtendedTcpTable.Find() != nil {
		return nil
	}
	table := make([]uint32, 1024)
	for tries := 0; tries < 4; tries++ {
		size := uint32(len(table) * 4)
		r, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&table[0])), uintptr(unsafe.Pointer(&size)),
			0, windows.AF_INET, tcpTableOwnerPIDListener, 0)
		switch syscall.Errno(r) {
		case 0:
			return owners(table, port)
		case windows.ERROR_INSUFFICIENT_BUFFER:
			table = make([]uint32, size/4+1)
		default:
			return nil
		}
	}
	return nil
}

// owners reads a MIB_TCPTABLE_OWNER_PID: the number of rows, then rows of state, local address, local port, remote
// address, remote port and owner.
func owners(table []uint32, port uint16) []uint32 {
	const row = 6
	var found []uint32
	for i := 0; i < int(table[0]) && 1+(i+1)*row <= len(table); i++ {
		r := table[1+i*row : 1+(i+1)*row]
		// The port is in network byte order in the low half.
		if local := uint16(r[2]); local>>8|local<<8 == port {
			found = append(found, r[5])
		}
	}
	return found
}

func programOf(pid uint32) (string, error) {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(process)
	name := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(name))
	if err := windows.QueryFullProcessImageName(process, 0, &name[0], &size); err != nil {
		return "", err
	}
	return windows.UTF16ToString(name[:size]), nil
}

// isGoSing tells a go-sing by the data folder that every go-sing keeps beside its program.
func isGoSing(program string) bool {
	info, err := os.Stat(filepath.Join(filepath.Dir(program), config.GoSingDataDir))
	return err == nil && info.IsDir()
}

// Tell shows the text in a box of its own, because it comes before go-sing has a window.
func Tell(text string) {
	title, _ := windows.UTF16PtrFromString("go-sing")
	body, _ := windows.UTF16PtrFromString(text)
	windows.MessageBox(0, body, title, windows.MB_OK|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
}
