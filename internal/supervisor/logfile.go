package supervisor

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const keptLogs = 5

var (
	maxLogSize int64 = 10 << 20
	now              = time.Now
)

// logFile is logs\sing-box.log, started anew for every VPN session and when it
// grows past maxLogSize; keptLogs earlier ones stay, under names that end in a timestamp.
type logFile struct {
	path string

	mutex  sync.Mutex
	file   *os.File
	writer *bufio.Writer
	size   int64
}

func openLogFile(path string) (*logFile, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, err
	}
	log := &logFile{path: path}
	return log, log.startAnew()
}

func (l *logFile) startAnew() error {
	if l.file != nil {
		l.writer.Flush()
		l.file.Close()
		l.file = nil
	}
	if info, err := os.Stat(l.path); err == nil && info.Size() > 0 {
		os.Rename(l.path, l.archiveName())
	}
	l.dropOldest()

	// Appending keeps the lines apart if a supervisor that is on its way out still writes.
	file, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	l.file, l.writer, l.size = file, bufio.NewWriter(file), 0
	return nil
}

// archiveName avoids the name of an earlier log of the same second, which the rename would replace.
func (l *logFile) archiveName() string {
	stamped := l.path + "." + now().Format("20060102_150405")
	name := stamped
	for n := 2; n < 1000; n++ {
		if _, err := os.Stat(name); err != nil {
			break
		}
		name = fmt.Sprintf("%s_%d", stamped, n)
	}
	return name
}

func (l *logFile) dropOldest() {
	entries, err := os.ReadDir(filepath.Dir(l.path))
	if err != nil {
		return
	}
	prefix := filepath.Base(l.path) + "."
	var earlier []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) && !entry.IsDir() {
			earlier = append(earlier, entry.Name())
		}
	}
	// The timestamps in the names sort like the times they stand for.
	sort.Strings(earlier)
	for len(earlier) > keptLogs {
		os.Remove(filepath.Join(filepath.Dir(l.path), earlier[0]))
		earlier = earlier[1:]
	}
}

func (l *logFile) WriteLine(line string) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if l.file == nil {
		return
	}
	if l.size > maxLogSize && l.startAnew() != nil {
		return
	}
	written, _ := l.writer.WriteString(line)
	l.writer.WriteByte('\n')
	l.size += int64(written) + 1
}

func (l *logFile) Flush() {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if l.file != nil {
		l.writer.Flush()
	}
}

func (l *logFile) Close() {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if l.file != nil {
		l.writer.Flush()
		l.file.Close()
		l.file = nil
	}
}
