package words

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/jmuszka/larynx/internal/cache"
	"github.com/jmuszka/larynx/internal/server/endpoints"
	"github.com/jmuszka/larynx/internal/server/testutil"
	"github.com/jmuszka/larynx/internal/speech"
	"github.com/neo4j/neo4j-go-driver/v6/neo4j"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var fakeWAV = []byte("RIFF\x24\x00\x00\x00WAVEfmt fake-audio")

type fakeSynth struct {
	audio []byte
	err   error
	calls int
	text  string
	voice string
}

func (f *fakeSynth) Synthesize(ctx context.Context, text, voice string) ([]byte, error) {
	f.calls++
	f.text, f.voice = text, voice
	return f.audio, f.err
}

// wordGraph reports whether the queried word exists with IPA.
func wordGraph(found bool) *testutil.FakeGraphStore {
	return &testutil.FakeGraphStore{
		ExecuteFn: func(ctx context.Context, query string, params map[string]any, opts ...neo4j.ExecuteQueryConfigurationOption) (*neo4j.EagerResult, error) {
			if !found {
				return &neo4j.EagerResult{}, nil
			}
			return &neo4j.EagerResult{Records: []*neo4j.Record{
				testutil.FakeRecord([]string{"found"}, []any{int64(1)}),
			}}, nil
		},
	}
}

