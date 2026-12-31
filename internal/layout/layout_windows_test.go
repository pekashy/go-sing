//go:build windows

package layout

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// testDir names a folder in ProgramData, where every user may make files in a folder that says nothing else.
func testDir(t *testing.T) AdminDir {
	t.Helper()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("a folder for administrators can only be made with administrator rights")
	}
	programData, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		t.Fatal(err)
	}
	holder, err := os.MkdirTemp(programData, "go-sing-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(holder) })
	return AdminDir{Root: filepath.Join(holder, folder)}
}

func permissions(t *testing.T, path string) string {
	t.Helper()
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return descriptor.String()
}

func asideOf(t *testing.T, dir AdminDir) []string {
	t.Helper()
	aside, err := filepath.Glob(dir.Root + ".untrusted-*")
	if err != nil {
		t.Fatal(err)
	}
	return aside
}

func TestAdminDirIsMadeForAdministrators(t *testing.T) {
	dir := testDir(t)
	if err := ensureAdminDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := checkProtected(dir.Root); err != nil {
		t.Errorf("the folder that go-sing made is not protected: %v", err)
	}
	root := permissions(t, dir.Root)
	// D:P is a list of permissions that takes nothing from the folder above.
	if !strings.HasPrefix(root, "O:BA") || !strings.Contains(root, "D:P") || !strings.Contains(root, "(A;;0x1200a9;;;BU)") {
		t.Errorf("the folder has the permissions %s", root)
	}
	// The config in the working folder names the user's servers and their passwords.
	if run := permissions(t, dir.Run()); strings.Contains(run, ";BU)") || strings.Contains(run, ";WD)") || strings.Contains(run, ";AU)") {
		t.Errorf("users can read sing-box's working folder: %s", run)
	}
	if logs := permissions(t, dir.Logs()); !strings.Contains(logs, "(A;;0x1200a9;;;BU)") || strings.Contains(logs, "OICI;0x1200a9") {
		t.Errorf("the folder of the logs has the permissions %s, want users to see its files and not to read them", logs)
	}

	// A second time changes nothing, and keeps what is there.
	kept := filepath.Join(dir.Logs(), "sing-box.log")
	if err := os.WriteFile(kept, []byte("a line"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ensureAdminDir(dir); err != nil {
		t.Fatal(err)
	}
	if content, _ := os.ReadFile(kept); string(content) != "a line" || len(asideOf(t, dir)) != 0 {
		t.Errorf("the folder was not kept: the log holds %q, and %q was moved aside", content, asideOf(t, dir))
	}
}

func TestFolderThatSomebodyElseMayHaveMadeIsMovedAside(t *testing.T) {
	cases := map[string]func(t *testing.T, root string){
		"a folder that takes its permissions from ProgramData": func(t *testing.T, root string) {
			if err := os.Mkdir(root, 0755); err != nil {
				t.Fatal(err)
			}
		},
		"a folder that belongs to a user": func(t *testing.T, root string) {
			if err := makeDir(root, strings.Replace(rootSDDL, "O:BA", "O:"+CurrentUser(), 1)); err != nil {
				t.Fatal(err)
			}
		},
		"a folder that users may add files to": func(t *testing.T, root string) {
			if err := makeDir(root, strings.Replace(rootSDDL, "(A;;0x1200a9;;;BU)", "(A;;0x1200ab;;;BU)", 1)); err != nil {
				t.Fatal(err)
			}
		},
		"a folder that everybody may do everything in": func(t *testing.T, root string) {
			if err := makeDir(root, rootSDDL+"(A;OICI;GA;;;WD)"); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			dir := testDir(t)
			prepare(t, dir.Root)
			planted := filepath.Join(dir.Root, "logs")
			if err := os.WriteFile(planted, []byte("planted"), 0644); err != nil {
				t.Fatal(err)
			}
			if err := checkProtected(dir.Root); err == nil {
				t.Fatalf("the folder counts as protected: %s", permissions(t, dir.Root))
			}

			if err := ensureAdminDir(dir); err != nil {
				t.Fatal(err)
			}
			if err := checkProtected(dir.Root); err != nil {
				t.Errorf("the folder is not protected afterwards: %v", err)
			}
			if info, err := os.Stat(dir.Logs()); err != nil || !info.IsDir() {
				t.Errorf("what was planted is still in the folder: %v, %v", info, err)
			}
			aside := asideOf(t, dir)
			if len(aside) != 1 {
				t.Fatalf("moved aside: %q, want the one folder", aside)
			}
			if content, _ := os.ReadFile(filepath.Join(aside[0], "logs")); string(content) != "planted" {
				t.Errorf("the folder that was moved aside lost its file: %q", content)
			}
		})
	}
}

func TestLinkToAnotherPlaceIsNotFollowed(t *testing.T) {
	dir := testDir(t)
	elsewhere := filepath.Join(filepath.Dir(dir.Root), "elsewhere")
	// The place that the link leads to is protected as go-sing's own folder would be: only the link gives it away.
	if err := makeDir(elsewhere, rootSDDL); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", dir.Root, elsewhere).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
	if err := checkProtected(dir.Root); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("a link counts as go-sing's folder: %v", err)
	}

	if err := ensureAdminDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := checkProtected(dir.Root); err != nil {
		t.Errorf("the folder is not protected afterwards: %v", err)
	}
	if entries, err := os.ReadDir(elsewhere); err != nil || len(entries) != 0 {
		t.Errorf("go-sing made its folders in the place that the link led to: %v, %v", entries, err)
	}
}

