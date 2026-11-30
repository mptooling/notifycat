package bitbucket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

const (
	// MemberPageLen is the largest page size the workspace members list accepts.
	MemberPageLen = 100
	// MaxMemberPages bounds how many pages ListWorkspaceMembers reads.
	MaxMemberPages    = 50
	workspacesSegment = "workspaces"
	membersSegment    = "members"
	// memberProbePageLen keeps the access check of ReadWorkspaceMembersPage small.
	memberProbePageLen = 1
	// memberPageMaxRespMiB allows about 40 KiB for each of the MemberPageLen entries of a page.
	memberPageMaxRespMiB = 4
)

// ErrInvalidEmail is returned before any request when an email has a character
// that could change the members filter.
var ErrInvalidEmail = errors.New("bitbucket: email has a character the members filter cannot take")

var bracedUUIDPattern = regexp.MustCompile(`^\{[0-9a-fA-F-]{36}\}$`)

// Member is a Bitbucket user as the members and users endpoints return it.
type Member struct {
	AccountID   string `json:"account_id"`
	UUID        string `json:"uuid"`
	Nickname    string `json:"nickname"`
	DisplayName string `json:"display_name"`
}

// WorkspaceMembers is the result of ListWorkspaceMembers. Truncated is true when
// the page cap stopped the read while Bitbucket still had a next page.
type WorkspaceMembers struct {
	Members   []Member
	Truncated bool
}

// ListWorkspaceMembers reads the members of a workspace, page by page, up to
// MaxMemberPages pages.
func (c *Client) ListWorkspaceMembers(ctx context.Context, workspace string) (WorkspaceMembers, error) {
	const method = "list-workspace-members"
	next := fmt.Sprintf("/workspaces/%s/members?pagelen=%d", url.PathEscape(workspace), MemberPageLen)
	var result WorkspaceMembers
	for pageNumber := 0; next != ""; pageNumber++ {
		if pageNumber == MaxMemberPages {
			result.Truncated = true
			break
		}
		if pageNumber > 0 {
			if err := c.requireMembersPage(next, workspace, method); err != nil {
				return WorkspaceMembers{}, err
			}
		}
		values, nextURL, err := c.getPaginated(ctx, next, method, memberPageMaxRespMiB<<20)
		if err != nil {
			return WorkspaceMembers{}, err
		}
		members, err := decodeMemberEntries(values, method)
		if err != nil {
			return WorkspaceMembers{}, err
		}
		result.Members = append(result.Members, members...)
		next = nextURL
	}
	return result, nil
}

// ReadWorkspaceMembersPage reads one small members page of the workspace to
// prove that the token can read the list. It does not follow next.
func (c *Client) ReadWorkspaceMembersPage(ctx context.Context, workspace string) error {
	target := fmt.Sprintf("/workspaces/%s/members?pagelen=%d", url.PathEscape(workspace), memberProbePageLen)
	_, _, err := c.getPaginated(ctx, target, "read-workspace-members-page", memberPageMaxRespMiB<<20)
	return err
}

// GetUser reads one user by account_id or by a braced {uuid}.
func (c *Client) GetUser(ctx context.Context, selectedUser string) (Member, error) {
	const method = "get-user"
	body, err := c.get(ctx, "/users/"+url.PathEscape(selectedUser), method, defaultMaxRespMiB<<20)
	if err != nil {
		return Member{}, err
	}
	var member Member
	if err := json.Unmarshal(body, &member); err != nil {
		return Member{}, fmt.Errorf("bitbucket: %s: decode: %w", method, err)
	}
	return member, nil
}

// FindWorkspaceMembersByEmail asks Bitbucket for the workspace members with the
// given email. It reads the first page only. Bitbucket applies the filter only for an admin, an integration or
// a workspace token.
func (c *Client) FindWorkspaceMembersByEmail(ctx context.Context, workspace, email string) ([]Member, error) {
	const method = "find-workspace-members-by-email"
	if err := validateFilterEmail(email); err != nil {
		return nil, err
	}
	query := url.Values{"q": {fmt.Sprintf(`user.email IN ("%s")`, email)}}
	target := fmt.Sprintf("/workspaces/%s/members?%s", url.PathEscape(workspace), query.Encode())
	values, _, err := c.getPaginated(ctx, target, method, memberPageMaxRespMiB<<20)
	if err != nil {
		return nil, err
	}
	return decodeMemberEntries(values, method)
}

func validateFilterEmail(email string) error {
	if email == "" {
		return fmt.Errorf("bitbucket: the email is empty, so it cannot go in the members filter: %w", ErrInvalidEmail)
	}
	for position, character := range email {
		if character == '"' || character == '(' || character == ')' || character == '\\' ||
			unicode.IsSpace(character) || unicode.IsControl(character) {
			return fmt.Errorf("%w: %q at position %d", ErrInvalidEmail, character, position)
		}
	}
	return nil
}

func decodeMemberEntries(values json.RawMessage, method string) ([]Member, error) {
	if len(values) == 0 {
		return nil, nil
	}
	var entries []struct {
		User Member `json:"user"`
	}
	if err := json.Unmarshal(values, &entries); err != nil {
		return nil, fmt.Errorf("bitbucket: %s: decode: %w", method, err)
	}
	members := make([]Member, 0, len(entries))
	for _, entry := range entries {
		members = append(members, entry.User)
	}
	return members, nil
}

func (c *Client) requireMembersPage(target, workspace, method string) error {
	if strings.HasPrefix(target, "/") {
		target = c.baseURL + target
	}
	targetURL, targetErr := url.Parse(target)
	baseURL, baseErr := url.Parse(c.baseURL)
	if targetErr != nil || baseErr != nil || targetURL.Scheme != baseURL.Scheme || targetURL.Host != baseURL.Host {
		return fmt.Errorf("bitbucket: %s: next page is on another host", method)
	}
	if !isMembersPath(targetURL.Path, strings.TrimSuffix(baseURL.Path, "/"), workspace) {
		return fmt.Errorf("bitbucket: %s: next page is not a members page of the workspace", method)
	}
	return nil
}

func isMembersPath(path, basePath, workspace string) bool {
	relativePath, underBasePath := cutPrefixFold(path, basePath)
	if !underBasePath {
		return false
	}
	segments := strings.Split(relativePath, "/")
	return len(segments) == 4 && segments[0] == "" &&
		strings.EqualFold(segments[1], workspacesSegment) &&
		isWorkspaceSegment(segments[2], workspace) &&
		strings.EqualFold(segments[3], membersSegment)
}

func isWorkspaceSegment(segment, workspace string) bool {
	return strings.EqualFold(segment, workspace) || bracedUUIDPattern.MatchString(segment)
}

func cutPrefixFold(value, prefix string) (string, bool) {
	if len(value) < len(prefix) || !strings.EqualFold(value[:len(prefix)], prefix) {
		return "", false
	}
	return value[len(prefix):], true
}
