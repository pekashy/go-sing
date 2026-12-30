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
	// reopenDelay is how long a log file that could not be written rests before go-sing opens it again.
	reopenDelay = time.Second
	// openForAppend opens the log file; a test makes it fail. Appending keeps the lines apart if a supervisor that
	// is on its way out still writes.
	openForAppend = func(path string) (*os.File, error) {
		return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	}
)

type logFile struct {
	path string

	mutex  sync.Mutex
	file   *os.File
	writer *bufio.Writer
	size   int64
	closed bool
	// failure is why the file could not be written, until a line is written again; the lines between are lost.
	failure  error
	reopenAt time.Time
	// onNewFile is called for each file that takes the place of the one before, if it is set.
	onNewFile func() error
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

	file, err := openForAppend(l.path)
	if err != nil {
		return err
	}
	l.file, l.writer, l.size = file, bufio.NewWriter(file), 0
	if l.onNewFile != nil {
		l.onNewFile()
	}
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

// WriteLine carries on after a line that could not be written, as on a full disk: the file is opened again a moment
// later, and a note in it says where lines are missing.
func (l *logFile) WriteLine(line string) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if l.closed {
		return
	}
	if l.file != nil && l.size > maxLogSize {
		if err := l.startAnew(); err != nil {
			l.fail(err)
		}
	}
	if l.file == nil && !l.reopen() {
		return
	}
	if l.failure != nil {
		note := fmt.Sprintf("[Lines are missing here: go-sing could not write to this file (%v)]", l.failure)
		l.failure = nil
		if !l.write(note) {
			return
		}
	}
	l.write(line)
}

func (l *logFile) write(line string) bool {
	written, err := l.writer.WriteString(line)
	if err == nil {
		err = l.writer.WriteByte('\n')
	}
	if err != nil {
		l.fail(err)
		return false
	}
	l.size += int64(written) + 1
	return true
}

// fail lets go of a file that could not be written: a writer that failed once refuses everything after.
func (l *logFile) fail(err error) {
	if l.failure == nil {
		l.failure = err
	}
	if l.file != nil {
		l.file.Close()
		l.file = nil
	}
	l.reopenAt = now().Add(reopenDelay)
}

func (l *logFile) reopen() bool {
	if now().Before(l.reopenAt) {
		return false
	}
	file, err := openForAppend(l.path)
	if err != nil {
		l.fail(err)
		return false
	}
	l.file, l.writer, l.size = file, bufio.NewWriter(file), 0
	if info, err := file.Stat(); err == nil {
		l.size = info.Size()
	}
	if l.onNewFile != nil {
		l.onNewFile()
	}
	return true
}

func (l *logFile) Flush() {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if l.file != nil {
		if err := l.writer.Flush(); err != nil {
			l.fail(err)
		}
	}
}

func (l *logFile) Close() {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.closed = true
	if l.file != nil {
		l.writer.Flush()
		l.file.Close()
		l.file = nil
	}
}