func TestFilesForUsersAndForOneUser(t *testing.T) {
	dir := testDir(t)
	if err := ensureAdminDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := WriteForUsers(dir.Older(), []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := WriteForUsers(dir.Older(), []byte("second")); err != nil {
		t.Fatal(err)
	}
	if content, _ := os.ReadFile(dir.Older()); string(content) != "second" {
		t.Errorf("the note holds %q", content)
	}
	if note := permissions(t, dir.Older()); !strings.Contains(note, "(A;;FR;;;BU)") || strings.Contains(note, "FA;;;BU") {
		t.Errorf("the note has the permissions %s, want users to read it and no more", note)
	}

	config := filepath.Join(dir.Run(), "config.json")
	if err := WriteForAdministrators(config, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if got := permissions(t, config); strings.Contains(got, ";BU)") || strings.Contains(got, ";WD)") {
		t.Errorf("users can read the config: %s", got)
	}

	log := filepath.Join(dir.Logs(), "sing-box.log")
	if err := os.WriteFile(log, []byte("a line"), 0644); err != nil {
		t.Fatal(err)
	}
	// Not the user of the test, whose name Windows may write in short.
	reader := "S-1-5-21-1111111111-2222222222-3333333333-1099"
	if err := LetRead(log, reader); err != nil {
		t.Fatal(err)
	}
	if got := permissions(t, log); !strings.Contains(got, "(A;;FR;;;"+reader+")") || strings.Contains(got, ";BU)") {
		t.Errorf("the log has the permissions %s, want its user to read it and other users not", got)
	}
	if content, err := os.ReadFile(log); err != nil || string(content) != "a line" {
		t.Errorf("the log holds %q (%v) after its permissions were set", content, err)
	}
	// WD is how Windows writes everybody, which is no user to keep a log for.
	for _, name := range []string{"nobody", "WD", "BU", "S-1-", `..\elsewhere`} {
		if err := LetRead(log, name); err == nil {
			t.Errorf("%q was taken for the name of a user", name)
		}
	}
	if got := permissions(t, log); !strings.Contains(got, "(A;;FR;;;"+reader+")") || strings.Contains(got, ";WD)") {
		t.Errorf("a name that was refused changed the permissions to %s", got)
	}
	if err := LetRead(log, ""); err != nil {
		t.Fatal(err)
	}
	if got := permissions(t, log); strings.Contains(got, reader) {
		t.Errorf("the log of no user can be read by one: %s", got)
	}
	if known, err := KnownUser(CurrentUser()); err != nil || known != CurrentUser() {
		t.Errorf("the user of this process, %q, is known as %q (%v)", CurrentUser(), known, err)
	}
}

func TestRemoveLeavesAFolderThatIsNotGoSingsOwn(t *testing.T) {
	dir := testDir(t)
	if err := os.Mkdir(dir.Root, 0755); err != nil {
		t.Fatal(err)
	}
	if err := removeAdminDir(dir); err == nil {
		t.Errorf("a folder that somebody else may have made was removed")
	}
	if _, err := os.Stat(dir.Root); err != nil {
		t.Errorf("the folder is gone: %v", err)
	}
	if err := os.Remove(dir.Root); err != nil {
		t.Fatal(err)
	}
	if err := ensureAdminDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := removeAdminDir(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir.Root); !os.IsNotExist(err) {
		t.Errorf("go-sing's folder is still there: %v", err)
	}
	if err := removeAdminDir(dir); err != nil {
		t.Errorf("removing a folder that is not there: %v", err)
	}
}

func TestOnlyGoSingsOwnFilesAreRemovedFromTheUsersFolder(t *testing.T) {
	holder := t.TempDir()
	dir := filepath.Join(holder, folder)
	write := func(path string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("content"), 0644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	own := func(name string) bool { return strings.HasSuffix(name, ".json") }
	settings := write(filepath.Join(dir, "app_config.json"))
	users := write(filepath.Join(dir, "notes.txt"))
	inFolder := write(filepath.Join(dir, "kept.json", "inside.json"))

	// The folder's real name, as Windows gives it for a folder that is where its name says.
	if err := removeFilesIn(longName(t, dir), own); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(settings); !os.IsNotExist(err) {
		t.Errorf("go-sing's own file is still there: %v", err)
	}
	for _, kept := range []string{users, inFolder} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%s was removed: %v", kept, err)
		}
	}

	// With nothing else in it, the folder goes as well.
	if err := os.RemoveAll(filepath.Join(dir, "kept.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(users); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dir, "config.json"))
	if err := removeFilesIn(longName(t, dir), own); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the empty folder is still there: %v", err)
	}
	if err := removeFilesIn(longName(t, holder)+`\`+folder, own); err != nil {
		t.Errorf("a folder that is not there: %v", err)
	}
}

// longName spells out the short names by which the temporary folder can go.
func longName(t *testing.T, path string) string {
	t.Helper()
	short, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	long := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetLongPathName(short, &long[0], uint32(len(long)))
	if err != nil || n == 0 {
		t.Fatalf("the long name of %s: %v", path, err)
	}
	return windows.UTF16ToString(long[:n])
}

func TestNothingIsRemovedFromAFolderThatLeadsElsewhere(t *testing.T) {
	holder := longName(t, t.TempDir())
	target := filepath.Join(holder, "target")
	if err := os.MkdirAll(filepath.Join(target, folder), 0755); err != nil {
		t.Fatal(err)
	}
	victims := []string{filepath.Join(target, "config.json"), filepath.Join(target, folder, "config.json")}
	for _, victim := range victims {
		if err := os.WriteFile(victim, []byte("somebody else's"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	own := func(string) bool { return true }
	link := func(from, to string) {
		t.Helper()
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", from, to).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v: %s", err, out)
		}
	}

	// go-sing's folder itself is a link.
	local := filepath.Join(holder, "Local")
	if err := os.Mkdir(local, 0755); err != nil {
		t.Fatal(err)
	}
	link(filepath.Join(local, folder), target)
	if err := removeFilesIn(filepath.Join(local, folder), own); err == nil {
		t.Errorf("files were removed through a link in the place of go-sing's folder")
	}
	// A folder above it is a link.
	link(filepath.Join(holder, "Roaming"), target)
	if err := removeFilesIn(filepath.Join(holder, "Roaming", folder), own); err == nil {
		t.Errorf("files were removed from a folder that a link above it leads to")
	}
	for _, victim := range victims {
		if _, err := os.Stat(victim); err != nil {
			t.Errorf("%s was removed: %v", victim, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(local, folder)); err != nil {
		t.Errorf("the link itself is gone: %v", err)
	}
}
