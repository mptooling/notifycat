package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/mptooling/notifycat/internal/feed/domain"
	"github.com/mptooling/notifycat/internal/platform/httpx"
)

type addSubscriptionsRequest struct {
	Repositories []string `json:"repositories"`
	Type         string   `json:"type"`
	Authors      []string `json:"authors"`
}

type changeSubscriptionsRequest struct {
	Repositories json.RawMessage `json:"repositories"`
	Type         string          `json:"type"`
}

type subscriptionResponse struct {
	ID         int64  `json:"id"`
	Repository string `json:"repository"`
	Type       string `json:"type"`
	CreatedAt  string `json:"created_at"`
}

type authorSubscriptionResponse struct {
	ID        int64  `json:"id"`
	AuthorID  string `json:"author_id"`
	Nickname  string `json:"nickname,omitempty"`
	Name      string `json:"name,omitempty"`
	CreatedAt string `json:"created_at"`
}

type listSubscriptionsResponse struct {
	Subscriptions []subscriptionResponse       `json:"subscriptions"`
	Authors       []authorSubscriptionResponse `json:"authors"`
}

type authorsErrorResponse struct {
	Error   string   `json:"error"`
	Authors []string `json:"authors"`
}

type ambiguousAuthorsErrorResponse struct {
	Error   string                `json:"error"`
	Matches []authorMatchResponse `json:"matches"`
}

type authorMatchResponse struct {
	Query      string           `json:"query"`
	Candidates []authorResponse `json:"candidates"`
}

type repositoriesErrorResponse struct {
	Error        string   `json:"error"`
	Repositories []string `json:"repositories"`
}

type subsHandler struct {
	subscriptions        domain.Subscriptions
	authors              domain.AuthorDirectory
	logger               *slog.Logger
	authorRequestTimeout time.Duration
}

func (handler *subsHandler) list(w http.ResponseWriter, request *http.Request) {
	subscriber, ok := subscriberFrom(request)
	if !ok {
		writeUnauthorized(w)
		return
	}
	subscriptions, err := handler.subscriptions.List(request.Context(), subscriber)
	if err != nil {
		writeInternal(w, request, handler.logger, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, handler.toListSubscriptionsResponse(subscriptions))
}

func (handler *subsHandler) add(w http.ResponseWriter, request *http.Request) {
	subscriber, ok := subscriberFrom(request)
	if !ok {
		writeUnauthorized(w)
		return
	}
	body, ok := decodeSubscriptionsBody[addSubscriptionsRequest](w, request)
	if !ok {
		httpx.WriteError(w, http.StatusBadRequest, string(domain.ErrorCodeInvalidBody))
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), handler.authorRequestTimeout)
	defer cancel()
	subscriptions, err := handler.subscriptions.Add(ctx, subscriber, domain.SubscriptionRequest{
		Repositories: body.Repositories,
		Authors:      body.Authors,
		Type:         domain.SubscriptionType(body.Type),
	})
	if handler.writeSubscriptionsError(w, request, err) {
		return
	}
	httpx.WriteJSON(w, http.StatusOK, handler.toListSubscriptionsResponse(subscriptions))
}

func (handler *subsHandler) change(w http.ResponseWriter, request *http.Request) {
	subscriber, ok := subscriberFrom(request)
	if !ok {
		writeUnauthorized(w)
		return
	}
	body, ok := decodeSubscriptionsBody[changeSubscriptionsRequest](w, request)
	if !ok {
		httpx.WriteError(w, http.StatusBadRequest, string(domain.ErrorCodeInvalidBody))
		return
	}
	repositories, ok := decodeChangeRepositories(body.Repositories)
	if !ok {
		httpx.WriteError(w, http.StatusBadRequest, string(domain.ErrorCodeInvalidBody))
		return
	}
	change := domain.TypeChange{Repositories: repositories, Type: domain.SubscriptionType(body.Type)}
	subscriptions, err := handler.subscriptions.ChangeType(request.Context(), subscriber, change)
	if handler.writeSubscriptionsError(w, request, err) {
		return
	}
	httpx.WriteJSON(w, http.StatusOK, handler.toListSubscriptionsResponse(subscriptions))
}

var subscriptionsErrorCodes = []struct {
	err    error
	status int
	code   domain.ErrorCode
}{
	{err: domain.ErrNoRepositories, status: http.StatusBadRequest, code: domain.ErrorCodeInvalidBody},
	{err: domain.ErrAuthorDirectoryUnavailable, status: http.StatusServiceUnavailable, code: domain.ErrorCodeAuthorDirectoryUnavailable},
	{err: domain.ErrTooManyAuthorSubscriptions, status: http.StatusBadRequest, code: domain.ErrorCodeTooManySubscriptions},
	{err: domain.ErrInvalidType, status: http.StatusBadRequest, code: domain.ErrorCodeInvalidType},
	{err: domain.ErrTooManySubscriptions, status: http.StatusBadRequest, code: domain.ErrorCodeTooManySubscriptions},
}

func (handler *subsHandler) writeSubscriptionsError(w http.ResponseWriter, request *http.Request, err error) bool {
	if err == nil {
		return false
	}
	if writeTypedSubscriptionsError(w, err) {
		return true
	}
	for _, mapping := range subscriptionsErrorCodes {
		if errors.Is(err, mapping.err) {
			httpx.WriteError(w, mapping.status, string(mapping.code))
			return true
		}
	}
	writeInternal(w, request, handler.logger, err)
	return true
}

