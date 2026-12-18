package dto

type ApplyRequest struct {
	JobId       string `json:"jobId" validate:"required,max=255"`
	Status      string `json:"status" validate:"required,max=50"`
	Observation string `json:"observation"`
	Platform    string `json:"platform"`
}
