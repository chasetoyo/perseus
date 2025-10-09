package handlers

import (
	"fmt"
	"perseus/internal/api/dto"
	"perseus/internal/models"
	"perseus/internal/service"
	"perseus/pkg/logger"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type TrackHandler struct {
	*BaseHandler
	service *service.ServiceContainer
}

func NewTrackHandler(services *service.ServiceContainer, logger *logger.Logger) *TrackHandler {
	return &TrackHandler{
		BaseHandler: NewBaseHandler(services, logger),
	}
}

// CreateTrack handles creating a new track
// @Summary Create a new track
// @Description Create a new track with the provided information
// @Tags tracks
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param input body dto.CreateTrackRequest true "Track data"
// @Success 201 {object} dto.Response{data=dto.TrackResponse}
// @Failure 400 {object} dto.Response
// @Failure 401 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/tracks [post]
func (h *TrackHandler) CreateTrack(c *gin.Context) {
	var req dto.CreateTrackRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	// Validate request
	if err := req.Validate(); err != nil {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	// Convert request to model
	trackModel := req.ToTrackModel()

	// Create track
	if err := h.service.TrackService.CreateTrack(c.Request.Context(), trackModel); err != nil {
		h.HandleError(c, err)
		return
	}

	// Convert to response and send
	response := dto.ToTrackResponse(trackModel, false)
	dto.SendSuccess(c, response)
}

// GetTrack gets a track by ID
// @Summary Get a track
// @Description Get a track by ID with optional includes
// @Tags tracks
// @Produce json
// @Param id path string true "Track ID"
// @Param include query string false "Comma-separated list of relationships to include (outlines)" Enums(outlines)
// @Failure 400 {object} dto.Response
// @Failure 404 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/tracks/{id} [get]
func (h *TrackHandler) GetTrack(c *gin.Context) {
	trackID := c.Param("id")
	if _, err := uuid.Parse(trackID); err != nil {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	includeOutlines := c.Query("include") == "outlines"

	track, err := h.service.TrackService.GetTrackByID(c.Request.Context(), trackID)
	if err != nil {
		h.HandleError(c, err)
		return
	}

	// If outlines are requested, fetch them separately
	// var outlines []*models.Outline
	if includeOutlines {
		// TODO: Finish this outline part
		// outlines, err = h.service.TrackService.GetTrackOutlines(c.Request.Context(), trackID)
		// if err != nil {
		// 	h.HandleError(c, err)
		// 	return
		// }
		// track.Outlines = outlines
	}

	dto.SendSuccess(c, dto.ToTrackResponse(track, includeOutlines))
}

// @Success 200 {object} dto.Response{data=[]dto.TrackResponse}
// @Failure 400 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/tracks [get]
func (h *TrackHandler) ListTracks(c *gin.Context) {
	page, limit, err := h.parsePagination(c)
	if err != nil {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	search := c.Query("search")
	country := c.Query("country")

	tracks, total, err := h.service.TrackService.ListTracks(c.Request.Context(), page, limit)
	if err != nil {
		h.HandleError(c, err)
		return
	}

	// Apply filters
	var filteredTracks []*models.Track
	for _, track := range tracks {
		if search != "" && !contains(track.Name, search) && !contains(track.Description, search) {
			continue
		}
		if country != "" && track.Country != country {
			continue
		}
		filteredTracks = append(filteredTracks, track)
	}

	// Convert to response
	response := make([]*dto.TrackResponse, 0, len(filteredTracks))
	for _, track := range filteredTracks {
		response = append(response, dto.ToTrackResponse(track, false))
	}

	dto.SendPaginatedResponse(c, response, page, limit, int(total))
}

// parsePagination parses pagination parameters from the request
func (h *TrackHandler) parsePagination(c *gin.Context) (int, int, error) {
	page := 1
	limit := 20

	if p := c.Query("page"); p != "" {
		if p, err := strconv.Atoi(p); err == nil && p > 0 {
			page = p
		} else {
			return 0, 0, fmt.Errorf("invalid page parameter")
		}
	}

	if l := c.Query("limit"); l != "" {
		if l, err := strconv.Atoi(l); err == nil && l > 0 && l <= 100 {
			limit = l
		} else {
			return 0, 0, fmt.Errorf("invalid limit parameter")
		}
	}

	return page, limit, nil
}

// contains checks if a string contains another string (case-insensitive)
func contains(s, substr string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(substr))
}
