//go:build windows

package layout

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// The folder belongs to the administrators. They and the system may do everything, here and in what is made
	// here. Users may see what the folder holds, which what is made in it does not inherit. Nothing comes from the
	// folder above: ProgramData lets every user make files in a folder that says nothing else.
	rootSDDL = "O:BAG:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;;0x1200a9;;;BU)"
	logsSDDL = "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;;0x1200a9;;;BU)"
	runSDDL  = "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	// A file for administrators, to which LetRead adds its reader.
	fileSDDL = "D:PAI(A;;FA;;;SY)(A;;FA;;;BA)"

	fileDeleteChild = 0x40
	// changing are the rights that let their holder change a folder, or what is in it.
	changing = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA | fileDeleteChild |
		windows.FILE_WRITE_ATTRIBUTES | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER |
		windows.GENERIC_WRITE | windows.GENERIC_ALL
)

func localAppData() (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_LocalAppData, windows.KF_FLAG_DEFAULT)
}

// adminDir asks Windows and not the environment, which whoever starts a process chooses.
func adminDir() (AdminDir, error) {
	programData, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return AdminDir{}, fmt.Errorf("failed to find ProgramData: %w", err)
	}
	return AdminDir{Root: filepath.Join(programData, folder)}, nil
}

// EnsureAdminDir is for a process with administrator rights. It makes go-sing's folder in ProgramData if it is not
// there, and moves a folder aside that somebody else may have written to: what such a folder holds, and where its
// parts lead, was theirs to choose.
func EnsureAdminDir() (AdminDir, error) {
	dir, err := adminDir()
	if err != nil {
		return AdminDir{}, err
	}
	return dir, ensureAdminDir(dir)
}

// EnsureAdminDirIn is EnsureAdminDir with a folder in the place of ProgramData. The tests use it, which must not
// touch the folder of a go-sing that is in use.
func EnsureAdminDirIn(programData string) (AdminDir, error) {
	dir := AdminDir{Root: filepath.Join(programData, folder)}
	return dir, ensureAdminDir(dir)
}

func ensureAdminDir(dir AdminDir) error {
	if err := ensureProtected(dir.Root); err != nil {
		return err
	}
	if err := makeOrReset(dir.Logs(), logsSDDL); err != nil {
		return err
	}
	return makeOrReset(dir.Run(), runSDDL)
}

// TrustedAdminDir is for go-sing's window, which has no administrator rights: it returns go-sing's folder in
// ProgramData if only administrators can have written to it.
func TrustedAdminDir() (AdminDir, error) {
	dir, err := adminDir()
	if err != nil {
		return AdminDir{}, err
	}
	if err := checkProtected(dir.Root); err != nil {
		return AdminDir{}, fmt.Errorf("%s: %w", dir.Root, err)
	}
	return dir, nil
}

func ensureProtected(path string) error {
	err := makeDir(path, rootSDDL)
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	why := checkProtected(path)
	if why == nil {
		return nil
	}
	random := make([]byte, 6)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	if err := os.Rename(path, path+".untrusted-"+hex.EncodeToString(random)); err != nil {
		return fmt.Errorf("%s is not go-sing's own (%v) and could not be moved aside: %w", path, why, err)
	}
	return makeDir(path, rootSDDL)
}

func makeDir(path, sddl string) error {
	attributes, err := securityAttributes(sddl)
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(name, attributes); err != nil {
		return fmt.Errorf("making %s: %w", path, err)
	}
	return nil
}

// makeOrReset is for a folder inside the protected one, which only an administrator can have made.
func makeOrReset(path, sddl string) error {
	err := makeDir(path, sddl)
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	return setPermissions(path, sddl)
}

func securityAttributes(sddl string) (*windows.SecurityAttributes, error) {
	descriptor, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, err
	}
	attributes := &windows.SecurityAttributes{SecurityDescriptor: descriptor}
	attributes.Length = uint32(unsafe.Sizeof(*attributes))
	return attributes, nil
}

func setPermissions(path, sddl string) error {
	descriptor, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// checkProtected says why a folder may hold what somebody without administrator rights put there.
func checkProtected(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	// The folder itself is opened, not what it may be a link to.
	handle, err := windows.CreateFile(name, windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return errors.New("it is not a folder")
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errors.New("it is a link to another place")
	}

	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	// Only a process with administrator rights can give a folder to the administrators.
	owner, _, err := descriptor.Owner()
	if err != nil {
		return err
	}
	if owner == nil || !isAdministrators(owner) {
		return fmt.Errorf("it belongs to %v and not to the administrators", owner)
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		return errors.New("it takes permissions from the folder above")
	}
	dacl, _, err := descriptor.DACL()
	if err != nil || dacl == nil {
		return errors.New("it has no list of permissions")
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return err
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			who := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if !isAdministrators(who) && ace.Mask&changing != 0 {
				return fmt.Errorf("%v may change it", who)
			}
		default:
			return fmt.Errorf("it has a permission of a kind that go-sing does not know (%d)", ace.Header.AceType)
		}
	}
	return nil
}

