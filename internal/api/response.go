package api

import "github.com/labstack/echo/v5"

// JSONError writes the API's existing error envelope.
func JSONError(c *echo.Context, status int, message string) error {
	return c.JSON(status, map[string]string{"error": message})
}
