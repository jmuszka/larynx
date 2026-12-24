package words

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jmuszka/larynx/internal/server/endpoints"
	"github.com/jmuszka/larynx/internal/speech"
	"github.com/neo4j/neo4j-go-driver/v6/neo4j"
)

const (
	// audioCacheTTL expires cached pronunciations so words nobody revisits
	// eventually leave Redis (on top of its LFU eviction policy).
	audioCacheTTL = 30 * 24 * time.Hour
	// audioMaxAge lets the browser reuse a pronunciation without refetching.
	audioMaxAge = 24 * time.Hour
)

// audioCacheKey is the Redis key for a word's pronunciation in a language.
func audioCacheKey(lang, word string) string {
	return "audio:" + lang + ":" + word
}

// HandleGetAudio godoc
// @Summary      Get a word's pronunciation audio
// @Description  Returns a WAV recording of the word spoken by espeak-ng in its language's voice. Only words that exist in the graph with an IPA transcription can be pronounced; see /speech/languages for the supported languages.
// @Tags         words
// @Produce      audio/wav
// @Param        word  path      string  true  "The word to pronounce"
// @Param        lang  query     string  false "Language of the word"  default(English)
// @Success      200   {file}    binary
// @Failure      400   {object}  map[string]string
// @Failure      404   {object}  map[string]string
// @Failure      500   {object}  map[string]string
// @Failure      503   {object}  map[string]string
// @Failure      504   {object}  map[string]string
// @Security     BearerAuth
// @Router       /words/{word}/audio [get]
func HandleGetAudio(s *endpoints.Server, w http.ResponseWriter, r *http.Request) {
	// Input validation
	lang := r.URL.Query().Get("lang")
	if len(lang) > maxLangLength {
		s.WriteJSONError(w, http.StatusBadRequest, fmt.Sprintf("Lang exceeds maximum length of %d characters", maxLangLength))
		return
	}
	if lang == "" {
		lang = "English"
	}

	word := endpoints.UnescapeParam(r, "word")
	if len(word) == 0 {
		s.WriteJSONError(w, http.StatusBadRequest, "Word is required")
		return
	}
	if len(word) > maxWordLength {
		s.WriteJSONError(w, http.StatusBadRequest, fmt.Sprintf("Word exceeds maximum length of %d characters", maxWordLength))
		return
	}

	voice, ok := speech.VoiceFor(lang)
	if !ok {
		s.WriteJSONError(w, http.StatusNotFound, fmt.Sprintf("Pronunciation not available for %s", lang))
		return
	}

	// Serve from cache when possible
	key := audioCacheKey(lang, word)
	if val, err := s.Cache.Get(r.Context(), key); err == nil {
		writeAudio(s, w, []byte(val))
		return
	}

	if s.Speech == nil {
		s.WriteJSONError(w, http.StatusServiceUnavailable, "Pronunciation is temporarily unavailable")
		return
	}

	// Only pronounce real words that have an IPA transcription, so the
	// endpoint can't be used to synthesize (and cache) arbitrary text.
	const query = `
		MATCH (w:Word {lang: $lang, term: $word})
		WHERE w.ipa IS NOT NULL AND w.ipa <> ''
		RETURN 1 AS found
		LIMIT 1
	`
	params := map[string]any{"word": word, "lang": lang}
	s.Logger.Debug("CYPHER: " + endpoints.RenderCypher(query, params))
	result, err := s.Graph.ExecuteQuery(r.Context(), query, params, neo4j.ExecuteQueryWithDatabase("neo4j"))
	if err != nil {
		s.Logger.Error("failed to execute audio word query", "error", err)
		s.WriteJSONError(w, http.StatusInternalServerError, "Failed to execute query")
		return
	}
	if len(result.Records) == 0 {
		s.WriteJSONError(w, http.StatusNotFound, "No pronunciation found for this word")
		return
	}

	audio, err := s.Speech.Synthesize(r.Context(), word, voice)
	if err != nil {
		writeSynthesisError(s, w, err, word, lang)
		return
	}

	writeAudio(s, w, audio)
	s.Cache.Set(r.Context(), key, string(audio), audioCacheTTL)
}

func writeAudio(s *endpoints.Server, w http.ResponseWriter, audio []byte) {
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Content-Length", strconv.Itoa(len(audio)))
	w.Header().Set("Cache-Control", fmt.Sprintf("private, max-age=%d", int(audioMaxAge.Seconds())))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(audio); err != nil {
		s.Logger.Error("failed to write audio response", "error", err)
	}
}

// writeSynthesisError maps speech package errors onto HTTP responses.
func writeSynthesisError(s *endpoints.Server, w http.ResponseWriter, err error, word, lang string) {
	switch {
	case errors.Is(err, speech.ErrBusy):
		s.Logger.Warn("speech synthesis busy", "word", word, "lang", lang)
		w.Header().Set("Retry-After", "1")
		s.WriteJSONError(w, http.StatusServiceUnavailable, "Pronunciation service is busy, try again shortly")
	case errors.Is(err, speech.ErrUnavailable):
		s.Logger.Error("speech synthesis unavailable", "error", err)
		s.WriteJSONError(w, http.StatusServiceUnavailable, "Pronunciation is temporarily unavailable")
	case errors.Is(err, speech.ErrTimeout):
		s.Logger.Error("speech synthesis timed out", "word", word, "lang", lang, "error", err)
		s.WriteJSONError(w, http.StatusGatewayTimeout, "Pronunciation timed out")
	case errors.Is(err, speech.ErrInvalidInput):
		s.WriteJSONError(w, http.StatusBadRequest, "Word cannot be pronounced")
	default:
		s.Logger.Error("speech synthesis failed", "word", word, "lang", lang, "error", err)
		s.WriteJSONError(w, http.StatusInternalServerError, "Failed to synthesize pronunciation")
	}
}
