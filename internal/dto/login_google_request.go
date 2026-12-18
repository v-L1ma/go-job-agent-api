package dto

type LoginGoogleRequest struct {
	IDToken string `json:"idToken" validate:"required"`
}
