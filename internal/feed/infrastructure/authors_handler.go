package infrastructure

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/mptooling/notifycat/internal/feed/domain"
	"github.com/mptooling/notifycat/internal/platform/httpx"
)

type authorResponse struct {
	ID       string `json:"id"`
	Nickname string `json:"nickname,omitempty"`
	Name     string `json:"name,omitempty"`
}

type listAuthorsResponse struct {
	Authors []authorResponse `json:"authors"`
}

type authorsHandler struct {
	authors domain.AuthorDirectory
	logger  *slog.Logger
}

func (handler *authorsHandler) list(w http.ResponseWriter, request *http.Request) {
	if _, ok := subscriberFrom(request); !ok {
		writeUnauthorized(w)
		return
	}
	authors, err := handler.authors.List(request.Context(), request.URL.Query().Get(domain.AuthorQueryParameter))
	if errors.Is(err, domain.ErrAuthorDirectoryUnavailable) {
		httpx.WriteError(w, http.StatusServiceUnavailable, string(domain.ErrorCodeAuthorDirectoryUnavailable))
		return
	}
	if err != nil {
		writeInternal(w, request, handler.logger, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, listAuthorsResponse{Authors: toAuthorResponses(authors)})
}

func toAuthorResponses(authors []domain.Author) []authorResponse {
	responses := make([]authorResponse, 0, len(authors))
	for _, author := range authors {
		responses = append(responses, authorResponse{ID: author.ID, Nickname: author.Nickname, Name: author.Name})
	}
	return responses
}
