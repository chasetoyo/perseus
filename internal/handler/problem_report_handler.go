package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service"
)

// ProblemReportHandler takes in the reports drivers send from the app.
type ProblemReportHandler struct {
	service service.ProblemReportService
	log     *zap.Logger
}

// NewProblemReportHandler constructs a ProblemReportHandler.
func NewProblemReportHandler(svc service.ProblemReportService, log *zap.Logger) *ProblemReportHandler {
	return &ProblemReportHandler{service: svc, log: log}
}

// RegisterRoutes wires the route. The middlewares must authenticate the caller
// and resolve their internal UUID.
func (h *ProblemReportHandler) RegisterRoutes(router *gin.RouterGroup, middlewares ...gin.HandlerFunc) {
	router.POST("/me/problem-reports", append(append([]gin.HandlerFunc{}, middlewares...), h.create)...)
}

// Create godoc
// @Summary      Report a problem
// @Description  Stores the driver's note with the app's log. The body may be gzipped
// @Description  (Content-Encoding: gzip) and is at most 4 MiB unpacked.
// @Description
// @Description  Sending the same id again changes nothing and answers 204. Reports are
// @Description  kept for 90 days, the newest 20 per driver, and no endpoint returns them.
// @Tags         Diagnostics
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        report  body  model.ProblemReportInput  true  "The report"
// @Success      204
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      413  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/me/problem-reports [post]
func (h *ProblemReportHandler) create(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	var input model.ProblemReportInput
	if err := c.ShouldBindJSON(&input); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "report too large"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	if err := h.service.Create(c.Request.Context(), userID, input); err != nil {
		if errors.Is(err, model.ErrBadRequest) {
			c.JSON(http.StatusBadRequest, gin.H{"error": badRequestMessage(err)})
			return
		}
		h.log.Error("save problem report", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}
	c.Status(http.StatusNoContent)
}
