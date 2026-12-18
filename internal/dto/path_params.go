package dto

// Path-only request DTOs keep route identifiers out of JSON body binding.
type JobIDParam struct {
	JobID string `param:"jobId" query:"-" json:"-" validate:"required,uuid"`
}

type QuestionIDParam struct {
	QuestionID string `param:"questionId" json:"-" validate:"required,uuid"`
}

type ApplicationIDParam struct {
	ApplicationID string `param:"applicationId" json:"-" validate:"required,uuid"`
}

type AnalysisIDParam struct {
	AnalysisID string `param:"analysisId" json:"-" validate:"required,uuid"`
}

type CVIDParam struct {
	CVID string `param:"cvId" json:"-" validate:"required,uuid"`
}

type PlanIDParam struct {
	PlanID string `param:"planId" json:"-" validate:"required,uuid"`
}

type SearchQueryIDParam struct {
	SearchQueryID string `param:"searchQueryId" json:"-" validate:"required,uuid"`
}

type ExecutionIDParam struct {
	ExecutionID string `param:"executionId" json:"-" validate:"required,uuid"`
}

type SubscriptionIDParam struct {
	SubscriptionID string `param:"subscriptionId" json:"-" validate:"required,uuid"`
}

type UserIDParam struct {
	UserID string `param:"userId" json:"-" validate:"required,uuid"`
}

type RoleIDParam struct {
	RoleID string `param:"id" json:"-" validate:"required,uuid"`
}
