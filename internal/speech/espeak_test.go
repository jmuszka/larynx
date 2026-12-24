package speech

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeRIFF is the smallest output that passes isWAV.
const fakeRIFF = `printf 'RIFFxxxxWAVEdata'`

// fakeEspeak writes a shell script standing in for espeak-ng to a temp dir
// and returns its path. `--version` is answered like the real binary; any
// other invocation runs body.
func fakeEspeak(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake espeak-ng is a shell script")
	}
	path := filepath.Join(t.TempDir(), "espeak-ng")
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then
	echo "eSpeak NG text-to-speech: 1.52.0  Data at: /usr/share/espeak-ng-data"
	exit 0
fi
` + body + "\n"
	require.NoError(t, os.WriteFile(path, []byte(script), 0o755))
	return path
}

func newFake(t *testing.T, body string, cfg Config) *Espeak {
	t.Helper()
	cfg.Path = fakeEspeak(t, body)
	e, err := New(cfg)
	require.NoError(t, err)
	return e
}

func TestNew(t *testing.T) {
	t.Run("missing binary", func(t *testing.T) {
		_, err := New(Config{Path: filepath.Join(t.TempDir(), "no-such-espeak-ng")})
		assert.ErrorIs(t, err, ErrUnavailable)
	})
	t.Run("missing on PATH", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		_, err := New(Config{})
		assert.ErrorIs(t, err, ErrUnavailable)
	})
	t.Run("version fails", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "espeak-ng")
		require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0o755))
		_, err := New(Config{Path: path})
		assert.ErrorIs(t, err, ErrUnavailable)
	})
	t.Run("defaults and version", func(t *testing.T) {
		e := newFake(t, fakeRIFF, Config{})
		assert.Equal(t, "1.52.0", e.Version())
		assert.Equal(t, defaultTimeout, e.timeout)
		assert.Equal(t, defaultMaxOutputBytes, e.maxOutput)
		assert.Equal(t, runtime.NumCPU(), cap(e.sem))
	})
}

func TestParseVersion(t *testing.T) {
	assert.Equal(t, "1.51", parseVersion("eSpeak NG text-to-speech: 1.51  Data at: /usr/lib/x86_64-linux-gnu/espeak-ng-data\n"))
	assert.Equal(t, "something else", parseVersion("  something else\nmore\n"))
}

func TestSynthesizeRejectsInput(t *testing.T) {
	// The fake records any run, so we can tell nothing was executed.
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	e := newFake(t, `touch '`+marker+`'; `+fakeRIFF, Config{})

	for name, tc := range map[string]struct{ text, voice string }{
		"empty text":      {"", "fr"},
		"blank text":      {" \n\t", "fr"},
		"unknown voice":   {"chien", "xx"},
		"russian":         {"собака", "ru"},
		"option as voice": {"chien", "--help"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.Synthesize(context.Background(), tc.text, tc.voice)
			assert.ErrorIs(t, err, ErrInvalidInput)
		})
	}
	assert.NoFileExists(t, marker)
}

func TestSynthesize(t *testing.T) {
	ctx := context.Background()

	t.Run("valid RIFF, text on stdin", func(t *testing.T) {
		dir := t.TempDir()
		args, stdin := filepath.Join(dir, "args"), filepath.Join(dir, "stdin")
		e := newFake(t, `echo "$@" > '`+args+`'; cat > '`+stdin+`'; `+fakeRIFF, Config{})

		audio, err := e.Synthesize(ctx, "--help", "fr")
		require.NoError(t, err)
		assert.Equal(t, "RIFFxxxxWAVEdata", string(audio))

		gotArgs, err := os.ReadFile(args)
		require.NoError(t, err)
		assert.Equal(t, "-v fr --stdout\n", string(gotArgs))
		gotStdin, err := os.ReadFile(stdin)
		require.NoError(t, err)
		assert.Equal(t, "--help", string(gotStdin))
	})

	failures := map[string]struct {
		body string
		want string
	}{
		"stderr with exit 0": {
			body: fakeRIFF + `; echo "Can't read dictionary file: '/usr/share/espeak-ng-data/fr_dict'" >&2`,
			want: "dictionary",
		},
		"non-zero exit": {body: fakeRIFF + "; exit 3", want: "exit status 3"},
		"empty output":  {body: "exit 0", want: "empty output"},
		"non-RIFF":      {body: "printf 'hello, not a wav file'", want: "not a RIFF/WAVE"},
		"RIFF not WAVE": {body: "printf 'RIFFxxxxAVI LIST'", want: "not a RIFF/WAVE"},
		"too large":     {body: fakeRIFF + "; head -c 4096 /dev/zero", want: "exceeds 1024 bytes"},
	}
	for name, tc := range failures {
		t.Run(name, func(t *testing.T) {
			e := newFake(t, tc.body, Config{MaxOutputBytes: 1024})
			audio, err := e.Synthesize(ctx, "chien", "fr")
			assert.ErrorIs(t, err, ErrSynthesis)
			assert.ErrorContains(t, err, tc.want)
			assert.Nil(t, audio)
		})
	}

	t.Run("output exactly at cap", func(t *testing.T) {
		e := newFake(t, fakeRIFF, Config{MaxOutputBytes: len("RIFFxxxxWAVEdata")})
		_, err := e.Synthesize(ctx, "chien", "fr")
		assert.NoError(t, err)
	})

	t.Run("timeout", func(t *testing.T) {
		// Not `exec sleep`: the orphaned sleep keeps stdout open, which
		// exercises WaitDelay as well.
		e := newFake(t, "sleep 10; "+fakeRIFF, Config{Timeout: 200 * time.Millisecond})
		start := time.Now()
		_, err := e.Synthesize(ctx, "chien", "fr")
		assert.ErrorIs(t, err, ErrTimeout)
		assert.NotErrorIs(t, err, ErrSynthesis)
		assert.Less(t, time.Since(start), 5*time.Second)
	})

	t.Run("caller cancels", func(t *testing.T) {
		e := newFake(t, "exec sleep 10", Config{})
		ctx, cancel := context.WithCancel(ctx)
		time.AfterFunc(100*time.Millisecond, cancel)
		_, err := e.Synthesize(ctx, "chien", "fr")
		assert.ErrorIs(t, err, context.Canceled)
		assert.ErrorIs(t, err, ErrSynthesis)
	})
}

func TestSynthesizeMaxProcs(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "lock")
	overlap := filepath.Join(dir, "overlap")
	runs := filepath.Join(dir, "runs")
	// mkdir is atomic, so it fails if another fake is running.
	body := `if ! mkdir '` + lock + `' 2>/dev/null; then echo overlap >> '` + overlap + `'; fi
