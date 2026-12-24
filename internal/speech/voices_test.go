package speech

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVoicesTSV(t *testing.T) {
	entries, err := parseVoices(voicesTSV)
	require.NoError(t, err)
	require.NotEmpty(t, entries)

	lines := strings.Split(strings.TrimRight(voicesTSV, "\n"), "\n")
	assert.Equal(t, "language\tvoice\tdict", lines[0])
	for i, line := range lines[1:] {
		cols := strings.Split(line, "\t")
		if assert.Len(t, cols, 3, "line %d: %q", i+2, line) {
			for _, c := range cols {
				assert.NotEmpty(t, strings.TrimSpace(c), "line %d: %q", i+2, line)
				assert.Equal(t, strings.TrimSpace(c), c, "line %d has surrounding whitespace", i+2)
			}
		}
	}

	seen := map[string]bool{}
	for _, e := range entries {
		assert.False(t, seen[e.Language], "duplicate language %q", e.Language)
		seen[e.Language] = true
	}
}

func TestVoicesExcluded(t *testing.T) {
	entries, err := parseVoices(voicesTSV)
	require.NoError(t, err)

	// Russian and Mandarin are left out on purpose: their dictionaries are
	// ~9.6 MB of the image for very few words with IPA.
	for _, lang := range []string{"Russian", "Mandarin", "Chinese"} {
		_, ok := VoiceFor(lang)
		assert.False(t, ok, "%s should not have a voice", lang)
	}
	for _, e := range entries {
		assert.NotContains(t, []string{"ru", "cmn", "zh"}, e.Voice, e.Language)
		assert.NotContains(t, []string{"ru", "cmn", "zh"}, e.Dict, e.Language)
	}
}

func TestLanguages(t *testing.T) {
	langs := Languages()
	assert.Len(t, langs, len(voiceByLanguage))
	assert.True(t, slices.IsSorted(langs))

	// Callers get a copy.
	langs[0] = "mutated"
	assert.NotEqual(t, "mutated", Languages()[0])
}

func TestVoiceFor(t *testing.T) {
	for lang, want := range map[string]string{
		"English":          "en-gb",
		"Serbo-Croatian":   "hr",
		"Norwegian Bokmål": "nb",
		"Norwegian":        "nb",
		"K'iche'":          "quc",
		"Ancient Greek":    "grc",
	} {
		got, ok := VoiceFor(lang)
		assert.True(t, ok, lang)
		assert.Equal(t, want, got, lang)
	}

	for _, lang := range []string{"", "english", "Klingon", "Russian", " English"} {
		_, ok := VoiceFor(lang)
		assert.False(t, ok, "%q", lang)
	}
}

func TestParseVoicesErrors(t *testing.T) {
	const header = "language\tvoice\tdict\n"
	for name, data := range map[string]string{
		"empty":           "",
		"bad header":      "lang\tvoice\tdict\nEnglish\ten-gb\ten\n",
		"no rows":         header,
		"two columns":     header + "English\ten-gb\n",
		"four columns":    header + "English\ten-gb\ten\textra\n",
		"empty column":    header + "English\t\ten\n",
		"duplicate lang":  header + "English\ten-gb\ten\nEnglish\ten-us\ten\n",
		"blank line rows": header + "English\ten-gb\ten\n\nGerman\tde\tde\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseVoices(data)
			assert.Error(t, err)
		})
	}
}
