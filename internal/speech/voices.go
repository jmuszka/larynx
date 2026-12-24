package speech

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"
)

// voicesTSV is the voice table shared with the Dockerfile, which uses its dict
// column to decide which espeak-ng dictionaries to keep in the image.
//
//go:embed voices.tsv
var voicesTSV string

// voiceEntry is one row of voices.tsv.
type voiceEntry struct {
	Language string // language name as used in the graph
	Voice    string // espeak-ng voice passed to -v
	Dict     string // dictionary file stem the voice needs (e.g. "en" for en_dict)
}

var (
	voiceByLanguage map[string]string
	knownVoices     map[string]struct{}
	languages       []string
)

func init() {
	entries, err := parseVoices(voicesTSV)
	if err != nil {
		panic(fmt.Sprintf("speech: embedded voices.tsv: %v", err))
	}
	voiceByLanguage = make(map[string]string, len(entries))
	knownVoices = make(map[string]struct{}, len(entries))
	languages = make([]string, 0, len(entries))
	for _, e := range entries {
		voiceByLanguage[e.Language] = e.Voice
		knownVoices[e.Voice] = struct{}{}
		languages = append(languages, e.Language)
	}
	slices.Sort(languages)
}

// parseVoices parses the tab-separated voice table: a "language voice dict"
// header followed by one row per language. Every column must be non-empty and
// language names must be unique.
func parseVoices(data string) ([]voiceEntry, error) {
	lines := strings.Split(strings.TrimRight(data, "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "language\tvoice\tdict" {
		return nil, fmt.Errorf("missing or unexpected header")
	}

	seen := make(map[string]bool, len(lines)-1)
	entries := make([]voiceEntry, 0, len(lines)-1)
	for i, line := range lines[1:] {
		lineNo := i + 2
		cols := strings.Split(strings.TrimSuffix(line, "\r"), "\t")
		if len(cols) != 3 {
			return nil, fmt.Errorf("line %d: want 3 columns, got %d", lineNo, len(cols))
		}
		e := voiceEntry{Language: cols[0], Voice: cols[1], Dict: cols[2]}
		if e.Language == "" || e.Voice == "" || e.Dict == "" {
			return nil, fmt.Errorf("line %d: empty column", lineNo)
		}
		if seen[e.Language] {
			return nil, fmt.Errorf("line %d: duplicate language %q", lineNo, e.Language)
		}
		seen[e.Language] = true
		entries = append(entries, e)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("no voices")
	}
	return entries, nil
}

// VoiceFor returns the espeak-ng voice for a language name as used in the
// graph (e.g. "Serbo-Croatian"). ok is false if the language has no voice.
func VoiceFor(language string) (voice string, ok bool) {
	voice, ok = voiceByLanguage[language]
	return voice, ok
}

// Languages returns the sorted names of every language that has a voice. The
// returned slice is a copy and may be modified by the caller.
func Languages() []string {
	return slices.Clone(languages)
}

// isKnownVoice reports whether voice appears in the voice table.
func isKnownVoice(voice string) bool {
	_, ok := knownVoices[voice]
	return ok
}
