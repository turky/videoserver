package recpt1

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestArgs(t *testing.T) {
	tests := []struct {
		name string
		o    Options
		want string
	}{
		{"epg", Options{Device: "/dev/pt3video2", Channel: "27", Duration: 60 * time.Second, Output: "a.ts"},
			"--device /dev/pt3video2 27 60 a.ts"},
		{"record", Options{Device: "/dev/pt3video0", Channel: "BS15_0", SIDs: []int{101}, B25: true, Strip: true,
			Duration: 1500 * time.Millisecond, Output: "b.ts"},
			"--b25 --strip --sid 101 --device /dev/pt3video0 BS15_0 2 b.ts"},
		{"indefinite", Options{Device: "d", Channel: "27", SIDs: []int{1024, 1025}, Strip: true, Output: "c.ts"},
			"--sid 1024,1025 --device d 27 - c.ts"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, err := Args(tt.o)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(a, " "); got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
	if _, err := Args(Options{Channel: "27", Output: "x"}); err == nil {
		t.Error("missing device should fail")
	}
}

// fakeRecpt1 writes a shell script that mimics recpt1 behaviour.
func fakeRecpt1(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "recpt1")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRecordSuccess(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	bin := fakeRecpt1(t, `echo "$@" > `+argsFile+`; for a; do out=$a; done; echo data > "$out"`)
	out := filepath.Join(dir, "out.ts")
	r := Runner{Path: bin}
	err := r.Record(context.Background(), Options{Device: "d", Channel: "27", Duration: time.Second, Output: out})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); err != nil {
		t.Error(err)
	}
	b, _ := os.ReadFile(argsFile)
	if got := strings.Fields(string(b)); !slices.Equal(got, []string{"--device", "d", "27", "1", out}) {
		t.Errorf("args = %v", got)
	}
}

func TestRecordCannotTune(t *testing.T) {
	bin := fakeRecpt1(t, `echo "Cannot tune to the specified channel: /dev/pt3video2" >&2; exit 1`)
	err := Runner{Path: bin}.Record(context.Background(), Options{Device: "d", Channel: "13", Duration: time.Second, Output: "x"})
	if !errors.Is(err, ErrCannotTune) {
		t.Errorf("err = %v, want ErrCannotTune", err)
	}
}

func TestRecordOtherFailure(t *testing.T) {
	bin := fakeRecpt1(t, `echo "boom" >&2; exit 3`)
	err := Runner{Path: bin}.Record(context.Background(), Options{Device: "d", Channel: "27", Duration: time.Second, Output: "x"})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %v", err)
	}
}

func TestRecordCancelSendsSIGTERM(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "terminated")
	// Traps SIGTERM like recpt1 does, records that it got it, then exits.
	bin := fakeRecpt1(t, `trap 'touch `+marker+`; exit 0' TERM; while :; do sleep 0.05; done`)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Runner{Path: bin, StopGrace: 2 * time.Second}.Record(ctx, Options{Device: "d", Channel: "27", Output: "x"})
	}()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Record did not return after cancel")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("process did not receive SIGTERM")
	}
}
