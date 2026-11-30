package domain

// Names and reason words of the agent api section of the doctor report.
const (
	AgentAPISectionName     = "agent api"
	AuthorDirectoryCheck    = "author directory"
	AuthorDirectoryNoToken  = "BITBUCKET_TOKEN not set"
	AuthorDirectoryNoGitHub = "not supported for GitHub yet"

	AuthorDirectoryNoWorkspaces   = "no mapped workspaces"
	AuthorDirectoryReadableFormat = "%d workspaces readable"

	AuthorReasonUnauthorized  = "unauthorized"
	AuthorReasonForbidden     = "forbidden"
	AuthorReasonNotFound      = "not_found"
	AuthorReasonRequestFailed = "request_failed"
)
