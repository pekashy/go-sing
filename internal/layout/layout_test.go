package layout

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGoSingWithoutTheMarkerKeepsItsFilesBesideItsProgram(t *testing.T) {
	appDir := t.TempDir()
	// A sing-box.exe beside the program does not make it an installed one.
	if err := os.WriteFile(filepath.Join(appDir, SingBoxExe), nil, 0644); err != nil {
		t.Fatal(err)
	}
	place := In(appDir)
	if place.Installed {
		t.Fatalf("a go-sing without %s counts as installed", Marker)
	}
	if dir, err := place.UserDir(); err != nil || dir != filepath.Join(appDir, DataDir) {
		t.Errorf("the settings are kept in %q (%v), want %s beside the program", dir, err, DataDir)
	}
	if place.SingBox() != filepath.Join(appDir, DataDir, SingBoxExe) {
		t.Errorf("sing-box is run from %q, want from %s", place.SingBox(), DataDir)
	}
}

func TestInstalledGoSingKeepsNothingBesideItsProgram(t *testing.T) {
	appDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(appDir, Marker), []byte("put here by go-sing's installer"), 0644); err != nil {
		t.Fatal(err)
	}
	place := In(appDir)
	if !place.Installed {
		t.Fatalf("a go-sing beside %s does not count as installed", Marker)
	}
	dir, err := place.UserDir()
	if err != nil {
		t.Fatal(err)
	}
	if rel, err := filepath.Rel(appDir, dir); err == nil && !filepath.IsAbs(rel) && rel != ".." && !startsWithParent(rel) {
		t.Errorf("an installed go-sing keeps its settings in %q, inside the folder of its program", dir)
	}
	if filepath.Base(dir) != folder {
		t.Errorf("an installed go-sing keeps its settings in %q, want a folder named %s", dir, folder)
	}
	// The sing-box.exe that the installer brought, which only an administrator can replace.
	if place.SingBox() != filepath.Join(appDir, SingBoxExe) {
		t.Errorf("sing-box is run from %q, want from beside the program", place.SingBox())
	}
}

func startsWithParent(rel string) bool {
	return len(rel) > 2 && rel[:2] == ".." && os.IsPathSeparator(rel[2])
}
