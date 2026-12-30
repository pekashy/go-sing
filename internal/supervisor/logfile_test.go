package supervisor

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func logNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestLogFileKeepsTheEarlierSession(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logs", "sing-box.log")

	first, err := openLogFile(path)
	if err != nil {
		t.Fatal(err)
	}
	first.WriteLine("the first session")
	first.Close()

	second, err := openLogFile(path)
	if err != nil {
		t.Fatal(err)
	}
	second.WriteLine("the second session")
	second.Flush()
	defer second.Close()

	if now, _ := os.ReadFile(path); string(now) != "the second session\n" {
		t.Errorf("the log file holds %q, want the second session alone", now)
	}
	names := logNames(t, filepath.Dir(path))
	if len(names) != 2 {
		t.Fatalf("the log folder holds %v, want the log and the earlier one", names)
	}
	if earlier, _ := os.ReadFile(filepath.Join(filepath.Dir(path), names[1])); string(earlier) != "the first session\n" {
		t.Errorf("the earlier log %s holds %q", names[1], earlier)
	}
}

func TestLogFileWithoutLinesLeavesNoCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sing-box.log")
	for session := 0; session < 3; session++ {
		log, err := openLogFile(path)
		if err != nil {
			t.Fatal(err)
		}
		log.Close()
	}
	if names := logNames(t, filepath.Dir(path)); len(names) != 1 {
		t.Errorf("sessions that logged nothing left %v behind", names)
	}
}

