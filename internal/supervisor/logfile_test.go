package supervisor

import (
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
