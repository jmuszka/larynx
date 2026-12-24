// Package speech synthesizes speech audio by shelling out to the espeak-ng CLI.
package speech

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

var (
	// ErrUnavailable means the espeak-ng binary could not be found or run.
	ErrUnavailable = errors.New("speech: espeak-ng unavailable")
	// ErrTimeout means synthesis did not finish before its deadline.
	ErrTimeout = errors.New("speech: synthesis timed out")
	// ErrSynthesis means espeak-ng ran but did not produce usable audio.
	ErrSynthesis = errors.New("speech: synthesis failed")
	// ErrInvalidInput means the text or voice was rejected before running
	// espeak-ng (empty text, or a voice not in the voice table).
	ErrInvalidInput = errors.New("speech: invalid input")
	// ErrBusy means every espeak-ng slot stayed in use until ctx was done or
	// the wait timed out. No process was started.
	ErrBusy = errors.New("speech: too many concurrent syntheses")
)

const (
	defaultPath           = "espeak-ng"
	defaultTimeout        = 5 * time.Second
	defaultMaxOutputBytes = 1 << 20 // 1 MiB

	// versionTimeout bounds the `espeak-ng --version` probe in New.
	versionTimeout = 5 * time.Second
	// waitDelay bounds how long Wait blocks on output pipes after the process
	// is killed, in case a child process inherited them.
	waitDelay = time.Second
	// maxStderrBytes caps how much stderr is kept for error messages.
	maxStderrBytes = 4 << 10
)

// Synthesizer turns text into audio for a given voice.
type Synthesizer interface {
	Synthesize(ctx context.Context, text, voice string) ([]byte, error)
}

// Config configures an Espeak synthesizer. Zero values select the defaults.
type Config struct {
	// Path is the espeak-ng binary, resolved with exec.LookPath.
	// Default "espeak-ng".
	Path string
	// Timeout bounds a single synthesis. Default 5s.
	Timeout time.Duration
	// MaxOutputBytes caps the size of the WAV output. Default 1 MiB.
	MaxOutputBytes int
	// MaxProcs caps how many espeak-ng processes run at once.
	// Default runtime.NumCPU().
	MaxProcs int
}

// Espeak is a Synthesizer backed by the espeak-ng CLI. Text is always passed
// on stdin, never as an argument, so it can't be parsed as a CLI option.
type Espeak struct {
	path      string
	version   string
	timeout   time.Duration
	maxOutput int
	// sem holds one token per running espeak-ng process.
	sem chan struct{}
}

var _ Synthesizer = (*Espeak)(nil)

// New resolves the espeak-ng binary and reads its version. It returns an error
// wrapping ErrUnavailable if the binary is missing or `--version` fails.
func New(cfg Config) (*Espeak, error) {
	if cfg.Path == "" {
		cfg.Path = defaultPath
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}
	if cfg.MaxOutputBytes <= 0 {
		cfg.MaxOutputBytes = defaultMaxOutputBytes
	}
	if cfg.MaxProcs <= 0 {
		cfg.MaxProcs = runtime.NumCPU()
	}

	path, err := exec.LookPath(cfg.Path)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), versionTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return nil, fmt.Errorf("%w: %s --version: %w", ErrUnavailable, path, err)
	}

	return &Espeak{
		path:      path,
		version:   parseVersion(string(out)),
		timeout:   cfg.Timeout,
		maxOutput: cfg.MaxOutputBytes,
		sem:       make(chan struct{}, cfg.MaxProcs),
	}, nil
}

// parseVersion extracts "1.52.0" from output such as
// "eSpeak NG text-to-speech: 1.52.0  Data at: /usr/share/espeak-ng-data".
// If the format is unrecognised it returns the trimmed first line.
func parseVersion(out string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	if _, rest, ok := strings.Cut(line, "text-to-speech:"); ok {
		if fields := strings.Fields(rest); len(fields) > 0 {
			return fields[0]
		}
	}
	return strings.TrimSpace(line)
}

// Version returns the espeak-ng version reported by `--version`.
func (e *Espeak) Version() string {
	return e.version
}

