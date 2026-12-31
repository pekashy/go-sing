package setup

import (
	"fmt"
	"go-sing/internal/layout"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The installer's script is not Go, so nothing but this test holds it to what go-sing's code says.
func TestInstallerScriptAgreesWithGoSing(t *testing.T) {
	folder := filepath.Join("..", "..", "installer")
	data, err := os.ReadFile(filepath.Join(folder, "go-sing.iss"))
	if err != nil {
		t.Fatal(err)
	}
	script := string(data)

	// The script tells the user what went wrong by the exit code of "go-sing.exe setup ...".
	for name, code := range map[string]int{"SetupNoFolder": exitNoFolder, "SetupStillRunning": exitStillRunning} {
		if want := fmt.Sprintf("%s = %d;", name, code); !strings.Contains(script, want) {
			t.Errorf("installer/go-sing.iss does not say %q, which is the code that go-sing ends with", want)
		}
	}
	if want := "'" + Command + " ' + Command"; !strings.Contains(script, want) {
		t.Errorf("installer/go-sing.iss does not run go-sing.exe with %q before its commands: it has no %s", Command, want)
	}
	for _, command := range []string{prepare, uninstall} {
		if want := `go-sing.exe'), '` + command + `'`; !strings.Contains(script, want) {
			t.Errorf("installer/go-sing.iss does not run go-sing.exe with %q: it has no %s", Command+" "+command, want)
		}
	}

	// go-sing tells by this file that it was installed.
	if want := fmt.Sprintf(`Source: "%s"; DestDir: "{app}"`, layout.Marker); !strings.Contains(script, want) {
		t.Errorf("installer/go-sing.iss does not put %s beside go-sing.exe: it has no line with %s", layout.Marker, want)
	}
	if _, err := os.Stat(filepath.Join(folder, layout.Marker)); err != nil {
		t.Errorf("the file that the installer puts beside go-sing.exe is missing: %v", err)
	}
	if want := fmt.Sprintf(`Source: "{#Stage}\%s"; DestDir: "{app}"`, layout.SingBoxExe); !strings.Contains(script, want) {
		t.Errorf("installer/go-sing.iss does not put %s beside go-sing.exe, where an installed go-sing looks for it", layout.SingBoxExe)
	}
}
