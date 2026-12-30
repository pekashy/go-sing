package ui

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"time"
)

func (a *App) showSingBoxConfig() {
	defer a.updateButtonStates()

	configPath, err := a.configFetcher.ConfigPath()
	if err != nil {
		return
	}
	configData, err := os.ReadFile(configPath)
	if err != nil || string(configData) == a.configBuffer {
		return
	}
	a.configBuffer = string(configData)

	a.configText.setLines(strings.Split(formatConfig(configData), "\n"))
}

// formatConfig indents a config that is JSON, and leaves one that is not as it is.
func formatConfig(configData []byte) string {
	var formatted any
	// A config.json that was saved by hand may begin with a byte order mark, which the JSON reader takes for an error.
	if err := json.Unmarshal(bytes.TrimPrefix(configData, []byte("\xef\xbb\xbf")), &formatted); err != nil {
		return string(configData)
	}
	prettyJSON, _ := json.MarshalIndent(formatted, "", "  ")
	return string(prettyJSON)
}

// watchConfigFile notices a config.json that something other than go-sing has
// put in place, changed or removed.
func (a *App) watchConfigFile() {
	configPath, err := a.configFetcher.ConfigPath()
	if err != nil {
		return
	}
	var size int64 = -1
	var modified time.Time
	for !a.closing.Load() {
		var nowSize int64 = -1
		var nowModified time.Time
		if info, err := os.Stat(configPath); err == nil {
			nowSize, nowModified = info.Size(), info.ModTime()
		}
		if nowSize != size || !nowModified.Equal(modified) {
			size, modified = nowSize, nowModified
			a.onUI(a.showSingBoxConfig)
		}
		time.Sleep(2 * time.Second)
	}
}

func (a *App) configExists() bool {
	configPath, err := a.configFetcher.ConfigPath()
	if err != nil {
		return false
	}

	_, err = os.Stat(configPath)
	return err == nil
}

func (a *App) handleCopyConfig() {
	if a.configBuffer == "" {
		return
	}

	a.window.Clipboard().SetContent(a.configBuffer)
}
