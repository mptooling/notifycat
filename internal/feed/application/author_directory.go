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
	source         domain.AuthorSource
	catalog        domain.RepositoryCatalog
	clock          domain.Clock
	cacheTTL       time.Duration
	requestTimeout time.Duration
	logger         *slog.Logger
	mutex          sync.Mutex
	entries        map[string]authorCacheEntry
	failedAt       map[string]time.Time
	refreshing     map[string]bool
	refreshes      singleflight.Group
}

var _ domain.AuthorDirectory = (*AuthorDirectory)(nil)

type authorCacheEntry struct {
	members    []domain.Author
	truncated  bool
	fetchedAt  time.Time
	byID       map[string]domain.Author
	byNickname map[string][]domain.Author
	byName     map[string][]domain.Author
}

func newAuthorCacheEntry(members domain.OrganizationMembers, fetchedAt time.Time) authorCacheEntry {
	entry := authorCacheEntry{
		members:    members.Authors,
		truncated:  members.Truncated,
		fetchedAt:  fetchedAt,
		byID:       make(map[string]domain.Author, len(members.Authors)),
		byNickname: make(map[string][]domain.Author, len(members.Authors)),
		byName:     make(map[string][]domain.Author, len(members.Authors)),
	}
	for _, author := range members.Authors {
		entry.byID[strings.ToLower(author.ID)] = author
		entry.byNickname[strings.ToLower(author.Nickname)] = append(entry.byNickname[strings.ToLower(author.Nickname)], author)
		entry.byName[strings.ToLower(author.Name)] = append(entry.byName[strings.ToLower(author.Name)], author)
	}
	return entry
}

func nicknameIndex(entry authorCacheEntry) map[string][]domain.Author { return entry.byNickname }

func nameIndex(entry authorCacheEntry) map[string][]domain.Author { return entry.byName }

type organizationCacheState struct {
	entry      authorCacheEntry
	stored     bool
	fresh      bool
	retryLater bool
}

type organizationMemberLists struct {
	entries    []authorCacheEntry
	read       int
	failed     int
	incomplete bool
}

func (lists organizationMemberLists) authors() []domain.Author {
	var authors []domain.Author
	for _, entry := range lists.entries {
		authors = append(authors, entry.members...)
	}
	return uniqueByID(authors)
}

func (lists organizationMemberLists) matching(index func(authorCacheEntry) map[string][]domain.Author, value string) []domain.Author {
	key := strings.ToLower(value)
	var matches []domain.Author
	for _, entry := range lists.entries {
		matches = append(matches, index(entry)[key]...)
	}
	return uniqueByID(matches)
}

func (lists organizationMemberLists) mayMissMembers() bool {
	return lists.failed > 0 || lists.incomplete
}

// NewAuthorDirectory builds AuthorDirectory.
func NewAuthorDirectory(params domain.AuthorDirectoryParams) *AuthorDirectory {
	requestTimeout := params.Settings.RequestTimeout
	if requestTimeout <= 0 {
		requestTimeout = domain.AuthorRequestTimeout
	}
	return &AuthorDirectory{
		source:         params.Source,
		catalog:        params.Catalog,
		clock:          params.Clock,
		cacheTTL:       params.Settings.CacheTTL,
		requestTimeout: requestTimeout,
		logger:         params.Logger,
		entries:        map[string]authorCacheEntry{},
		failedAt:       map[string]time.Time{},
		refreshing:     map[string]bool{},
	}
}

