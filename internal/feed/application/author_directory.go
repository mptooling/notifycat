package application

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/mptooling/notifycat/internal/feed/domain"
)

// AuthorDirectory implements domain.AuthorDirectory.
type AuthorDirectory struct {
	source    domain.AuthorSource
	catalog   domain.RepositoryCatalog
	clock     domain.Clock
	cacheTTL  time.Duration
	logger    *slog.Logger
	mutex     sync.Mutex
	entries   map[string]authorCacheEntry
	refreshes singleflight.Group
}

var _ domain.AuthorDirectory = (*AuthorDirectory)(nil)

type authorCacheEntry struct {
	members   []domain.Author
	truncated bool
	fetchedAt time.Time
}

type memberLists struct {
	authors    []domain.Author
	read       int
	failed     int
	incomplete bool
}

// NewAuthorDirectory builds AuthorDirectory.
func NewAuthorDirectory(params domain.AuthorDirectoryParams) *AuthorDirectory {
	return &AuthorDirectory{
		source:   params.Source,
		catalog:  params.Catalog,
		clock:    params.Clock,
		cacheTTL: params.Settings.CacheTTL,
		logger:   params.Logger,
		entries:  map[string]authorCacheEntry{},
	}
}

// List implements domain.AuthorDirectory.
func (directory *AuthorDirectory) List(ctx context.Context, query string) ([]domain.Author, error) {
	organizations := directory.organizations()
	if len(organizations) == 0 {
		return []domain.Author{}, nil
	}
	lists := directory.memberLists(ctx, organizations)
	if lists.read == 0 {
		return nil, domain.ErrAuthorDirectoryUnavailable
	}
	authors := lists.authors
	if needle := strings.ToLower(strings.TrimSpace(query)); needle != "" {
		authors = slices.DeleteFunc(authors, func(author domain.Author) bool {
			return !strings.Contains(strings.ToLower(author.Nickname), needle) && !strings.Contains(strings.ToLower(author.Name), needle)
		})
	}
	slices.SortFunc(authors, func(first, second domain.Author) int {
		return cmp.Or(
			strings.Compare(strings.ToLower(first.Nickname), strings.ToLower(second.Nickname)),
			strings.Compare(first.ID, second.ID),
		)
	})
	return authors, nil
}

// Resolve implements domain.AuthorDirectory.
func (directory *AuthorDirectory) Resolve(ctx context.Context, value string) (domain.AuthorLookup, error) {
	value = strings.TrimSpace(value)
	organizations := directory.organizations()
	if value == "" || len(organizations) == 0 {
		return domain.AuthorLookup{Value: value}, nil
	}
	switch directory.source.IDForm(value) {
	case domain.AuthorIDFormStable:
		return directory.resolveStableID(ctx, organizations, value), nil
	case domain.AuthorIDFormAlias:
		return directory.resolveAlias(ctx, value)
	}
	if strings.Contains(value, domain.EmailSeparator) {
		return directory.resolveEmail(ctx, organizations, value)
	}
	return directory.resolveName(ctx, organizations, value)
}

// Cached implements domain.AuthorDirectory.
func (directory *AuthorDirectory) Cached(ids []string) map[string]domain.Author {
	cached := make(map[string]domain.Author, len(ids))
	directory.mutex.Lock()
	defer directory.mutex.Unlock()
	for _, entry := range directory.entries {
		for _, author := range entry.members {
			if slices.Contains(ids, author.ID) {
				cached[author.ID] = author
			}
		}
	}
	return cached
}

func (directory *AuthorDirectory) resolveStableID(ctx context.Context, organizations []string, id string) domain.AuthorLookup {
	lookup := domain.AuthorLookup{Value: id}
	lists := directory.memberLists(ctx, organizations)
	if index := slices.IndexFunc(lists.authors, func(author domain.Author) bool { return author.ID == id }); index >= 0 {
		lookup.Matches, lookup.Verified = []domain.Author{lists.authors[index]}, true
		return lookup
	}
	author, found, err := directory.source.FindByID(ctx, id)
	switch {
	case err != nil:
		reason, status := sourceFailure(err)
		directory.logger.InfoContext(ctx, "feed author not verified", "author_id", id, "reason", string(reason), "status", status)
		lookup.Matches = []domain.Author{{ID: id}}
	case found:
		lookup.Matches, lookup.Verified = []domain.Author{author}, true
	}
	return lookup
}

func (directory *AuthorDirectory) resolveAlias(ctx context.Context, alias string) (domain.AuthorLookup, error) {
	lookup := domain.AuthorLookup{Value: alias}
	author, found, err := directory.source.FindByID(ctx, alias)
	if err != nil {
		directory.logUnavailable(ctx, "", err)
		return lookup, domain.ErrAuthorDirectoryUnavailable
	}
	if found {
		lookup.Matches, lookup.Verified = []domain.Author{author}, true
	}
	return lookup, nil
}

