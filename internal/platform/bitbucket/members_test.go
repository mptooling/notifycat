package bitbucket_test

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mptooling/notifycat/internal/platform/bitbucket"
)

const memberJSON = `{"user":{"type":"user","account_id":"557058:aaaa","uuid":"{6a1b}","nickname":"alice","display_name":"Alice A"}}`

func TestListWorkspaceMembers_FollowsNext(t *testing.T) {
	var requests atomic.Int32
	var baseURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1:
			assert.Equal(t, "/workspaces/acme/members", r.URL.Path)
			assert.Equal(t, "100", r.URL.Query().Get("pagelen"), "the first request asks for the largest page")
			_, _ = io.WriteString(w, `{"values":[`+memberJSON+`],"next":"`+baseURL+`/workspaces/acme/members?page=2"}`)
		default:
			_, _ = io.WriteString(w, `{"values":[{"user":{"account_id":"557058:bbbb","uuid":"{7c2d}","nickname":"bob","display_name":"Bob B"}}]}`)
		}
	}))
	defer server.Close()
	baseURL = server.URL
	client := bitbucket.NewClient(server.Client(), "tok", "", bitbucket.WithBaseURL(server.URL))

	got, err := client.ListWorkspaceMembers(context.Background(), "acme")

	require.NoError(t, err)
	assert.Equal(t, []bitbucket.Member{
		{AccountID: "557058:aaaa", UUID: "{6a1b}", Nickname: "alice", DisplayName: "Alice A"},
		{AccountID: "557058:bbbb", UUID: "{7c2d}", Nickname: "bob", DisplayName: "Bob B"},
	}, got.Members)
	assert.False(t, got.Truncated)
	assert.Equal(t, int32(2), requests.Load())
}

func TestListWorkspaceMembers_StopsAtThePageCap(t *testing.T) {
	var requests atomic.Int32
	var baseURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		next := `,"next":"` + baseURL + `/workspaces/acme/members?page=more"`
		if requests.Add(1) > bitbucket.MaxMemberPages+5 {
			next = ""
		}
		_, _ = io.WriteString(w, `{"values":[`+memberJSON+`]`+next+`}`)
	}))
	defer server.Close()
	baseURL = server.URL
	client := bitbucket.NewClient(server.Client(), "tok", "", bitbucket.WithBaseURL(server.URL))

	got, err := client.ListWorkspaceMembers(context.Background(), "acme")

	require.NoError(t, err)
	assert.Equal(t, int32(bitbucket.MaxMemberPages), requests.Load())
	assert.Len(t, got.Members, bitbucket.MaxMemberPages)
	assert.True(t, got.Truncated, "a list cut by the cap must say so")
}

func TestListWorkspaceMembers_ExactlyTheCapWithoutNextIsNotTruncated(t *testing.T) {
	var requests atomic.Int32
	var baseURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		page := requests.Add(1)
		next := ""
		if page < bitbucket.MaxMemberPages {
			next = `,"next":"` + baseURL + `/workspaces/acme/members?page=more"`
		}
		_, _ = io.WriteString(w, `{"values":[`+memberJSON+`]`+next+`}`)
	}))
	defer server.Close()
	baseURL = server.URL
	client := bitbucket.NewClient(server.Client(), "tok", "", bitbucket.WithBaseURL(server.URL))

	got, err := client.ListWorkspaceMembers(context.Background(), "acme")

	require.NoError(t, err)
	assert.Equal(t, int32(bitbucket.MaxMemberPages), requests.Load())
	assert.False(t, got.Truncated, "the last allowed page has no next, so nothing was cut")
}

