// Package recpt1 wraps the recpt1 command.
package recpt1

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ErrCannotTune is returned when recpt1 could not lock on the channel
// (no signal, wrong tuner type, ...).
var ErrCannotTune = errors.New("recpt1: cannot tune to the specified channel")

// ErrDeviceBusy is returned when the device is already opened by someone else.
var ErrDeviceBusy = errors.New("recpt1: device busy")

type Options struct {
	Device  string // e.g. /dev/pt3video2 (required: the app decides the tuner)
	Channel string // recpt1 channel, e.g. "27", "BS15_0", "CS2"
	SIDs    []int  // --sid; empty = all services
	B25     bool   // --b25 (B-CAS descramble)
	Strip   bool   // --strip (null packet removal; needs B25)
	// Duration 0 means record until ctx is cancelled (recpt1 rectime "-").
	Duration time.Duration
	Output   string // destination file, or "-" to write the TS to Stdout
	// Stdout receives the TS when Output is "-". An *os.File is handed to
	// recpt1 directly (no copying), e.g. a file opened with O_APPEND.
	Stdout io.Writer
}

type Runner struct {
	Path   string
	Logger *slog.Logger
	// StopGrace is how long to wait after SIGTERM before SIGKILL.
	StopGrace time.Duration
}

func (r Runner) logger() *slog.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return slog.Default()
}

// Args builds the recpt1 argument list for o.
func Args(o Options) ([]string, error) {
	if o.Device == "" || o.Channel == "" || o.Output == "" {
		return nil, fmt.Errorf("recpt1: device, channel and output are required")
	}
	if o.Output == "-" && o.Stdout == nil {
		return nil, fmt.Errorf("recpt1: output \"-\" needs Stdout")
	}
	var a []string
	if o.B25 {
		a = append(a, "--b25")
		if o.Strip {
			a = append(a, "--strip")
		}
	}
	if len(o.SIDs) > 0 {
		s := make([]string, len(o.SIDs))
		for i, id := range o.SIDs {
			s[i] = strconv.Itoa(id)
		}
		a = append(a, "--sid", strings.Join(s, ","))
	}
	a = append(a, "--device", o.Device, o.Channel)
	if o.Duration <= 0 {
		a = append(a, "-")
	} else {
		a = append(a, strconv.Itoa(int(math.Ceil(o.Duration.Seconds()))))
	}
	a = append(a, o.Output)
	return a, nil
}

// Record runs recpt1 and blocks until it exits.
//
// Cancelling ctx sends SIGTERM so recpt1 can flush and close the file,
// then SIGKILL after StopGrace. When the run ended because of ctx,
// the returned error wraps context.Cause(ctx).
func (r Runner) Record(ctx context.Context, o Options) error {
	args, err := Args(o)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, r.Path, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = r.StopGrace
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = 10 * time.Second
	}
	var stderr tailBuffer
	cmd.Stderr = &stderr
	if o.Output == "-" {
		cmd.Stdout = o.Stdout
	}

	log := r.logger().With("device", o.Device, "channel", o.Channel, "output", o.Output)
	log.Debug("recpt1 start", "args", args)
	start := time.Now()
	runErr := cmd.Run()
	log.Debug("recpt1 exit", "elapsed", time.Since(start).Round(time.Millisecond), "err", runErr)

	if ctx.Err() != nil {
		return fmt.Errorf("recpt1 stopped: %w", context.Cause(ctx))
	}
	return classify(runErr, stderr.String())
}

func classify(runErr error, stderr string) error {
	switch {
	case strings.Contains(stderr, "Cannot tune"):
		return ErrCannotTune
	case strings.Contains(stderr, "Device or resource busy"), strings.Contains(stderr, "Cannot open tuner device"):
		return fmt.Errorf("%w: %s", ErrDeviceBusy, lastLine(stderr))
	case runErr != nil:
		return fmt.Errorf("recpt1: %w: %s", runErr, lastLine(stderr))
	}
	return nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// tailBuffer keeps only the last 8KiB written to it.
type tailBuffer struct{ b []byte }

const tailMax = 8 << 10

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > tailMax {
		t.b = append(t.b[:0], t.b[len(t.b)-tailMax:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.b) }