echo run >> '` + runs + `'
sleep 0.1
rmdir '` + lock + `' 2>/dev/null
` + fakeRIFF
	e := newFake(t, body, Config{MaxProcs: 1})

	const calls = 6
	var wg sync.WaitGroup
	errs := make([]error, calls)
	for i := range calls {
		wg.Go(func() {
			_, errs[i] = e.Synthesize(context.Background(), "chien", "fr")
		})
	}
	wg.Wait()

	for _, err := range errs {
		assert.NoError(t, err)
	}
	assert.NoFileExists(t, overlap, "more than one espeak-ng process ran at once")
	assert.Equal(t, calls, countLines(t, runs))
	assert.Empty(t, e.sem, "slots leaked")
}

func TestSynthesizeBusy(t *testing.T) {
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	runs := filepath.Join(dir, "runs")
	release := filepath.Join(dir, "release")
	// The first run holds the only slot until the test creates `release`.
	body := `echo run >> '` + runs + `'
touch '` + started + `'
i=0
while [ ! -e '` + release + `' ] && [ $i -lt 100 ]; do sleep 0.05; i=$((i+1)); done
` + fakeRIFF
	e := newFake(t, body, Config{MaxProcs: 1})

	first := make(chan error, 1)
	go func() {
		_, err := e.Synthesize(context.Background(), "chien", "fr")
		first <- err
	}()
	require.Eventually(t, func() bool {
		_, err := os.Stat(started)
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)

	t.Run("ctx expires while waiting", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		_, err := e.Synthesize(ctx, "chien", "fr")
		assert.ErrorIs(t, err, ErrBusy)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	})
	t.Run("already cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := e.Synthesize(ctx, "chien", "fr")
		assert.ErrorIs(t, err, ErrBusy)
	})
	assert.Equal(t, 1, countLines(t, runs), "a waiting call started a process")

	require.NoError(t, os.WriteFile(release, nil, 0o644))
	require.NoError(t, <-first)

	// The slot is free again.
	_, err := e.Synthesize(context.Background(), "chien", "fr")
	assert.NoError(t, err)
	assert.Empty(t, e.sem)
}

func TestSynthesizeReleasesSlotOnError(t *testing.T) {
	e := newFake(t, `echo boom >&2`, Config{MaxProcs: 1, Timeout: time.Second})
	for range 3 {
		_, err := e.Synthesize(context.Background(), "chien", "fr")
		assert.ErrorIs(t, err, ErrSynthesis)
	}
	assert.Empty(t, e.sem, "slots leaked")

	timeout := newFake(t, "exec sleep 10", Config{MaxProcs: 1, Timeout: 100 * time.Millisecond})
	for range 2 {
		_, err := timeout.Synthesize(context.Background(), "chien", "fr")
		assert.ErrorIs(t, err, ErrTimeout)
	}
	assert.Empty(t, timeout.sem, "slots leaked")
}

func TestErrorsAreDistinct(t *testing.T) {
	sentinels := []error{ErrUnavailable, ErrTimeout, ErrSynthesis, ErrInvalidInput, ErrBusy}
	for i, a := range sentinels {
		for j, b := range sentinels {
			if i != j {
				assert.False(t, errors.Is(a, b), "%v is %v", a, b)
			}
		}
	}
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	require.NoError(t, err)
	return strings.Count(string(b), "\n")
}