func (directory *AuthorDirectory) resolveEmail(ctx context.Context, organizations []string, email string) (domain.AuthorLookup, error) {
	lookup := domain.AuthorLookup{Value: email}
	var matches []domain.Author
	unanswered := false
	for _, organization := range organizations {
		found, err := directory.source.FindByEmail(ctx, organization, email)
		if err != nil {
			if reason, _ := sourceFailure(err); reason != domain.AuthorSourceFailureForbidden {
				directory.logUnavailable(ctx, organization, err)
				unanswered = true
			}
			continue
		}
		matches = append(matches, found...)
	}
	matches = uniqueByID(matches)
	if len(matches) == 0 && unanswered {
		return lookup, domain.ErrAuthorDirectoryUnavailable
	}
	lookup.Matches, lookup.Verified = matches, len(matches) > 0
	return lookup, nil
}

func (directory *AuthorDirectory) resolveName(ctx context.Context, organizations []string, value string) (domain.AuthorLookup, error) {
	lookup := domain.AuthorLookup{Value: value}
	lists := directory.memberLists(ctx, organizations)
	matches := matchingAuthors(lists.authors, value, func(author domain.Author) string { return author.Nickname })
	if len(matches) == 0 {
		matches = matchingAuthors(lists.authors, value, func(author domain.Author) string { return author.Name })
	}
	if len(matches) == 0 && (lists.failed > 0 || lists.incomplete) {
		return lookup, domain.ErrAuthorDirectoryUnavailable
	}
	lookup.Matches, lookup.Verified = matches, len(matches) > 0
	return lookup, nil
}

func matchingAuthors(authors []domain.Author, value string, field func(domain.Author) string) []domain.Author {
	var matches []domain.Author
	for _, author := range authors {
		if strings.EqualFold(field(author), value) {
			matches = append(matches, author)
		}
	}
	return matches
}

func (directory *AuthorDirectory) organizations() []string {
	configured := directory.catalog.List()
	organizations := make([]string, 0, len(configured.Repositories)+len(configured.Organizations))
	for _, repository := range configured.Repositories {
		if owner, _, found := strings.Cut(repository, "/"); found {
			organizations = append(organizations, strings.ToLower(owner))
		}
	}
	for _, organization := range configured.Organizations {
		organizations = append(organizations, strings.ToLower(organization))
	}
	slices.Sort(organizations)
	return slices.Compact(organizations)
}

func (directory *AuthorDirectory) memberLists(ctx context.Context, organizations []string) memberLists {
	var lists memberLists
	for _, organization := range organizations {
		entry, available := directory.organizationMembers(ctx, organization)
		if !available {
			lists.failed++
			continue
		}
		lists.read++
		lists.incomplete = lists.incomplete || entry.truncated
		lists.authors = append(lists.authors, entry.members...)
	}
	lists.authors = uniqueByID(lists.authors)
	return lists
}

func (directory *AuthorDirectory) organizationMembers(ctx context.Context, organization string) (authorCacheEntry, bool) {
	if entry, fresh := directory.freshEntry(organization); fresh {
		return entry, true
	}
	result, err, _ := directory.refreshes.Do(organization, func() (any, error) {
		return directory.refresh(ctx, organization)
	})
	if err != nil {
		return authorCacheEntry{}, false
	}
	entry, _ := result.(authorCacheEntry)
	return entry, true
}

func (directory *AuthorDirectory) refresh(ctx context.Context, organization string) (authorCacheEntry, error) {
	if entry, fresh := directory.freshEntry(organization); fresh {
		return entry, nil
	}
	members, err := directory.source.Members(ctx, organization)
	if err != nil {
		return directory.storedEntryAfterFailure(ctx, organization, err)
	}
	entry := authorCacheEntry{members: members.Authors, truncated: members.Truncated, fetchedAt: directory.clock.Now()}
	directory.mutex.Lock()
	directory.entries[organization] = entry
	directory.mutex.Unlock()
	return entry, nil
}

func (directory *AuthorDirectory) storedEntryAfterFailure(ctx context.Context, organization string, err error) (authorCacheEntry, error) {
	directory.mutex.Lock()
	entry, stored := directory.entries[organization]
	directory.mutex.Unlock()
	if !stored {
		directory.logUnavailable(ctx, organization, err)
		return authorCacheEntry{}, err
	}
	reason, status := sourceFailure(err)
	directory.logger.WarnContext(ctx, "feed author directory refresh failed", "organization", organization, "reason", string(reason), "status", status)
	return entry, nil
}

func (directory *AuthorDirectory) freshEntry(organization string) (authorCacheEntry, bool) {
	now := directory.clock.Now()
	directory.mutex.Lock()
	defer directory.mutex.Unlock()
	entry, stored := directory.entries[organization]
	return entry, stored && now.Sub(entry.fetchedAt) < directory.cacheTTL
}

func (directory *AuthorDirectory) logUnavailable(ctx context.Context, organization string, err error) {
	reason, status := sourceFailure(err)
	directory.logger.WarnContext(ctx, "feed author directory unavailable", "organization", organization, "reason", string(reason), "status", status)
}

func sourceFailure(err error) (domain.AuthorSourceFailure, int) {
	var sourceErr *domain.AuthorSourceError
	if errors.As(err, &sourceErr) {
		return sourceErr.Reason, sourceErr.Status
	}
	return domain.AuthorSourceFailureRequestFailed, 0
}

func uniqueByID(authors []domain.Author) []domain.Author {
	seen := make(map[string]bool, len(authors))
	unique := make([]domain.Author, 0, len(authors))
	for _, author := range authors {
		if !seen[author.ID] {
			seen[author.ID] = true
			unique = append(unique, author)
		}
	}
	return unique
}
