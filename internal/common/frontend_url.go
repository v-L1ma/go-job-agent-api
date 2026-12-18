package common

import (
	"os"
	"strings"
)

// FrontendURL retorna a base URL do frontend usada para montar links.
func FrontendURL() string {
	v := strings.TrimRight(strings.TrimSpace(os.Getenv("FRONTEND_URL")), "/")
	if v == "" {
		return "http://localhost:3000"
	}
	return v
}
