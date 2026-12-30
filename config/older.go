package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go-sing/internal/layout"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// GoSingExeName is the name that tells a go-sing among the processes, together with the data folder beside it.
const GoSingExeName = "go-sing.exe"

// OlderNote is what go-sing's installer leaves for go-sing's window: the go-sings that it found running and stopped,
// and that no installer had put in place. Such a go-sing keeps its settings beside its program, where an installed
// go-sing does not look.
type OlderNote struct {
	Found []OlderGoSing `json:"found"`
}

type OlderGoSing struct {
	// Number is larger for every go-sing that is noted down later, so that a window can tell which ones it has
	// dealt with.
	Number int64 `json:"number"`
	// Program is its go-sing.exe.
	Program string `json:"program"`
	// User is who ran it, as Windows names users. Only that user's go-sing takes it over.
	User string `json:"user"`
}

// maxOlderNoted keeps the note small on a PC where go-sing is installed again and again.
const maxOlderNoted = 50

// Encode is the note as go-sing's installer writes it.
func (n OlderNote) Encode() []byte {
	data, err := json.MarshalIndent(n, "", "  ")
	if err != nil {
		return []byte("{}")
	}
	return data
}

// IsOwnFile tells the files that go-sing makes in its folder among a user's application data, which its uninstaller
// removes. What else is in that folder is not go-sing's.
func IsOwnFile(name string) bool {
	for _, own := range []string{appConfigFile, SingBoxConfigFile} {
		if strings.EqualFold(name, own) || strings.EqualFold(name, own+".tmp") {
			return true
		}
	}
	return len(name) >= len(appConfigFile+damagedSuffix) && strings.EqualFold(name[:len(appConfigFile+damagedSuffix)], appConfigFile+damagedSuffix)
}

// ParseOlderNote takes a note that cannot be read for an empty one.
func ParseOlderNote(data []byte) OlderNote {
	var note OlderNote
	if json.Unmarshal(bytes.TrimPrefix(data, byteOrderMark), &note) != nil {
		return OlderNote{}
	}
	return note
}

// Add notes a go-sing down. Its number comes from the clock, so that it is larger than every earlier one even
// after the note was lost.
func (n *OlderNote) Add(program, user string) {
	number := time.Now().UnixMilli()
	for _, found := range n.Found {
		if found.Number >= number {
			number = found.Number + 1
		}
	}
	n.Found = append(n.Found, OlderGoSing{Number: number, Program: program, User: user})
	if len(n.Found) > maxOlderNoted {
		n.Found = n.Found[len(n.Found)-maxOlderNoted:]
	}
}

// TakeOverOlder is for a go-sing that its installer put in place. For each go-sing that the installer stopped for
// this user it takes over the subscription and the config, unless this go-sing has a subscription, and removes that
// go-sing's program and data folder, so that nobody starts it again by habit. It returns what to tell the user.
func (f *Fetcher) TakeOverOlder() []string {
	if !f.place.Installed {
		return nil
	}
	// A folder that others can write to may hold a note of theirs, which would name the subscription that
	// sing-box then runs with administrator rights.
	dir, err := layout.TrustedAdminDir()
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(dir.Older())
	if err != nil {
		return nil
	}
	return f.takeOverOlder(ParseOlderNote(data), layout.CurrentUser())
}

func (f *Fetcher) takeOverOlder(note OlderNote, user string) []string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	settings, err := f.loadAppConfig()
	if err != nil {
		return nil
	}
	found := append([]OlderGoSing(nil), note.Found...)
	sort.Slice(found, func(i, j int) bool { return found[i].Number < found[j].Number })

	var said []string
	// seen moves on only past what was dealt with, so that a go-sing that could not be removed is tried again.
	seen, unbroken := settings.OlderSeen, true
	for _, older := range found {
		if user == "" || older.User != user || older.Number <= settings.OlderSeen {
			continue
		}
		lines, done := f.takeOver(older.Program)
		said = append(said, lines...)
		if done && unbroken {
			seen = older.Number
		} else {
			unbroken = false
		}
	}
	if seen != settings.OlderSeen {
		if _, err := f.changeAppConfigLocked(func(appConfig *AppConfig) bool {
			appConfig.OlderSeen = seen
			return true
		}); err != nil {
			said = append(said, "Warning: Could not save the settings: "+err.Error())
		}
	}
	return said
}