func TestHandleGetAudio(t *testing.T) {
	newSrv := func(t *testing.T, graph endpoints.GraphStore, synth speech.Synthesizer) *endpoints.Server {
		return endpoints.New(endpoints.Config{
			Logger: testutil.TestLogger(t),
			Graph:  graph,
			Cache:  testutil.NewServerCache(t),
			Speech: synth,
		})
	}
	get := func(s *endpoints.Server, word, query string) *httptest.ResponseRecorder {
		r := testutil.WithURLParam(httptest.NewRequest(http.MethodGet, "/words/x/audio"+query, nil), "word", word)
		w := httptest.NewRecorder()
		HandleGetAudio(s, w, r)
		return w
	}

	t.Run("success defaults to English", func(t *testing.T) {
		graph := wordGraph(true)
		synth := &fakeSynth{audio: fakeWAV}
		w := get(newSrv(t, graph, synth), "dog", "")

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "audio/wav", w.Header().Get("Content-Type"))
		assert.Equal(t, fmt.Sprint(len(fakeWAV)), w.Header().Get("Content-Length"))
		assert.Equal(t, "private, max-age=86400", w.Header().Get("Cache-Control"))
		assert.Equal(t, fakeWAV, w.Body.Bytes())
		assert.Equal(t, "dog", synth.text)
		assert.Equal(t, "en-gb", synth.voice)
		require.Len(t, graph.ParamSets, 1)
		assert.Equal(t, map[string]any{"word": "dog", "lang": "English"}, graph.ParamSets[0])
	})

	t.Run("uses the language's voice", func(t *testing.T) {
		synth := &fakeSynth{audio: fakeWAV}
		w := get(newSrv(t, wordGraph(true), synth), "chien", "?lang=French")
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "fr", synth.voice)
	})

	t.Run("cache hit skips graph and synthesis", func(t *testing.T) {
		graph := wordGraph(true)
		synth := &fakeSynth{audio: fakeWAV}
		s := newSrv(t, graph, synth)

		first := get(s, "dog", "?lang=English")
		require.Equal(t, http.StatusOK, first.Code)
		second := get(s, "dog", "?lang=English")

		assert.Equal(t, http.StatusOK, second.Code)
		assert.Equal(t, fakeWAV, second.Body.Bytes())
		assert.Equal(t, 1, synth.calls)
		assert.Len(t, graph.Queries, 1)
	})

	t.Run("caches successful audio with a TTL", func(t *testing.T) {
		mr := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { client.Close() })
		s := endpoints.New(endpoints.Config{
			Logger: testutil.TestLogger(t),
			Graph:  wordGraph(true),
			Cache:  cache.New(client, nil),
			Speech: &fakeSynth{audio: fakeWAV},
		})
		require.Equal(t, http.StatusOK, get(s, "dog", "").Code)

		key := audioCacheKey("English", "dog")
		val, err := mr.Get(key)
		require.NoError(t, err)
		assert.Equal(t, string(fakeWAV), val)
		assert.Equal(t, audioCacheTTL, mr.TTL(key))
	})

	t.Run("unsupported language", func(t *testing.T) {
		graph := wordGraph(true)
		synth := &fakeSynth{audio: fakeWAV}
		w := get(newSrv(t, graph, synth), "собака", "?lang=Russian")

		assert.Equal(t, http.StatusNotFound, w.Code)
		assert.JSONEq(t, `{"error":"Pronunciation not available for Russian"}`, w.Body.String())
		assert.Empty(t, graph.Queries)
		assert.Zero(t, synth.calls)
	})

	t.Run("word without IPA", func(t *testing.T) {
		synth := &fakeSynth{audio: fakeWAV}
		w := get(newSrv(t, wordGraph(false), synth), "asdfgh", "")

		assert.Equal(t, http.StatusNotFound, w.Code)
		assert.JSONEq(t, `{"error":"No pronunciation found for this word"}`, w.Body.String())
		assert.Zero(t, synth.calls)
	})

	t.Run("missing word", func(t *testing.T) {
		w := get(newSrv(t, wordGraph(true), &fakeSynth{}), "", "")
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.JSONEq(t, `{"error":"Word is required"}`, w.Body.String())
	})

	t.Run("word too long", func(t *testing.T) {
		w := get(newSrv(t, wordGraph(true), &fakeSynth{}), strings.Repeat("a", maxWordLength+1), "")
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("lang too long", func(t *testing.T) {
		w := get(newSrv(t, wordGraph(true), &fakeSynth{}), "dog", "?lang="+strings.Repeat("a", maxLangLength+1))
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("speech unavailable", func(t *testing.T) {
		w := get(newSrv(t, wordGraph(true), nil), "dog", "")
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	})

	t.Run("graph error", func(t *testing.T) {
		graph := &testutil.FakeGraphStore{
			ExecuteFn: func(ctx context.Context, query string, params map[string]any, opts ...neo4j.ExecuteQueryConfigurationOption) (*neo4j.EagerResult, error) {
				return nil, errors.New("boom")
			},
		}
		w := get(newSrv(t, graph, &fakeSynth{audio: fakeWAV}), "dog", "")
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	errorCases := []struct {
		name   string
		err    error
		status int
	}{
		{"busy", fmt.Errorf("%w: slots full", speech.ErrBusy), http.StatusServiceUnavailable},
		{"unavailable", fmt.Errorf("%w: gone", speech.ErrUnavailable), http.StatusServiceUnavailable},
		{"timeout", fmt.Errorf("%w: slow", speech.ErrTimeout), http.StatusGatewayTimeout},
		{"invalid input", fmt.Errorf("%w: empty", speech.ErrInvalidInput), http.StatusBadRequest},
		{"synthesis failure", fmt.Errorf("%w: bad wav", speech.ErrSynthesis), http.StatusInternalServerError},
	}
	for _, tc := range errorCases {
		t.Run("synthesis error "+tc.name, func(t *testing.T) {
			s := newSrv(t, wordGraph(true), &fakeSynth{err: tc.err})
			w := get(s, "dog", "")

			assert.Equal(t, tc.status, w.Code)
			_, err := s.Cache.Get(context.Background(), audioCacheKey("English", "dog"))
			assert.Error(t, err, "failures must not be cached")
		})
	}

	t.Run("busy sets Retry-After", func(t *testing.T) {
		w := get(newSrv(t, wordGraph(true), &fakeSynth{err: speech.ErrBusy}), "dog", "")
		assert.Equal(t, "1", w.Header().Get("Retry-After"))
	})
}