// Synthesize speaks text with the given espeak-ng voice and returns a WAV
// file. The voice must be one from the voice table (see VoiceFor).
//
// Any stderr output is treated as failure, because espeak-ng exits 0 even when
// it can't read a voice's dictionary.
//
// At most Config.MaxProcs processes run at once. Waiting for a slot is bounded
// by ctx and by Config.Timeout; if either ends first, Synthesize returns an
// error wrapping ErrBusy without starting a process. The run itself then gets
// its own Config.Timeout, still bounded by ctx.
func (e *Espeak) Synthesize(ctx context.Context, text, voice string) ([]byte, error) {
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("%w: empty text", ErrInvalidInput)
	}
	if !isKnownVoice(voice) {
		return nil, fmt.Errorf("%w: unknown voice %q", ErrInvalidInput, voice)
	}

	release, err := e.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return e.run(ctx, text, voice)
}

// acquire takes a process slot, waiting at most Config.Timeout and never past
// ctx. The returned release func must be called exactly once; it is deferred
// by the caller so the slot is returned on every path, including panics.
func (e *Espeak) acquire(ctx context.Context) (release func(), err error) {
	waitCtx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()

	select {
	case e.sem <- struct{}{}:
	case <-waitCtx.Done():
		return nil, fmt.Errorf("%w: waited for a free slot: %w", ErrBusy, waitCtx.Err())
	}
	// The slot may have been won in a race with cancellation; don't start a
	// process for a caller that has already gone away.
	if err := ctx.Err(); err != nil {
		<-e.sem
		return nil, fmt.Errorf("%w: %w", ErrBusy, err)
	}
	return func() { <-e.sem }, nil
}

// run executes espeak-ng once and validates its output.
func (e *Espeak) run(ctx context.Context, text, voice string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()

	stdout := &cappedBuffer{max: e.maxOutput}
	stderr := &cappedBuffer{max: maxStderrBytes}
	cmd := exec.CommandContext(ctx, e.path, "-v", voice, "--stdout")
	cmd.Stdin = strings.NewReader(text)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = waitDelay

	err := cmd.Run()

	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return nil, fmt.Errorf("%w: voice %q after %s: %w", ErrTimeout, voice, e.timeout, ctxErr)
		}
		return nil, fmt.Errorf("%w: voice %q: %w", ErrSynthesis, voice, ctxErr)
	}
	if stdout.overflow {
		return nil, fmt.Errorf("%w: voice %q: output exceeds %d bytes", ErrSynthesis, voice, e.maxOutput)
	}
	if err != nil {
		var execErr *exec.Error
		if errors.As(err, &execErr) {
			return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return nil, fmt.Errorf("%w: voice %q: %w: %s", ErrSynthesis, voice, err, stderrText(stderr))
	}
	if stderr.Len() > 0 || stderr.overflow {
		return nil, fmt.Errorf("%w: voice %q: stderr: %s", ErrSynthesis, voice, stderrText(stderr))
	}

	audio := stdout.Bytes()
	if len(audio) == 0 {
		return nil, fmt.Errorf("%w: voice %q: empty output", ErrSynthesis, voice)
	}
	if !isWAV(audio) {
		return nil, fmt.Errorf("%w: voice %q: output is not a RIFF/WAVE file", ErrSynthesis, voice)
	}
	return audio, nil
}

// isWAV reports whether b starts with a RIFF/WAVE header.
func isWAV(b []byte) bool {
	return len(b) >= 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WAVE"
}

func stderrText(b *cappedBuffer) string {
	s := strings.TrimSpace(b.String())
	if b.overflow {
		s += " [truncated]"
	}
	return s
}

// cappedBuffer is an io.Writer that keeps at most max bytes. Once a write would
// exceed the cap it records the overflow and fails, which stops exec from
// copying further output (espeak-ng then gets EPIPE/SIGPIPE). The buffer is a
// named field rather than embedded so bytes.Buffer.ReadFrom isn't promoted:
// io.Copy would use it and bypass the cap.
type cappedBuffer struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

var errOutputTooLarge = errors.New("output too large")

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); len(p) > room {
		b.overflow = true
		if room > 0 {
			b.buf.Write(p[:room])
		}
		return 0, errOutputTooLarge
	}
	return b.buf.Write(p)
}

func (b *cappedBuffer) Len() int       { return b.buf.Len() }
func (b *cappedBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *cappedBuffer) String() string { return b.buf.String() }
