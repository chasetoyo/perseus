package dto

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// Response represents the standard API response structure
type Response struct {
	Success   bool        `json:"success"`
	Data      interface{} `json:"data,omitempty"`
	Error     *Error      `json:"error,omitempty"`
	Timestamp time.Time   `json:"timestamp"`
}

// Error represents an API error
type Error struct {
	Code    string      `json:"code"`
	Message string      `json:"message"`
	Details interface{} `json:"details,omitempty"`
}

// NewSuccessResponse creates a new success response
func NewSuccessResponse(data interface{}) *Response {
	return &Response{
		Success:   true,
		Data:      data,
		Timestamp: time.Now().UTC(),
	}
}

// NewErrorResponse creates a new error response
func NewErrorResponse(code string, message string, details interface{}) *Response {
	return &Response{
		Success: false,
		Error: &Error{
			Code:    code,
			Message: message,
			Details: details,
		},
		Timestamp: time.Now().UTC(),
	}
}

// SendSuccess sends a success response with status code 200
func SendSuccess(c *gin.Context, data interface{}) {
	c.JSON(http.StatusOK, NewSuccessResponse(data))
}

// SendCreated sends a success response with status code 201
func SendCreated(c *gin.Context, data interface{}) {
	c.JSON(http.StatusCreated, NewSuccessResponse(data))
}

// SendNoContent sends a success response with status code 204
func SendNoContent(c *gin.Context) {
	c.Status(http.StatusNoContent)
}

// SendError sends an error response with the appropriate status code
func SendError(c *gin.Context, statusCode int, code string, message string, details interface{}) {
	c.JSON(statusCode, NewErrorResponse(code, message, details))
}

// SendBadRequest sends a 400 Bad Request response
func SendBadRequest(c *gin.Context, code string, message string, details interface{}) {
	SendError(c, http.StatusBadRequest, code, message, details)
}

// SendUnauthorized sends a 401 Unauthorized response
func SendUnauthorized(c *gin.Context, message string) {
	if message == "" {
		message = "Unauthorized"
	}
	SendError(c, http.StatusUnauthorized, "unauthorized", message, nil)
}

// SendForbidden sends a 403 Forbidden response
func SendForbidden(c *gin.Context, message string) {
	if message == "" {
		message = "Forbidden"
	}
	SendError(c, http.StatusForbidden, "forbidden", message, nil)
}

// SendNotFound sends a 404 Not Found response
func SendNotFound(c *gin.Context, resource string) {
	message := "The requested resource was not found"
	if resource != "" {
		message = resource + " not found"
	}
	SendError(c, http.StatusNotFound, "not_found", message, nil)
}

// SendPaginatedResponse sends a paginated success response with metadata
func SendPaginatedResponse(c *gin.Context, data interface{}, page, limit int, total int) {
	response := struct {
		Success   bool        `json:"success"`
		Data      interface{} `json:"data"`
		Pagination struct {
			Page     int   `json:"page"`
			Limit    int   `json:"limit"`
			Total    int   `json:"total"`
			Pages    int   `json:"pages"`
			HasNext  bool  `json:"has_next"`
			HasPrev  bool  `json:"has_prev"`
		} `json:"pagination"`
		Timestamp time.Time `json:"timestamp"`
	}{
		Success:   true,
		Data:      data,
		Pagination: struct {
			Page     int   `json:"page"`
			Limit    int   `json:"limit"`
			Total    int   `json:"total"`
			Pages    int   `json:"pages"`
			HasNext  bool  `json:"has_next"`
			HasPrev  bool  `json:"has_prev"`
		}{
			Page:    page,
			Limit:   limit,
			Total:   total,
			Pages:   (total + limit - 1) / limit, // Ceiling division
			HasNext: page*limit < total,
			HasPrev: page > 1,
		},
		Timestamp: time.Now().UTC(),
	}
	
	c.JSON(http.StatusOK, response)
}

// SendInternalServerError sends a 500 Internal Server Error response
func SendInternalServerError(c *gin.Context, err error) {
	// In production, you might want to log the actual error but not expose it to the client
	SendError(c, http.StatusInternalServerError, "internal_error", "Internal server error", nil)
}