func writeTypedSubscriptionsError(w http.ResponseWriter, err error) bool {
	var unknown *domain.UnknownRepositoriesError
	var notSubscribed *domain.NotSubscribedError
	var unknownAuthors *domain.UnknownAuthorsError
	var ambiguousAuthors *domain.AmbiguousAuthorsError
	switch {
	case errors.As(err, &unknown):
		httpx.WriteJSON(w, http.StatusBadRequest, repositoriesErrorResponse{
			Error:        string(domain.ErrorCodeUnknownRepository),
			Repositories: unknown.Repositories,
		})
	case errors.As(err, &notSubscribed):
		httpx.WriteJSON(w, http.StatusBadRequest, repositoriesErrorResponse{
			Error:        string(domain.ErrorCodeNotSubscribed),
			Repositories: notSubscribed.Repositories,
		})
	case errors.As(err, &unknownAuthors):
		httpx.WriteJSON(w, http.StatusBadRequest, authorsErrorResponse{
			Error:   string(domain.ErrorCodeUnknownAuthor),
			Authors: append([]string{}, unknownAuthors.Authors...),
		})
	case errors.As(err, &ambiguousAuthors):
		httpx.WriteJSON(w, http.StatusBadRequest, ambiguousAuthorsErrorResponse{
			Error:   string(domain.ErrorCodeAmbiguousAuthor),
			Matches: toAuthorMatchResponses(ambiguousAuthors.Matches),
		})
	default:
		return false
	}
	return true
}

func (handler *subsHandler) remove(w http.ResponseWriter, request *http.Request) {
	handler.removeSubscription(w, request, handler.subscriptions.Remove)
}

func (handler *subsHandler) removeAuthor(w http.ResponseWriter, request *http.Request) {
	handler.removeSubscription(w, request, handler.subscriptions.RemoveAuthor)
}

func (handler *subsHandler) removeSubscription(
	w http.ResponseWriter,
	request *http.Request,
	remove func(ctx context.Context, subscriber domain.Subscriber, id int64) error,
) {
	subscriber, ok := subscriberFrom(request)
	if !ok {
		writeUnauthorized(w)
		return
	}
	id, err := strconv.ParseInt(request.PathValue(domain.SubscriptionIDPathValue), 10, 64)
	if err != nil || id <= 0 {
		httpx.WriteError(w, http.StatusNotFound, string(domain.ErrorCodeNotFound))
		return
	}
	err = remove(request.Context(), subscriber, id)
	if errors.Is(err, domain.ErrSubscriptionNotFound) {
		httpx.WriteError(w, http.StatusNotFound, string(domain.ErrorCodeNotFound))
		return
	}
	if err != nil {
		writeInternal(w, request, handler.logger, err)
		return
	}
	httpx.WriteNoContent(w)
}

func decodeChangeRepositories(raw json.RawMessage) ([]string, bool) {
	if raw == nil {
		return nil, true
	}
	var repositories []string
	if err := json.Unmarshal(raw, &repositories); err != nil || repositories == nil {
		return nil, false
	}
	return repositories, true
}

func decodeSubscriptionsBody[Body any](w http.ResponseWriter, request *http.Request) (Body, bool) {
	var body Body
	decoder := json.NewDecoder(http.MaxBytesReader(w, request.Body, domain.MaxRequestBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		return body, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return body, false
	}
	return body, true
}

func (handler *subsHandler) toListSubscriptionsResponse(list domain.SubscriptionList) listSubscriptionsResponse {
	response := listSubscriptionsResponse{
		Subscriptions: make([]subscriptionResponse, 0, len(list.Repositories)),
		Authors:       make([]authorSubscriptionResponse, 0, len(list.Authors)),
	}
	for _, subscription := range list.Repositories {
		response.Subscriptions = append(response.Subscriptions, subscriptionResponse{
			ID:         subscription.ID,
			Repository: subscription.Repository,
			Type:       string(subscription.Type),
			CreatedAt:  formatTime(subscription.CreatedAt),
		})
	}
	cached := handler.cachedAuthors(list.Authors)
	for _, subscription := range list.Authors {
		author := cached[subscription.AuthorID]
		response.Authors = append(response.Authors, authorSubscriptionResponse{
			ID:        subscription.ID,
			AuthorID:  subscription.AuthorID,
			Nickname:  author.Nickname,
			Name:      author.Name,
			CreatedAt: formatTime(subscription.CreatedAt),
		})
	}
	return response
}

func (handler *subsHandler) cachedAuthors(subscriptions []domain.AuthorSubscription) map[string]domain.Author {
	if len(subscriptions) == 0 {
		return nil
	}
	ids := make([]string, 0, len(subscriptions))
	for _, subscription := range subscriptions {
		ids = append(ids, subscription.AuthorID)
	}
	return handler.authors.Cached(ids)
}

func toAuthorMatchResponses(matches []domain.AuthorMatch) []authorMatchResponse {
	responses := make([]authorMatchResponse, 0, len(matches))
	for _, match := range matches {
		responses = append(responses, authorMatchResponse{Query: match.Query, Candidates: toAuthorResponses(match.Candidates)})
	}
	return responses
}
