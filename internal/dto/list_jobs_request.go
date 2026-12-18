package dto

// ListJobsRequest contains the query parameters supported by GET /jobs.
type ListJobsRequest struct {
	Limit    string `query:"limit"`
	Cursor   string `query:"cursor"`
	Platform string `query:"platform"`
	Stack    string `query:"stack"`
	Company  string `query:"company"`
}