// List implements domain.AuthorDirectory.
func (directory *AuthorDirectory) List(ctx context.Context, query string) ([]domain.Author, error) {
	organizations := directory.organizations()
	if len(organizations) == 0 {
		return []domain.Author{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, directory.requestTimeout)
	defer cancel()
	lists := directory.memberLists(ctx, organizations, true)
	if lists.read == 0 {
		return nil, domain.ErrAuthorDirectoryUnavailable
	}
	authors := lists.authors()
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
	lookups, err := directory.ResolveAll(ctx, []string{value})
	if err != nil {
		return domain.AuthorLookup{Value: strings.TrimSpace(value)}, err
	}
	return lookups[0], nil
}

// ResolveAll implements domain.AuthorDirectory.
func (directory *AuthorDirectory) ResolveAll(ctx context.Context, values []string) ([]domain.AuthorLookup, error) {
	ctx, cancel := context.WithTimeout(ctx, directory.requestTimeout)
	defer cancel()
	resolution := &authorResolution{directory: directory, organizations: directory.organizations()}
	lookups := make([]domain.AuthorLookup, 0, len(values))
	for _, value := range values {
		lookup, err := resolution.resolve(ctx, strings.TrimSpace(value))
		if err != nil {
			return nil, err
		}
		lookups = append(lookups, lookup)
	}
	if ctx.Err() != nil {
		return nil, domain.ErrAuthorDirectoryUnavailable
	}
	return lookups, nil
}

// Cached implements domain.AuthorDirectory.
func (directory *AuthorDirectory) Cached(ids []string) map[string]domain.Author {
	cached := make(map[string]domain.Author, len(ids))
	directory.mutex.Lock()
	defer directory.mutex.Unlock()
	for _, id := range ids {
		for _, entry := range directory.entries {
			if author, found := entry.byID[strings.ToLower(id)]; found && author.ID == id {
				cached[id] = author
				break
			}
		}
	}
	return cached
}

func (directory *AuthorDirectory) cachedByIDInAnyCase(id string) (domain.Author, bool) {
	directory.mutex.Lock()
	defer directory.mutex.Unlock()
	for _, entry := range directory.entries {
		if author, found := entry.byID[strings.ToLower(id)]; found {
			return author, true
		}
	}
	return domain.Author{}, false
}

type authorResolution struct {
	directory     *AuthorDirectory
	organizations []string
	hostFailed    bool
}

func (resolution *authorResolution) resolve(ctx context.Context, value string) (domain.AuthorLookup, error) {
	if value == "" || len(resolution.organizations) == 0 {
		return domain.AuthorLookup{Value: value}, nil
	}
	if ctx.Err() != nil {
		return domain.AuthorLookup{Value: value}, domain.ErrAuthorDirectoryUnavailable
	}
	switch resolution.directory.source.IDForm(value) {
	case domain.AuthorIDFormStable:
		return resolution.resolveStableID(ctx, value)
	case domain.AuthorIDFormAlias:
		return resolution.resolveAlias(ctx, value)
	}
	if strings.Contains(value, domain.EmailSeparator) {
		return resolution.resolveEmail(ctx, value)
	}
	return resolution.resolveName(ctx, value)
}

func (resolution *authorResolution) recordHostFailure(ctx context.Context, organization string, err error) {
	if reason, _ := sourceFailure(err); reason == domain.AuthorSourceFailureNotFound || ctx.Err() != nil {
		return
	}
	if !resolution.hostFailed {
		resolution.directory.logUnavailable(ctx, organization, err)
	}
	resolution.hostFailed = true
}

func (resolution *authorResolution) resolveStableID(ctx context.Context, id string) (domain.AuthorLookup, error) {
	lookup := domain.AuthorLookup{Value: id}
	if cached, found := resolution.directory.cachedByIDInAnyCase(id); found {
		lookup.Matches, lookup.Verified = []domain.Author{cached}, true
		return lookup, nil
	}
	if resolution.hostFailed {
		lookup.Matches = []domain.Author{{ID: id}}
		return lookup, nil
	}
	author, found, err := resolution.directory.source.FindByID(ctx, id)
	switch {
	case err != nil && ctx.Err() != nil:
		return lookup, domain.ErrAuthorDirectoryUnavailable
	case err != nil:
		resolution.recordHostFailure(ctx, "", err)
		lookup.Matches = []domain.Author{{ID: id}}
	case found:
		lookup.Matches, lookup.Verified = []domain.Author{author}, true
	}
	return lookup, nil
}

func (resolution *authorResolution) resolveAlias(ctx context.Context, alias string) (domain.AuthorLookup, error) {
	lookup := domain.AuthorLookup{Value: alias}
	if resolution.hostFailed {
		return lookup, domain.ErrAuthorDirectoryUnavailable
	}
	author, found, err := resolution.directory.source.FindByID(ctx, alias)
	if err != nil {
		resolution.recordHostFailure(ctx, "", err)
		return lookup, domain.ErrAuthorDirectoryUnavailable
	}
	if found {
		lookup.Matches, lookup.Verified = []domain.Author{author}, true
	}
	return lookup, nil
}

func (resolution *authorResolution) resolveEmail(ctx context.Context, email string) (domain.AuthorLookup, error) {
	lookup := domain.AuthorLookup{Value: email}
	var matches []domain.Author
	unanswered := false
	for _, organization := range resolution.organizations {
		if resolution.hostFailed {
			unanswered = true
			break
		}
		found, err := resolution.directory.source.FindByEmail(ctx, organization, email)
		if err != nil {
			if reason, _ := sourceFailure(err); reason != domain.AuthorSourceFailureForbidden {
				resolution.recordHostFailure(ctx, organization, err)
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

func (resolution *authorResolution) resolveName(ctx context.Context, value string) (domain.AuthorLookup, error) {
	lookup := domain.AuthorLookup{Value: value}
	lists := resolution.directory.memberLists(ctx, resolution.organizations, !resolution.hostFailed)
	matches := lists.matching(nicknameIndex, value)
	if len(matches) == 0 {
		matches = lists.matching(nameIndex, value)
	}
	if len(matches) > 0 {
		lookup.Matches, lookup.Verified = matches, true
		return lookup, nil
	}
	if resolution.hostFailed {
		return lookup, domain.ErrAuthorDirectoryUnavailable
	}
	author, found, err := resolution.directory.source.FindByNickname(ctx, value)
	if err != nil {
		resolution.recordHostFailure(ctx, "", err)
		return lookup, domain.ErrAuthorDirectoryUnavailable
	}
	if found {
		lookup.Matches, lookup.Verified = []domain.Author{author}, true
		return lookup, nil
	}
	if lists.mayMissMembers() {
		return lookup, domain.ErrAuthorDirectoryUnavailable
	}
	return lookup, nil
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

func (directory *AuthorDirectory) memberLists(ctx context.Context, organizations []string, refreshAllowed bool) organizationMemberLists {
	var lists organizationMemberLists
	for index, read := range directory.readOrganizations(ctx, organizations, refreshAllowed) {
		if !read.available {
			lists.failed++
			continue
		}
		lists.read++
		lists.incomplete = lists.incomplete || read.entry.truncated || directory.outdatedAfterAFailedRefresh(organizations[index], read.entry)
		lists.entries = append(lists.entries, read.entry)
	}
	return lists
}

type organizationRead struct {
	entry     authorCacheEntry
	available bool
}

func (directory *AuthorDirectory) readOrganizations(ctx context.Context, organizations []string, refreshAllowed bool) []organizationRead {
	reads := make([]organizationRead, len(organizations))
	var toRefresh []int
	for index, organization := range organizations {
		state := directory.cacheState(organization)
		reads[index] = organizationRead{entry: state.entry, available: state.stored}
		if refreshAllowed && !state.fresh && !state.retryLater {
			toRefresh = append(toRefresh, index)
		}
	}
	directory.refreshInParallel(ctx, organizations, toRefresh, reads)
	return reads
}

func (directory *AuthorDirectory) refreshInParallel(ctx context.Context, organizations []string, toRefresh []int, reads []organizationRead) {
	slots := make(chan struct{}, domain.AuthorDirectoryParallelReads)
	var readers sync.WaitGroup
	defer readers.Wait()
	for _, index := range toRefresh {
		releaseSlot, ready := directory.readSlot(ctx, slots, organizations[index])
		if !ready {
			return
		}
		readers.Go(func() {
			defer releaseSlot()
			if read, finished := directory.awaitRefresh(ctx, organizations[index]); finished {
				reads[index] = read
			}
		})
	}
}

func (directory *AuthorDirectory) readSlot(ctx context.Context, slots chan struct{}, organization string) (func(), bool) {
	if directory.refreshInFlight(organization) {
		return func() {}, true
	}
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, true
	case <-ctx.Done():
		return nil, false
	}
}

func (directory *AuthorDirectory) awaitRefresh(ctx context.Context, organization string) (organizationRead, bool) {
	if ctx.Err() != nil {
		return organizationRead{}, false
	}
	refreshed := directory.refreshes.DoChan(organization, func() (any, error) {
		directory.markRefreshing(organization, true)
		defer directory.markRefreshing(organization, false)
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), domain.AuthorDirectoryRefreshTimeout)
		defer cancel()
		return directory.refresh(refreshCtx, organization)
	})
	select {
	case result := <-refreshed:
		if result.Err != nil {
			return organizationRead{}, true
		}
		entry, _ := result.Val.(authorCacheEntry)
		return organizationRead{entry: entry, available: true}, true
	case <-ctx.Done():
		return organizationRead{}, false
	}
}

func (directory *AuthorDirectory) refreshInFlight(organization string) bool {
	directory.mutex.Lock()
	defer directory.mutex.Unlock()
	return directory.refreshing[organization]
}

func (directory *AuthorDirectory) markRefreshing(organization string, refreshing bool) {
	directory.mutex.Lock()
	defer directory.mutex.Unlock()
	if refreshing {
		directory.refreshing[organization] = true
		return
	}
	delete(directory.refreshing, organization)
}

func (directory *AuthorDirectory) refresh(ctx context.Context, organization string) (authorCacheEntry, error) {
	state := directory.cacheState(organization)
	if state.fresh || state.retryLater {
		if !state.stored {
			return authorCacheEntry{}, domain.ErrAuthorDirectoryUnavailable
		}
		return state.entry, nil
	}
	members, err := directory.source.Members(ctx, organization)
	if err != nil {
		return directory.recordFailure(ctx, organization, err)
	}
	entry := newAuthorCacheEntry(members, directory.clock.Now())
	directory.mutex.Lock()
	directory.entries[organization] = entry
	delete(directory.failedAt, organization)
	directory.mutex.Unlock()
	return entry, nil
}

func (directory *AuthorDirectory) recordFailure(ctx context.Context, organization string, err error) (authorCacheEntry, error) {
	failedAt := directory.clock.Now()
	directory.mutex.Lock()
	directory.failedAt[organization] = failedAt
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

func (directory *AuthorDirectory) cacheState(organization string) organizationCacheState {
	now := directory.clock.Now()
	directory.mutex.Lock()
	defer directory.mutex.Unlock()
	entry, stored := directory.entries[organization]
	failedAt, failed := directory.failedAt[organization]
	return organizationCacheState{
		entry:      entry,
		stored:     stored,
		fresh:      stored && now.Sub(entry.fetchedAt) < directory.cacheTTL,
		retryLater: failed && now.Sub(failedAt) < domain.AuthorDirectoryRetryInterval,
	}
}

func (directory *AuthorDirectory) outdatedAfterAFailedRefresh(organization string, entry authorCacheEntry) bool {
	now := directory.clock.Now()
	directory.mutex.Lock()
	defer directory.mutex.Unlock()
	failedAt, failed := directory.failedAt[organization]
	return failed && failedAt.After(entry.fetchedAt) && now.Sub(entry.fetchedAt) >= directory.cacheTTL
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
