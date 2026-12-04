package config

import (
	"bufio"
	"os"
	"os/exec"
	"testing"
	"time"
)

// A helper process: holds the lock for a second (see TestLockHoldsAcrossProcesses).
func TestMain(m *testing.M) {
	if dir := os.Getenv("HOLD_LOCK_IN"); dir != "" {
		l := NewSharedLock(dir, ".meta.lock")
		l.Lock()
		os.Stdout.WriteString("held\n")
		time.Sleep(time.Second)
		l.Unlock()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func waitedFor(t *testing.T, holder *exec.Cmd, dir string) time.Duration {
	t.Helper()
	out, _ := holder.StdoutPipe()
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	defer holder.Wait()
	if line, _ := bufio.NewReader(out).ReadString('\n'); line != "held\n" {
		t.Fatalf("the helper said %q", line)
	}
	t0 := time.Now()
	l := NewSharedLock(dir, ".meta.lock")
	if err := l.Lock(); err != nil {
		t.Fatal(err)
	}
	l.Unlock()
	return time.Since(t0)
}

func TestLockHoldsAcrossProcesses(t *testing.T) {
	dir := t.TempDir()
	holder := exec.Command(os.Args[0], "-test.run=^$")
	holder.Env = append(os.Environ(), "HOLD_LOCK_IN="+dir)
	if w := waitedFor(t, holder, dir); w < 500*time.Millisecond {
		t.Errorf("took the lock after %v while another process held it", w)
	}
}
