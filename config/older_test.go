package config

import (
	"go-sing/internal/layout"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	thisUser  = "S-1-5-21-1-2-3-1001"
	otherUser = "S-1-5-21-1-2-3-1002"
	// olderConfig is what the go-sing that was stopped had fetched last.
	olderConfig = `{"log": {}, "outbounds": [{"tag": "older"}]}`
)

// olderGoSing makes the folder of a go-sing that no installer put in place, as go-sing 1.2 and earlier keep it.
func olderGoSing(t *testing.T, subscription string) (program string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "My VPN")
	data := filepath.Join(dir, GoSingDataDir)
	if err := os.MkdirAll(filepath.Join(data, SingBoxLogDir), 0755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		filepath.Join(dir, "go-sing.exe"):                         "the older go-sing",
		filepath.Join(dir, "notes.txt"):                           "the user's own",
		filepath.Join(data, SingBoxExeName):                       "a sing-box",
		filepath.Join(data, SingBoxConfigFile):                    olderConfig,
		filepath.Join(data, SingBoxLogDir, SingBoxLogFile):        "a log",
		filepath.Join(data, appConfigFile):                        `{"subscription_url": "` + subscription + `", "current_sing_box_version": "1.11.0"}`,
		filepath.Join(filepath.Dir(dir), "beside the folder.txt"): "the user's own",
	}
	for path, content := range files {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "go-sing.exe")
}