func TestOldestLogsAreDropped(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sing-box.log")
	stamp := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < keptLogs+3; i++ {
		name := path + "." + stamp.Add(time.Duration(i)*time.Hour).Format("20060102_150405")
		if err := os.WriteFile(name, []byte(fmt.Sprint(i)), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// Something else in the folder that is not ours to remove.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0644); err != nil {
		t.Fatal(err)
	}

	log, err := openLogFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	names := strings.Join(logNames(t, dir), " ")
	for i := 0; i < keptLogs+3; i++ {
		name := "sing-box.log." + stamp.Add(time.Duration(i)*time.Hour).Format("20060102_150405")
		if kept := strings.Contains(names, name); kept != (i >= 3) {
			t.Errorf("%s: kept=%v; want the %d newest kept and the rest gone", name, kept, keptLogs)
		}
	}
	if !strings.Contains(names, "notes.txt") {
		t.Errorf("a file that is no log of ours was removed")
	}
}

func TestOutboxDropsTheOldestLines(t *testing.T) {
	lines := newOutbox()
	for i := 0; i < outboxCapacity+250; i++ {
		lines.add(fmt.Sprint(i))
	}

	batch, skipped, more := lines.take()
	if !more || skipped != 250 || len(batch) != outboxCapacity {
		t.Fatalf("took %d lines with %d skipped (more=%v); want %d lines with 250 skipped", len(batch), skipped, more, outboxCapacity)
	}
	if batch[0] != "250" || batch[len(batch)-1] != fmt.Sprint(outboxCapacity+249) {
		t.Errorf("the lines that are left run from %s to %s, want the newest ones", batch[0], batch[len(batch)-1])
	}

	lines.add("one more")
	lines.close()
	if batch, skipped, more := lines.take(); !more || skipped != 0 || len(batch) != 1 {
		t.Errorf("a line added before the close was not handed out: %v, %d, %v", batch, skipped, more)
	}
	if _, _, more := lines.take(); more {
		t.Errorf("a closed and empty outbox still promises lines")
	}
}

func TestOutboxWakesTheOneWhoWaits(t *testing.T) {
	lines := newOutbox()
	taken := make(chan []string)
	go func() {
		batch, _, _ := lines.take()
		taken <- batch
	}()
	time.Sleep(20 * time.Millisecond)
	lines.add("late")
	select {
	case batch := <-taken:
		if len(batch) != 1 || batch[0] != "late" {
			t.Errorf("took %v", batch)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a line that was added did not wake the reader")
	}
}

func TestOutboxWakesTheOneWhoWaitsWhenItCloses(t *testing.T) {
	lines := newOutbox()
	over := make(chan bool)
	go func() {
		_, _, more := lines.take()
		over <- more
	}()
	time.Sleep(20 * time.Millisecond)
	lines.close()
	select {
	case more := <-over:
		if more {
			t.Errorf("a closed outbox promises more lines")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the close did not wake the reader")
	}
}

func TestLogsOfOneSecondAreAllKept(t *testing.T) {
	defer func(clock func() time.Time) { now = clock }(now)
	now = func() time.Time { return time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC) }
	path := filepath.Join(t.TempDir(), "sing-box.log")

	for _, session := range []string{"first", "second", "third", "fourth"} {
		log, err := openLogFile(path)
		if err != nil {
			t.Fatal(err)
		}
		log.WriteLine("the " + session + " session")
		log.Close()
	}

	kept := map[string]string{}
	for _, name := range logNames(t, filepath.Dir(path)) {
		content, _ := os.ReadFile(filepath.Join(filepath.Dir(path), name))
		kept[name] = string(content)
	}
	want := map[string]string{
		"sing-box.log":                   "the fourth session\n",
		"sing-box.log.20260304_050607":   "the first session\n",
		"sing-box.log.20260304_050607_2": "the second session\n",
		"sing-box.log.20260304_050607_3": "the third session\n",
	}
	if fmt.Sprint(kept) != fmt.Sprint(want) {
		t.Errorf("the log folder holds %q, want %q", kept, want)
	}
}

func TestLogFileThatGrowsLargeIsStartedAnew(t *testing.T) {
	defer func(size int64) { maxLogSize = size }(maxLogSize)
	maxLogSize = 1000
	path := filepath.Join(t.TempDir(), "sing-box.log")
	log, err := openLogFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	line := strings.Repeat("x", 99)
	for i := 0; i < 25; i++ {
		log.WriteLine(line)
	}
	log.Flush()

	names := logNames(t, filepath.Dir(path))
	if len(names) < 2 {
		t.Fatalf("2500 bytes went into a log that is limited to 1000, and the folder holds only %v", names)
	}
	total := 0
	for _, name := range names {
		info, err := os.Stat(filepath.Join(filepath.Dir(path), name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() > maxLogSize+100 {
			t.Errorf("%s has %d bytes, more than the limit and a line", name, info.Size())
		}
		total += int(info.Size())
	}
	if total != 2500 {
		t.Errorf("the logs hold %d bytes together, want all 2500", total)
	}
}

// clock is a time that the test moves on by hand.
func clock(t *testing.T) func(time.Duration) {
	t.Helper()
	before := now
	t.Cleanup(func() { now = before })
	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	now = func() time.Time { return at }
	return func(later time.Duration) { at = at.Add(later) }
}

func TestLogFileCarriesOnAfterItCouldNotBeWritten(t *testing.T) {
	wait := clock(t)
	path := filepath.Join(t.TempDir(), "sing-box.log")
	log, err := openLogFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	log.WriteLine("before")
	log.Flush()

	// A handle that stops working is what a full disk or a vanished drive looks like to the writer.
	log.file.Close()
	log.WriteLine("lost")
	log.Flush()
	log.WriteLine("lost as well, as the file rests")
	wait(reopenDelay)
	log.WriteLine("after")
	log.Flush()

	content, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")
	if len(lines) != 3 || lines[0] != "before" || !strings.HasPrefix(lines[1], "[Lines are missing here") || lines[2] != "after" {
		t.Errorf("the log holds %q, want the line before, a note about the lost ones, and the line after", lines)
	}
}

func TestLogFileCarriesOnAfterARotationThatFailed(t *testing.T) {
	defer func(size int64) { maxLogSize = size }(maxLogSize)
	maxLogSize = 100
	wait := clock(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "sing-box.log")
	log, err := openLogFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	line := strings.Repeat("x", 99)
	log.WriteLine(line)
	log.WriteLine(line)
	log.Flush()

	// The new log cannot be opened, as on a full disk or while a backup program holds the folder.
	defer func(open func(string) (*os.File, error)) { openForAppend = open }(openForAppend)
	open := openForAppend
	openForAppend = func(string) (*os.File, error) { return nil, errors.New("refused by the test") }
	log.WriteLine("lost when the log was moved aside")
	wait(reopenDelay)
	log.WriteLine("lost as the log still cannot be opened")

	openForAppend = open
	wait(reopenDelay)
	log.WriteLine("after")
	log.Flush()

	content, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "[Lines are missing here") || !strings.Contains(lines[0], "refused by the test") || lines[1] != "after" {
		t.Errorf("the new log holds %q, want a note about the lost lines and the line after", lines)
	}
	names := logNames(t, dir)
	for _, name := range names {
		if content, _ := os.ReadFile(filepath.Join(dir, name)); strings.Contains(string(content), "lost") {
			t.Errorf("%s holds a line that go-sing could not have written:\n%s", name, content)
		}
	}
	if len(names) != 2 {
		t.Errorf("the folder holds %q, want the new log and the one that was moved aside", names)
	}
}
