package speech

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jmuszka/larynx/internal/server/endpoints"
	"github.com/jmuszka/larynx/internal/server/testutil"
	tts "github.com/jmuszka/larynx/internal/speech"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubSynth struct{}

func (stubSynth) Synthesize(ctx context.Context, text, voice string) ([]byte, error) {
	return nil, nil
}

func getLanguages(t *testing.T, synth tts.Synthesizer) languagesResponse {
	t.Helper()
	s := endpoints.New(endpoints.Config{Logger: testutil.TestLogger(t), Speech: synth})
	w := httptest.NewRecorder()
	HandleGetLanguages(s, w, httptest.NewRequest(http.MethodGet, "/speech/languages", nil))

	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))
	var resp languagesResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp
}

func TestHandleGetLanguages(t *testing.T) {
	t.Run("lists the voice table", func(t *testing.T) {
		resp := getLanguages(t, stubSynth{})
		assert.Equal(t, tts.Languages(), resp.Languages)
		assert.Contains(t, resp.Languages, "English")
		assert.Contains(t, resp.Languages, "French")
		assert.NotContains(t, resp.Languages, "Russian")
	})

	t.Run("empty when speech is unavailable", func(t *testing.T) {
		s := endpoints.New(endpoints.Config{Logger: testutil.TestLogger(t)})
		w := httptest.NewRecorder()
		HandleGetLanguages(s, w, httptest.NewRequest(http.MethodGet, "/speech/languages", nil))

		require.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, `{"languages":[]}`, w.Body.String())
	})
}