func noteOf(programs ...string) OlderNote {
	var note OlderNote
	for _, program := range programs {
		note.Add(program, thisUser)
	}
	return note
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestSubscriptionOfAStoppedGoSingIsTakenOver(t *testing.T) {
	fetcher, dir := newFetcher(t)
	program := olderGoSing(t, "https://example.com/older")
	note := noteOf(program)

	said := strings.Join(fetcher.takeOverOlder(note, thisUser), "\n")
	settings, err := fetcher.LoadAppConfig()
	if err != nil {
		t.Fatal(err)
	}
	if settings.SubscriptionURL != "https://example.com/older" || fetcher.FollowedSubscription() != "https://example.com/older" {
		t.Errorf("the subscription is %q and the one that is followed %q, want the older go-sing's", settings.SubscriptionURL, fetcher.FollowedSubscription())
	}
	// The version of the sing-box that the older go-sing had downloaded is nothing to an installed go-sing.
	if settings.CurrentSingBoxVersion != "" {
		t.Errorf("the settings name sing-box %s", settings.CurrentSingBoxVersion)
	}
	if savedConfig(dir) != olderConfig {
		t.Errorf("config.json holds %q, want the older go-sing's config", savedConfig(dir))
	}
	older := filepath.Dir(program)
	if exists(program) || exists(filepath.Join(older, GoSingDataDir)) {
		t.Errorf("the older go-sing is still there")
	}
	if !exists(filepath.Join(older, "notes.txt")) || !exists(filepath.Join(filepath.Dir(older), "beside the folder.txt")) {
		t.Errorf("more than the older go-sing's program and data folder was removed")
	}
	if !strings.Contains(said, "Took over the subscription") || !strings.Contains(said, "Removed the go-sing") || !strings.Contains(said, program) {
		t.Errorf("the user is told:\n%s", said)
	}

	// A go-sing that somebody puts in the same place later is not this note's to remove.
	if again := olderGoSingAt(t, program); !exists(again) {
		t.Fatal("the test could not put a go-sing back")
	}
	if said := fetcher.takeOverOlder(note, thisUser); len(said) != 0 || !exists(program) {
		t.Errorf("a note that was dealt with was dealt with again: %q", said)
	}
	if said := NewFetcherIn(dir).takeOverOlder(note, thisUser); len(said) != 0 || !exists(program) {
		t.Errorf("a later run dealt with the note again: %q", said)
	}
}

// olderGoSingAt puts a go-sing back where one was removed.
func olderGoSingAt(t *testing.T, program string) string {
	t.Helper()
	data := filepath.Join(filepath.Dir(program), GoSingDataDir)
	if err := os.MkdirAll(data, 0755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{program, filepath.Join(data, appConfigFile)} {
		if err := os.WriteFile(path, []byte(`{"subscription_url": "https://example.com/again"}`), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return program
}

func TestOwnSubscriptionIsKeptWhenAStoppedGoSingHadAnother(t *testing.T) {
	fetcher, dir := newFetcher(t)
	if err := fetcher.SetSubscriptionURL("https://example.com/own"); err != nil {
		t.Fatal(err)
	}
	own := `{"log": {}, "outbounds": [{"tag": "own"}]}`
	if err := os.WriteFile(filepath.Join(dir, SingBoxConfigFile), []byte(own), 0644); err != nil {
		t.Fatal(err)
	}
	program := olderGoSing(t, "https://example.com/older")

	said := strings.Join(fetcher.takeOverOlder(noteOf(program), thisUser), "\n")
	if settings, _ := fetcher.LoadAppConfig(); settings.SubscriptionURL != "https://example.com/own" || savedConfig(dir) != own {
		t.Errorf("the subscription is %q and config.json holds %q, want this go-sing's own", settings.SubscriptionURL, savedConfig(dir))
	}
	// The user's other subscription is lost with the folder, so the log names it.
	if !strings.Contains(said, "https://example.com/older") || !strings.Contains(said, "keeps its own subscription") {
		t.Errorf("the user is told:\n%s", said)
	}
	if exists(program) || exists(filepath.Join(filepath.Dir(program), GoSingDataDir)) {
		t.Errorf("the older go-sing is still there")
	}
}

func TestStoppedGoSingOfAnotherUserIsLeftAlone(t *testing.T) {
	fetcher, _ := newFetcher(t)
	program := olderGoSing(t, "https://example.com/older")
	var note OlderNote
	note.Add(program, otherUser)
	note.Add(program, "")

	for _, user := range []string{thisUser, ""} {
		if said := fetcher.takeOverOlder(note, user); len(said) != 0 {
			t.Errorf("as %q the user is told %q", user, said)
		}
	}
	if settings, _ := fetcher.LoadAppConfig(); settings.SubscriptionURL != "" || settings.OlderSeen != 0 {
		t.Errorf("the settings became %+v", *settings)
	}
	if !exists(program) || !exists(filepath.Join(filepath.Dir(program), GoSingDataDir, appConfigFile)) {
		t.Errorf("another user's go-sing was removed")
	}
}

func TestNoteRemovesNothingButAGoSing(t *testing.T) {
	fetcher, own := newFetcher(t)
	if err := fetcher.SetSubscriptionURL("https://example.com/own"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(path string) string {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("the user's own"), 0644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// A program of another name, though it has a folder go-sing-data beside it.
	other := write(filepath.Join(dir, "other", "something.exe"))
	write(filepath.Join(dir, "other", GoSingDataDir, appConfigFile))
	// A go-sing.exe without a data folder beside it.
	bare := write(filepath.Join(dir, "bare", "go-sing.exe"))
	// A go-sing.exe whose data folder is a link to another place.
	linked := write(filepath.Join(dir, "linked", "go-sing.exe"))
	target := write(filepath.Join(dir, "target", "kept.txt"))
	if err := os.Symlink(filepath.Dir(target), filepath.Join(dir, "linked", GoSingDataDir)); err != nil {
		t.Skipf("this system makes no links: %v", err)
	}
	// A go-sing.exe beside this go-sing's own data folder.
	inOwn := write(filepath.Join(filepath.Dir(own), "go-sing.exe"))
	if filepath.Base(own) != GoSingDataDir {
		t.Fatalf("the test's data folder is %s", own)
	}

	note := noteOf(other, bare, linked, inOwn, "go-sing.exe", `relative\go-sing.exe`)
	if said := fetcher.takeOverOlder(note, thisUser); len(said) != 0 {
		t.Errorf("the user is told %q", said)
	}
	for _, kept := range []string{other, filepath.Join(dir, "other", GoSingDataDir, appConfigFile), bare, linked, target, inOwn, filepath.Join(own, appConfigFile)} {
		if !exists(kept) {
			t.Errorf("%s was removed", kept)
		}
	}
	if settings, _ := fetcher.LoadAppConfig(); settings.OlderSeen != note.Found[len(note.Found)-1].Number {
		t.Errorf("the note is not marked as dealt with: %+v", *settings)
	}
}

// A user may have kept go-sing in the folder that the installer installs into. Its program is the installed go-sing
// then, which must not remove itself.
func TestStoppedGoSingInTheFolderOfTheInstalledOneIsNotRemoved(t *testing.T) {
	fetcher, _ := newFetcher(t)
	program := olderGoSing(t, "https://example.com/older")
	dir := filepath.Dir(program)
	if err := os.WriteFile(filepath.Join(dir, layout.Marker), nil, 0644); err != nil {
		t.Fatal(err)
	}
	note := noteOf(program)

	said := strings.Join(fetcher.takeOverOlder(note, thisUser), "\n")
	if settings, _ := fetcher.LoadAppConfig(); settings.SubscriptionURL != "https://example.com/older" || settings.OlderSeen != note.Found[0].Number {
		t.Errorf("the settings became %+v, want the older go-sing's subscription, and the note dealt with", *settings)
	}
	if !exists(program) || !exists(filepath.Join(dir, GoSingDataDir, appConfigFile)) {
		t.Errorf("the installed go-sing, or what was beside it, was removed")
	}
	if !strings.Contains(said, "Took over the subscription") || !strings.Contains(said, "stays where it is") || strings.Contains(said, "Warning") {
		t.Errorf("the user is told:\n%s", said)
	}
	if again := fetcher.takeOverOlder(note, thisUser); len(again) != 0 {
		t.Errorf("at the next start the user is told again: %q", again)
	}
}

func TestStoppedGoSingThatCannotBeRemovedIsTriedAgain(t *testing.T) {
	fetcher, _ := newFetcher(t)
	stuck := olderGoSing(t, "https://example.com/stuck")
	later := olderGoSing(t, "https://example.com/later")
	note := noteOf(stuck, later)
	// The program cannot be removed, as while it still runs.
	letGo := holdInPlace(t, stuck)

	said := strings.Join(fetcher.takeOverOlder(note, thisUser), "\n")
	if !strings.Contains(said, "Could not remove "+stuck) {
		t.Errorf("the user is told:\n%s", said)
	}
	// Its subscription is this go-sing's all the same, and its settings stay with the program.
	if settings, _ := fetcher.LoadAppConfig(); settings.SubscriptionURL != "https://example.com/stuck" || settings.OlderSeen != 0 {
		t.Errorf("the settings became %+v", *settings)
	}
	if !exists(stuck) || !exists(filepath.Join(filepath.Dir(stuck), GoSingDataDir, appConfigFile)) {
		t.Errorf("a part of the go-sing that could not be removed was removed")
	}
	if exists(later) {
		t.Errorf("the go-sing after it was not removed")
	}

	letGo()
	said = strings.Join(fetcher.takeOverOlder(note, thisUser), "\n")
	if exists(stuck) || exists(filepath.Join(filepath.Dir(stuck), GoSingDataDir)) || !strings.Contains(said, "Removed the go-sing") {
		t.Errorf("the go-sing was not removed at the next start; the user is told:\n%s", said)
	}
	if strings.Contains(said, "Took over") || strings.Contains(said, "keeps its own") {
		t.Errorf("the subscription was taken over twice:\n%s", said)
	}
	if settings, _ := fetcher.LoadAppConfig(); settings.OlderSeen != note.Found[1].Number {
		t.Errorf("the note is not marked as dealt with: %+v", *settings)
	}
}

func TestOlderNoteKeepsItsNumbersRising(t *testing.T) {
	var note OlderNote
	for i := 0; i < maxOlderNoted+5; i++ {
		note.Add(`C:\go-sing.exe`, thisUser)
	}
	if len(note.Found) != maxOlderNoted {
		t.Fatalf("the note holds %d go-sings", len(note.Found))
	}
	for i := 1; i < len(note.Found); i++ {
		if note.Found[i].Number <= note.Found[i-1].Number {
			t.Fatalf("number %d follows %d", note.Found[i].Number, note.Found[i-1].Number)
		}
	}
	if parsed := ParseOlderNote([]byte("{not a note")); len(parsed.Found) != 0 {
		t.Errorf("a note that cannot be read holds %+v", parsed)
	}
}
