package speech

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRealEspeakAllVoices synthesizes a word with every voice in the table
// using the real espeak-ng. It is skipped if espeak-ng is not on PATH.
//
// The voice table is verified against Alpine's espeak-ng 1.52.0, the one in
// the Docker image, whose build also speaks every voice and fails on any
// problem. Other hosts, such as the Ubuntu CI runner (espeak-ng 1.51), package
// espeak-ng differently: some voices are missing, and some print warnings like
// "Full dictionary is not installed for 'be'" while still producing audio.
// Those host-specific gaps are skipped with a message naming the voice and the
// reason, and summarised at the end, instead of failing CI for something the
// image doesn't have. Anything else (no audio, bad exit, non-WAV) fails.
//
// Set SPEECH_STRICT_VOICES=1 to turn those skips into failures, e.g. when
// running against the image's Alpine espeak-ng.
func TestRealEspeakAllVoices(t *testing.T) {
	if _, err := exec.LookPath("espeak-ng"); err != nil {
		t.Skip("espeak-ng not on PATH")
	}
	e, err := New(Config{})
	require.NoError(t, err)
	t.Logf("espeak-ng %s at %s", e.Version(), e.path)

	listed := listedVoices(t, e.path)
	strict := os.Getenv("SPEECH_STRICT_VOICES") == "1"

	var gaps []string
	hostGap := func(t *testing.T, voice, lang, reason string) {
		t.Helper()
		msg := fmt.Sprintf("voice %s (%s): %s with espeak-ng %s on this host", voice, lang, reason, e.Version())
		if strict {
			t.Fatal(msg)
		}
		gaps = append(gaps, msg)
		t.Skip(msg + "; the Docker build verifies it against Alpine's espeak-ng")
	}

	for _, lang := range Languages() {
		voice, ok := VoiceFor(lang)
		require.True(t, ok)
		t.Run(lang, func(t *testing.T) {
			if !listed[strings.ToLower(voice)] {
				hostGap(t, voice, lang, "not provided")
			}
			audio, err := e.Synthesize(context.Background(), "test", voice)
			if err != nil {
				if warning, ok := warnsButSpeaks(e.path, voice); ok {
					hostGap(t, voice, lang, fmt.Sprintf("speaks but warns %q", warning))
				}
			}
			require.NoError(t, err)
			assert.True(t, isWAV(audio))
			assert.Greater(t, len(audio), 44, "WAV has no samples")
		})
	}
	if len(gaps) > 0 {
		t.Logf("%d of %d voices skipped because of this host's espeak-ng:\n  %s",
			len(gaps), len(Languages()), strings.Join(gaps, "\n  "))
	}
}

// warnsButSpeaks runs espeak-ng directly and reports whether the voice exits 0
// with a valid WAV but also writes to stderr, returning that stderr. Larynx
// rejects such output, but it means the host's espeak-ng packaging differs
// rather than that the voice is broken.
func warnsButSpeaks(bin, voice string) (string, bool) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(bin, "-v", voice, "--stdout")
	cmd.Stdin = strings.NewReader("test")
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil || !isWAV(stdout.Bytes()) || stderr.Len() == 0 {
		return "", false
	}
	return strings.TrimSpace(stderr.String()), true
}

var otherLanguage = regexp.MustCompile(`\(([^\s()]+) \d+\)`)

// listedVoices returns the lower-cased names espeak-ng accepts for -v
// according to `espeak-ng --voices`: language codes (including the "Other
// Languages" column) and voice file names.
func listedVoices(t *testing.T, bin string) map[string]bool {
	t.Helper()
	out, err := exec.Command(bin, "--voices").Output()
	require.NoError(t, err)

	names := map[string]bool{}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for _, line := range lines[1:] { // skip header
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		names[strings.ToLower(fields[1])] = true // Language
		file := strings.ToLower(fields[4])
		names[file] = true
		names[path.Base(file)] = true
		for _, m := range otherLanguage.FindAllStringSubmatch(line, -1) { // "(en 2)(en-gb 3)"
			names[strings.ToLower(m[1])] = true
		}
	}
	return names
}