func isAdministrators(sid *windows.SID) bool {
	return sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid)
}

// RemoveAdminDir is for go-sing's uninstaller. It leaves a folder that somebody else may have written to, whose
// parts may lead anywhere.
func RemoveAdminDir() error {
	dir, err := adminDir()
	if err != nil {
		return err
	}
	return removeAdminDir(dir)
}

func removeAdminDir(dir AdminDir) error {
	if _, err := os.Lstat(dir.Root); os.IsNotExist(err) {
		return nil
	}
	if err := checkProtected(dir.Root); err != nil {
		return fmt.Errorf("%s is not go-sing's own (%w) and stays", dir.Root, err)
	}
	return os.RemoveAll(dir.Root)
}

// RemoveUserFiles is for go-sing's uninstaller, which has administrator rights. Among the application data of the
// user who uninstalls, it removes the files of go-sing's folder that own lets through, and the folder if nothing else
// is in it. Other users' settings stay: where they are is not this process's to find out.
//
// A program without administrator rights can write to that folder, and could make its name lead to another place.
// So the folder is held open while its files go, which keeps it and every folder above it where they are, and
// nothing is removed from a folder that is not where its name says.
func RemoveUserFiles(own func(name string) bool) error {
	local, err := localAppData()
	if err != nil {
		return err
	}
	return removeFilesIn(filepath.Join(local, folder), own)
}

func removeFilesIn(dir string, own func(name string) bool) error {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	// Not shared for deleting: nobody renames or replaces a folder that is open so.
	handle, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return nil
		}
		return err
	}
	err = removeOwnFiles(handle, dir, own)
	windows.CloseHandle(handle)
	if err != nil {
		return err
	}
	// Windows removes only an empty folder, and of a link only the link.
	os.Remove(dir)
	return nil
}

func removeOwnFiles(handle windows.Handle, dir string, own func(name string) bool) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("%s is not a folder of its own", dir)
	}
	// A folder above this one may be a link as well, which shows in where the open folder really is.
	real := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(handle, &real[0], uint32(len(real)), 0)
	if err != nil {
		return err
	}
	if n == 0 || int(n) >= len(real) {
		return fmt.Errorf("Windows does not tell where %s is", dir)
	}
	if found := strings.TrimPrefix(windows.UTF16ToString(real[:n]), `\\?\`); !strings.EqualFold(found, filepath.Clean(dir)) {
		return fmt.Errorf("%s leads to %s", dir, found)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() && own(entry.Name()) {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

// CurrentUser names the user of this process as Windows does, by a security identifier.
func CurrentUser() string {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return ""
	}
	return user.User.Sid.String()
}

// UserOfProcess names the user of a process that was opened to be asked about, or "" if Windows does not tell.
func UserOfProcess(process windows.Handle) string {
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return ""
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return ""
	}
	return user.User.Sid.String()
}

// WriteForUsers replaces a file in go-sing's folder by one that every user may read.
func WriteForUsers(path string, data []byte) error {
	return replaceFile(path, data, fileSDDL+"(A;;FR;;;BU)")
}

// WriteForAdministrators replaces a file in go-sing's folder by one that only administrators can read.
func WriteForAdministrators(path string, data []byte) error {
	return replaceFile(path, data, fileSDDL)
}

func replaceFile(path string, data []byte, sddl string) error {
	attributes, err := securityAttributes(sddl)
	if err != nil {
		return err
	}
	temporary := path + ".tmp"
	os.Remove(temporary)
	name, err := windows.UTF16PtrFromString(temporary)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, attributes, windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return fmt.Errorf("making %s: %w", temporary, err)
	}
	file := os.NewFile(uintptr(handle), temporary)
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temporary, path)
	}
	if err != nil {
		os.Remove(temporary)
	}
	return err
}

// LetRead makes a file in go-sing's folder one that the administrators and the named user can read, and nobody
// else: sing-box's log tells where that user's traffic went. An empty name leaves it to the administrators.
func LetRead(path, user string) error {
	sddl := fileSDDL
	if user != "" {
		known, err := KnownUser(user)
		if err != nil {
			return err
		}
		sddl += "(A;;FR;;;" + known + ")"
	}
	return setPermissions(path, sddl)
}

// KnownUser returns a user's name in the form that Windows gives it, and an error for a text that is no such name.
// It refuses the short names that Windows also takes, such as WD for everybody.
func KnownUser(name string) (string, error) {
	sid, err := windows.StringToSid(name)
	if err != nil {
		return "", fmt.Errorf("%q does not name a user: %w", name, err)
	}
	known := sid.String()
	if !strings.HasPrefix(known, "S-1-") || !strings.EqualFold(known, name) {
		return "", fmt.Errorf("%q does not name a user", name)
	}
	return known, nil
}