func TestListWorkspaceMembers_RefusesANextPageOnAnotherHost(t *testing.T) {
	var foreignRequests atomic.Int32
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		foreignRequests.Add(1)
		_, _ = io.WriteString(w, `{"values":[]}`)
	}))
	defer foreign.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"values":[`+memberJSON+`],"next":"`+foreign.URL+`/workspaces/acme/members?page=2"}`)
	}))
	defer server.Close()
	client := bitbucket.NewClient(server.Client(), "tok", "", bitbucket.WithBaseURL(server.URL))

	_, err := client.ListWorkspaceMembers(context.Background(), "acme")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "another host")
	assert.Zero(t, foreignRequests.Load(), "the credential must not reach a host the base URL does not name")
}

func TestListWorkspaceMembers_EscapesTheWorkspace(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/workspaces/a%2Fb%3Fc/members", r.URL.EscapedPath())
		_, _ = io.WriteString(w, `{"values":[]}`)
	})

	_, err := client.ListWorkspaceMembers(context.Background(), "a/b?c")

	require.NoError(t, err)
}

func TestListWorkspaceMembers_BasicAuth(t *testing.T) {
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("user@example.com:tok"))
	client := newTestClientAs(t, "user@example.com", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, want, r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{"values":[]}`)
	})

	_, err := client.ListWorkspaceMembers(context.Background(), "acme")

	require.NoError(t, err)
}

func TestListWorkspaceMembers_ForbiddenIsAPIError(t *testing.T) {
	client := newTestClient(t, errorHandler(http.StatusForbidden, "no access"))

	_, err := client.ListWorkspaceMembers(context.Background(), "acme")

	var apiErr *bitbucket.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusForbidden, apiErr.Status)
	assert.NotContains(t, err.Error(), "tok", "the credential must never reach error text")
}

func TestListWorkspaceMembers_DecodeErrorKeepsTheBodyOut(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"values":[{"user":"secret-body-text"}]}`)
	})

	_, err := client.ListWorkspaceMembers(context.Background(), "acme")

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret-body-text")
}

func TestGetUser_EscapesTheBracedUUID(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/users/%7B6a1b%7D", r.URL.EscapedPath(), "the braces of a uuid are escaped in the path")
		_, _ = io.WriteString(w, `{"type":"user","account_id":"557058:aaaa","uuid":"{6a1b}","nickname":"alice","display_name":"Alice A"}`)
	})

	got, err := client.GetUser(context.Background(), "{6a1b}")

	require.NoError(t, err)
	assert.Equal(t, bitbucket.Member{AccountID: "557058:aaaa", UUID: "{6a1b}", Nickname: "alice", DisplayName: "Alice A"}, got)
}

func TestGetUser_EscapesASlashInTheValue(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/users/a%2Fb", r.URL.EscapedPath())
		_, _ = io.WriteString(w, `{}`)
	})

	_, err := client.GetUser(context.Background(), "a/b")

	require.NoError(t, err)
}

func TestGetUser_NotFoundIsAPIError(t *testing.T) {
	client := newTestClient(t, errorHandler(http.StatusNotFound, "no such user"))

	_, err := client.GetUser(context.Background(), "557058:aaaa")

	var apiErr *bitbucket.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusNotFound, apiErr.Status)
}

func TestFindWorkspaceMembersByEmail_SendsTheFilter(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/workspaces/acme/members", r.URL.Path)
		assert.Equal(t, `user.email IN ("alice@example.com")`, r.URL.Query().Get("q"))
		_, _ = io.WriteString(w, `{"values":[`+memberJSON+`]}`)
	})

	got, err := client.FindWorkspaceMembersByEmail(context.Background(), "acme", "alice@example.com")

	require.NoError(t, err)
	assert.Equal(t, []bitbucket.Member{{AccountID: "557058:aaaa", UUID: "{6a1b}", Nickname: "alice", DisplayName: "Alice A"}}, got)
}

func TestFindWorkspaceMembersByEmail_EscapesTheWorkspace(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/workspaces/a%2Fb/members", r.URL.EscapedPath())
		_, _ = io.WriteString(w, `{"values":[]}`)
	})

	_, err := client.FindWorkspaceMembersByEmail(context.Background(), "a/b", "alice@example.com")

	require.NoError(t, err)
}

func TestFindWorkspaceMembersByEmail_ForbiddenIsAPIError(t *testing.T) {
	client := newTestClient(t, errorHandler(http.StatusForbidden, "not an admin"))

	_, err := client.FindWorkspaceMembersByEmail(context.Background(), "acme", "alice@example.com")

	var apiErr *bitbucket.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusForbidden, apiErr.Status)
}

func TestFindWorkspaceMembersByEmail_RefusesQueryCharacters(t *testing.T) {
	testCases := []struct {
		name         string
		email        string
		wantFragment string
	}{
		{name: "double quote", email: `a"b@x.y`, wantFragment: `'"' at position 1`},
		{name: "closing bracket", email: `a)b@x.y`, wantFragment: `')' at position 1`},
		{name: "opening bracket", email: `a(b@x.y`, wantFragment: `'(' at position 1`},
		{name: "backslash", email: `a\b@x.y`, wantFragment: `'\\' at position 1`},
		{name: "space", email: `a b@x.y`, wantFragment: `' ' at position 1`},
		{name: "tab", email: "a\tb@x.y", wantFragment: `'\t' at position 1`},
		{name: "newline", email: "a\nb@x.y", wantFragment: `'\n' at position 1`},
		{name: "control character", email: "a\x00b@x.y", wantFragment: `'\x00' at position 1`},
		{name: "empty", email: "", wantFragment: "the email is empty"},
		{name: "filter injection", email: `a@x.y") OR user.email != ("`, wantFragment: `'"' at position 5`},
		{name: "after a multi-byte character", email: `é"b@x.y`, wantFragment: `'"' at position 2`},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var requests atomic.Int32
			client := newTestClient(t, func(http.ResponseWriter, *http.Request) { requests.Add(1) })

			got, err := client.FindWorkspaceMembersByEmail(context.Background(), "acme", testCase.email)

			require.ErrorIs(t, err, bitbucket.ErrInvalidEmail)
			assert.Nil(t, got)
			assert.Zero(t, requests.Load(), "a refused email must not reach the server")
			assert.Contains(t, err.Error(), testCase.wantFragment, "the error names the character and its byte offset")
			assert.NotContains(t, err.Error(), "x.y", "the email must not appear in error text")
		})
	}
}

