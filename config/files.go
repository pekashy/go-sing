package config

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func (f *Fetcher) DataDir() (string, error) {
	dir := f.dir
	if dir == "" {
		execPath, err := os.Executable()
		if err != nil {
			return "", fmt.Errorf("failed to get executable path: %w", err)
		}
		dir = filepath.Join(filepath.Dir(execPath), GoSingDataDir)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("failed to create data directory: %w", err)
	}
	return dir, nil
}

func (f *Fetcher) GetConfigPath() (string, error) {
	dir, err := f.DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, SingBoxConfigFile), nil
}

// writeFileAtomically replaces a file in one step, so that a crash or a full
// disk leaves either the old content or the new, never a part.
func writeFileAtomically(path string, data []byte) error {
	temporary := path + ".tmp"
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = renameOver(temporary, path)
	}
	if err != nil {
		os.Remove(temporary)
	}
	return err
}

// renameOver retries for a moment: Windows refuses to replace a file that
// another program, a virus scanner for one, has open just then.
func renameOver(from, to string) error {
	var err error
	for attempt := 0; attempt < 10; attempt++ {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}