// takeOver is for a caller that holds the mutex. It reports whether the go-sing is dealt with for good.
func (f *Fetcher) takeOver(program string) (said []string, done bool) {
	if !filepath.IsAbs(program) || !strings.EqualFold(filepath.Base(program), GoSingExeName) {
		return nil, true
	}
	dir := filepath.Dir(program)
	data := filepath.Join(dir, GoSingDataDir)
	// The data folder is what tells a go-sing; without it nothing here is go-sing's to remove. A link is not followed.
	if info, err := os.Lstat(data); err != nil || !info.IsDir() {
		return nil, true
	}
	own, err := f.DataDir()
	if err != nil {
		return nil, false
	}
	if same(data, own) {
		return nil, true
	}

	settings, err := f.loadAppConfig()
	if err != nil {
		return nil, false
	}
	older := olderSettings(data)
	switch {
	case older.SubscriptionURL == "":
	case settings.SubscriptionURL == "":
		if _, err := f.changeAppConfigLocked(func(appConfig *AppConfig) bool {
			appConfig.SubscriptionURL = older.SubscriptionURL
			return true
		}); err != nil {
			// With its settings unsaved, the go-sing that was stopped stays as it is.
			return []string{fmt.Sprintf("Warning: Could not take over the subscription of the go-sing in %s: %v", dir, err)}, false
		}
		f.followed, f.followedKnown = older.SubscriptionURL, true
		f.takeOverConfig(data)
		said = append(said, fmt.Sprintf("Took over the subscription of the go-sing in %s", dir))
	case settings.SubscriptionURL != older.SubscriptionURL:
		said = append(said, fmt.Sprintf("This go-sing keeps its own subscription; the go-sing in %s had %s", dir, older.SubscriptionURL))
	}

	// The installer may have put a go-sing into the very folder of the one that it stopped. The program there is
	// the installed go-sing now, and what else is in that folder is an administrator's to remove.
	if layout.In(dir).Installed {
		return append(said, fmt.Sprintf("The folder %s of the go-sing that the installer replaced stays where it is", data)), true
	}

	// The program goes first: if it cannot be removed, as while it still runs, its settings stay with it.
	if err := os.Remove(program); err != nil && !os.IsNotExist(err) {
		return append(said, fmt.Sprintf("Warning: Could not remove %s, the go-sing that the installer stopped: %v", program, err)), false
	}
	if err := os.RemoveAll(data); err != nil {
		return append(said, fmt.Sprintf("Warning: Could not remove %s, the data folder of the go-sing that the installer stopped: %v", data, err)), false
	}
	return append(said, fmt.Sprintf("Removed the go-sing that the installer stopped, %s, and its folder %s", program, GoSingDataDir)), true
}

// olderSettings reads what it can of the settings of a go-sing that was not installed.
func olderSettings(data string) AppConfig {
	var settings AppConfig
	content, err := os.ReadFile(filepath.Join(data, appConfigFile))
	if err != nil || json.Unmarshal(asStrictJSON(content), &settings) != nil {
		return AppConfig{}
	}
	return settings
}

// takeOverConfig lets the VPN be started before the subscription has answered. It is for a caller that holds the mutex.
func (f *Fetcher) takeOverConfig(data string) {
	path, err := f.ConfigPath()
	if err != nil {
		return
	}
	if _, err := os.Stat(path); err == nil {
		return
	}
	info, err := os.Stat(filepath.Join(data, SingBoxConfigFile))
	if err != nil || info.Size() > maxConfigSize {
		return
	}
	body, err := os.ReadFile(filepath.Join(data, SingBoxConfigFile))
	if err != nil || checkSingBoxConfig(body) != nil {
		return
	}
	f.saveConfig(bytes.TrimPrefix(body, byteOrderMark))
}

func same(one, other string) bool {
	first, err := os.Stat(one)
	if err != nil {
		return false
	}
	second, err := os.Stat(other)
	return err == nil && os.SameFile(first, second)
}