func TestListWorkspaceMembers_AnEmptyPageIsNoError(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"size":0}`)
	})

	got, err := client.ListWorkspaceMembers(context.Background(), "acme")

	require.NoError(t, err)
	assert.Empty(t, got.Members)
}

func TestListWorkspaceMembers_RefusesANextPageOnAnotherPath(t *testing.T) {
	testCases := []struct {
		name string
		next func(baseURL string) string
	}{
		{name: "same host, other path", next: func(baseURL string) string { return baseURL + "/anything/else?x=1" }},
		{name: "same host, extra segments", next: func(baseURL string) string { return baseURL + "/workspaces/acme/x/members?page=2" }},
		{name: "same host, no workspace", next: func(baseURL string) string { return baseURL + "/workspaces//members?page=2" }},
		{name: "same host, other workspace", next: func(baseURL string) string { return baseURL + "/workspaces/other/members?page=2" }},
		{name: "same host, dot dot", next: func(baseURL string) string { return baseURL + "/workspaces/../members?page=2" }},
		{name: "same host, escaped dot dot", next: func(baseURL string) string { return baseURL + "/workspaces/%2e%2e/members?page=2" }},
		{name: "same host, dot", next: func(baseURL string) string { return baseURL + "/workspaces/./members?page=2" }},
		{name: "same host, escaped dot", next: func(baseURL string) string { return baseURL + "/workspaces/%2E/members?page=2" }},
		{name: "same host, braced uuid too short", next: func(baseURL string) string { return baseURL + "/workspaces/%7B6a1b2c3d%7D/members?page=2" }},
		{name: "same host, braced value that is not hex", next: func(baseURL string) string {
			return baseURL + "/workspaces/%7Bzzzzzzzz-1111-4222-8333-444455556666%7D/members?page=2"
		}},
		{name: "relative, other path", next: func(string) string { return "/anything/else" }},
		{name: "relative with two slashes", next: func(string) string { return "//evil.example/workspaces/acme/members" }},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var requests atomic.Int32
			var baseURL string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				_, _ = io.WriteString(w, `{"values":[`+memberJSON+`],"next":"`+testCase.next(baseURL)+`"}`)
			}))
			defer server.Close()
			baseURL = server.URL
			client := bitbucket.NewClient(server.Client(), "tok", "", bitbucket.WithBaseURL(server.URL))

			_, err := client.ListWorkspaceMembers(context.Background(), "acme")

			require.Error(t, err)
			assert.Contains(t, err.Error(), "next page is not a members page of the workspace")
			assert.Equal(t, int32(1), requests.Load(), "the credential goes only to the members path")
		})
	}
}

func TestListWorkspaceMembers_FollowsANextPageUnderABasePath(t *testing.T) {
	var requests atomic.Int32
	var serverURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/2.0/workspaces/acme/members", r.URL.Path)
		next := ""
		if requests.Add(1) == 1 {
			next = `,"next":"` + serverURL + `/2.0/workspaces/acme/members?page=2"`
		}
		_, _ = io.WriteString(w, `{"values":[`+memberJSON+`]`+next+`}`)
	}))
	defer server.Close()
	serverURL = server.URL
	client := bitbucket.NewClient(server.Client(), "tok", "", bitbucket.WithBaseURL(server.URL+"/2.0"))

	got, err := client.ListWorkspaceMembers(context.Background(), "acme")

	require.NoError(t, err)
	assert.Len(t, got.Members, 2)
}

func TestReadWorkspaceMembersPage_ReadsOneSmallPage(t *testing.T) {
	var requests atomic.Int32
	var baseURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.Equal(t, "/workspaces/acme/members", r.URL.Path)
		assert.Equal(t, "1", r.URL.Query().Get("pagelen"))
		_, _ = io.WriteString(w, `{"values":[`+memberJSON+`],"next":"`+baseURL+`/workspaces/acme/members?page=2"}`)
	}))
	defer server.Close()
	baseURL = server.URL
	client := bitbucket.NewClient(server.Client(), "tok", "", bitbucket.WithBaseURL(server.URL))

	err := client.ReadWorkspaceMembersPage(context.Background(), "acme")

	require.NoError(t, err)
	assert.Equal(t, int32(1), requests.Load(), "the next page is not read")
}

func TestReadWorkspaceMembersPage_ForbiddenIsAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	client := bitbucket.NewClient(server.Client(), "tok", "", bitbucket.WithBaseURL(server.URL))

	err := client.ReadWorkspaceMembersPage(context.Background(), "acme")

	var apiErr *bitbucket.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusForbidden, apiErr.Status)
}

func TestListWorkspaceMembers_FollowsANextPageThatNamesTheWorkspaceByUUID(t *testing.T) {
	var requests atomic.Int32
	var serverURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next := ""
		if requests.Add(1) == 1 {
			next = `,"next":"` + serverURL + `/workspaces/%7B6a1b2c3d-1111-4222-8333-444455556666%7D/members?page=2"`
		} else {
			assert.Equal(t, "/workspaces/{6a1b2c3d-1111-4222-8333-444455556666}/members", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"values":[`+memberJSON+`]`+next+`}`)
	}))
	defer server.Close()
	serverURL = server.URL
	client := bitbucket.NewClient(server.Client(), "tok", "", bitbucket.WithBaseURL(server.URL))

	got, err := client.ListWorkspaceMembers(context.Background(), "acme")

	require.NoError(t, err)
	assert.Len(t, got.Members, 2)
	assert.Equal(t, int32(2), requests.Load())
}

func TestListWorkspaceMembers_FollowsANextPageThatNamesTheWorkspaceInOtherCase(t *testing.T) {
	var requests atomic.Int32
	var serverURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		next := ""
		if requests.Add(1) == 1 {
			next = `,"next":"` + serverURL + `/WORKSPACES/Acme/Members?page=2"`
		}
		_, _ = io.WriteString(w, `{"values":[`+memberJSON+`]`+next+`}`)
	}))
	defer server.Close()
	serverURL = server.URL
	client := bitbucket.NewClient(server.Client(), "tok", "", bitbucket.WithBaseURL(server.URL))

	got, err := client.ListWorkspaceMembers(context.Background(), "acme")

	require.NoError(t, err)
	assert.Len(t, got.Members, 2)
	assert.Equal(t, int32(2), requests.Load())
}
