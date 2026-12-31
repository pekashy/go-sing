//go:build windows

package e2e

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The machine has one user, an administrator, whom the tests run as. A test about another user of the PC makes
// that user, without administrator rights as most users of a family's PC are, and starts a copy of the test program
// as them, through which it starts their programs. Both go when the test ends.

var procCreateProcessWithLogonW = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateProcessWithLogonW")

const (
	// logonWithProfile has Windows load the user's profile, which makes it at their first logon: their application
	// data and their environment are in it.
	logonWithProfile = 0x00000001
	// otherUserName is the user of the PC whom the tests make.
	otherUserName = "gosing-other"
)

type windowsUser struct {
	name, password string
	// sid is the user as Windows names users, as in the note that the installer leaves.
	sid string
	// sys starts and ends programs as the user.
	sys *remoteSys
	// localAppData is where an installed go-sing keeps the user's settings, in its folder go-sing.
	localAppData string
}

// newUser makes a user without administrator rights, who may change what is in the scenario's folder, and starts
// the copy of the test program that runs as them.
func (s *scenario) newUser(name string) *windowsUser {
	s.t.Helper()
	// net.exe asks whether to go on with a password longer than 14 letters, which nobody would answer.
	u := &windowsUser{name: name, password: "Gs-" + randomToken()[:8] + "-x9"}
	// A run that was cut short may have left the user.
	removeUser(name)
	if output, err := admin.Run("net.exe", "user", name, u.password, "/add"); err != nil {
		s.t.Fatalf("make the user %s: %v: %s", name, err, output)
	}
	sid, _, _, err := windows.LookupSID("", name)
	if err != nil {
		removeUser(name)
		s.t.Fatalf("look the user %s up: %v", name, err)
	}
	u.sid = sid.String()
	var process windows.Handle
	// Registered first, so that it runs after the cleanups of what the test starts as the user. A failure is
	// reported while the user's programs are still there to be asked.
	s.t.Cleanup(func() {
		if s.t.Failed() {
			s.reportFailure()
		}
		u.remove(process)
	})

	// Without these rights the user could not run go-sing from the folder, nor write its settings beside it.
	if output, err := admin.Run("icacls.exe", s.home, "/grant", name+":(OI)(CI)M", "/T", "/Q"); err != nil {
		s.t.Fatalf("let %s change %s: %v: %s", name, s.home, err, output)
	}
	process = u.startAgent(s)
	appData, err := u.sys.Run("cmd.exe", "/C", "echo %LOCALAPPDATA%")
	if err != nil || !strings.Contains(appData, `\`) {
		s.t.Fatalf("ask where the application data of %s is: %v: %s", name, err, appData)
	}
	u.localAppData = strings.TrimSpace(appData)
	return u
}

func (u *windowsUser) startAgent(s *scenario) windows.Handle {
	s.t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		s.t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	exe, err := os.Executable()
	if err != nil {
		s.t.Fatal(err)
	}
	token := randomToken()
	commandLine := fmt.Sprintf("%s -e2e.agent=%s -e2e.token=%s -e2e.parent=%d -e2e.agent-user", windows.EscapeArg(exe), address, token, os.Getpid())

	name, _ := windows.UTF16PtrFromString(u.name)
	domain, _ := windows.UTF16PtrFromString(".")
	password, _ := windows.UTF16PtrFromString(u.password)
	line, _ := windows.UTF16PtrFromString(commandLine)
	dir, _ := windows.UTF16PtrFromString(binDir)
	startup := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{}))}
	var info windows.ProcessInformation
	// With no desktop named, Windows lets the user's programs onto this program's desktop, where go-sing's
	// window has to be.
	if ok, _, err := procCreateProcessWithLogonW.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(domain)),
		uintptr(unsafe.Pointer(password)), logonWithProfile, 0, uintptr(unsafe.Pointer(line)), windows.CREATE_NO_WINDOW, 0,
		uintptr(unsafe.Pointer(dir)), uintptr(unsafe.Pointer(&startup)), uintptr(unsafe.Pointer(&info))); ok == 0 {
		s.t.Fatalf("start the test program as %s: %v", u.name, err)
	}
	windows.CloseHandle(info.Thread)
	u.sys = &remoteSys{url: "http://" + address, token: token, client: &http.Client{Timeout: 60 * time.Second}}
	// Windows makes the user's profile at their first logon, which takes a while.
	if err := u.sys.awaitPing(scaled(2 * time.Minute)); err != nil {
		s.t.Fatalf("the test program that runs as %s did not come up: %v", u.name, err)
	}
	return info.Process
}

// read reads a file that only the user may read, as the files in their profile.
func (u *windowsUser) read(path string) (string, error) {
	return u.sys.Run("cmd.exe", "/C", "type", path)
}

// remove ends what runs as the user, and removes the user and their profile.
func (u *windowsUser) remove(agent windows.Handle) {
	if u.sys != nil {
		u.sys.stop()
	}
	for attempt := 0; attempt < 40; attempt++ {
		processes, err := admin.Processes()
		if err != nil {
			break
		}
		left := 0
		for _, process := range processes {
			if process.User == u.sid {
				admin.Kill(process.PID)
				left++
			}
		}
		if left == 0 {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if agent != 0 {
		windows.TerminateProcess(agent, 1)
		windows.CloseHandle(agent)
	}
	removeUser(u.name)
}

// removeUser removes a user and their profile. Windows lets go of a profile a moment after the last program of its
// user has ended.
func removeUser(name string) {
	sid, _, _, err := windows.LookupSID("", name)
	if err != nil {
		return
	}
	admin.Run("net.exe", "user", name, "/delete")
	remove := fmt.Sprintf(`Get-CimInstance Win32_UserProfile -Filter "SID='%s'" | Remove-CimInstance -ErrorAction Stop`, sid.String())
	for attempt := 0; attempt < 20; attempt++ {
		if _, err := admin.Run("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", remove); err == nil {
			return
		}
		time.Sleep(time.Second)
	}
}

// withCredentialPrompt has Windows ask a user without administrator rights for an administrator's password when a
// program of theirs asks for those rights, as Windows does on a PC as it comes, and puts back what was set before.
func (s *scenario) withCredentialPrompt() {
	s.t.Helper()
	if !host.available() {
		s.t.Skip("only key presses from outside the machine can answer Windows' prompt; run with -e2e.host")
	}
	if *flagPassword == "" {
		s.t.Skip("the password of the tests' user is typed into Windows' prompt; run with -e2e.password")
	}
	key := `HKLM\` + uacPolicyKey
	before, err := admin.Run("reg.exe", "query", key, "/v", "ConsentPromptBehaviorUser")
	// 3 asks for the password on the secure desktop; 0, which Windows' Enterprise editions set, refuses the user.
	if output, err := admin.Run("reg.exe", "add", key, "/v", "ConsentPromptBehaviorUser", "/t", "REG_DWORD", "/d", "3", "/f"); err != nil {
		s.t.Fatalf("have Windows ask users for a password: %v: %s", err, output)
	}
	s.t.Cleanup(func() {
		for attempt := 0; attempt < 5 && promptShown(s.t); attempt++ {
			host.pressKey("esc")
			time.Sleep(scaled(2 * time.Second))
		}
		if value := regexp.MustCompile(`REG_DWORD\s+(0x[0-9a-fA-F]+)`).FindStringSubmatch(before); err == nil && value != nil {
			admin.Run("reg.exe", "add", key, "/v", "ConsentPromptBehaviorUser", "/t", "REG_DWORD", "/d", value[1], "/f")
		} else {
			admin.Run("reg.exe", "delete", key, "/v", "ConsentPromptBehaviorUser", "/f")
		}
	})
}

// typePassword answers Windows' prompt for an administrator's password as an administrator does who types theirs in
// for a user: it is the password of the tests' user, the only administrator of the machine.
func (s *scenario) typePassword() {
	s.t.Helper()
	s.eventually("Windows should ask for an administrator's password", 30*time.Second, func() (bool, string) {
		return promptShown(s.t), "no prompt appeared"
	})
	// The prompt takes keys once it has faded in.
	time.Sleep(scaled(2 * time.Second))
	host.screenshot(s.name + "__password")
	if err := host.typeSecret(*flagPassword); err != nil {
		s.t.Fatal(err)
	}
	if err := host.pressKey("ret"); err != nil {
		s.t.Fatal(err)
	}
	s.eventually("the prompt should close once the password is typed in", 30*time.Second, func() (bool, string) {
		return !promptShown(s.t), "it is still there"
	})
}

// typeSecret types a password on the keyboard of the machine, without showing it on the strip of a film.
func (h hostLink) typeSecret(text string) error {
	bar.say("type a password on the keyboard")
	for _, letter := range text {
		var key string
		switch {
		case letter >= 'a' && letter <= 'z', letter >= '0' && letter <= '9':
			key = string(letter)
		case letter >= 'A' && letter <= 'Z':
			key = "shift-" + string(unicode.ToLower(letter))
		case letter == '-':
			key = "minus"
		default:
			return fmt.Errorf("the keyboard of the tests types only Latin letters, digits and '-', not %q", letter)
		}
		if err := h.get("/key", url.Values{"key": {key}}); err != nil {
			return err
		}
		time.Sleep(60 * time.Millisecond)
	}
	return nil
}
