// Package speech holds the endpoints describing pronunciation support.
package speech

import (
	"net/http"

	"github.com/jmuszka/larynx/internal/server/endpoints"
	tts "github.com/jmuszka/larynx/internal/speech"
)

type languagesResponse struct {
	Languages []string `json:"languages"`
}

// HandleGetLanguages godoc
// @Summary      List languages with pronunciation audio
// @Description  Returns the language names (as used in the graph and the lang query parameter) for which /words/{word}/audio can produce audio. The list is empty when speech synthesis is unavailable.
// @Tags         speech
// @Produce      json
// @Success      200  {object}  languagesResponse
// @Security     BearerAuth
// @Router       /speech/languages [get]
func HandleGetLanguages(s *endpoints.Server, w http.ResponseWriter, r *http.Request) {
	languages := []string{}
	if s.Speech != nil {
		languages = tts.Languages()
	}
	s.WriteJSON(w, http.StatusOK, languagesResponse{Languages: languages})
}
