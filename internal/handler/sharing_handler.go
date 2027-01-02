package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service"
)

// SharingHandler serves following, blocking and who can open a session.
//
// A driver the caller may not know about and one who does not exist both answer
// 404, so an answer never tells the two apart.
type SharingHandler struct {
	service service.SharingService
	log     *zap.Logger
}

// NewSharingHandler constructs a SharingHandler.
func NewSharingHandler(svc service.SharingService, log *zap.Logger) *SharingHandler {
	return &SharingHandler{service: svc, log: log}
}

// RegisterRoutes wires the routes. The middlewares must authenticate the
// caller and resolve their internal UUID.
func (h *SharingHandler) RegisterRoutes(router *gin.RouterGroup, middlewares ...gin.HandlerFunc) {
	r := router.Group("", middlewares...)
	r.GET("/drivers", h.search)
	r.GET("/drivers/:id", h.driver)
	r.GET("/drivers/:id/photo", h.photo)
	r.PUT("/drivers/:id/follow", h.follow)
	r.DELETE("/drivers/:id/follow", h.unfollow)
	r.PUT("/drivers/:id/block", h.block)
	r.DELETE("/drivers/:id/block", h.unblock)

	r.GET("/me/social", h.counts)
	r.GET("/me/following", h.following)
	r.GET("/me/followers", h.followers)
	r.DELETE("/me/followers/:id", h.removeFollower)
	r.GET("/me/follow-requests", h.requests)
	r.PUT("/me/follow-requests/:id", h.accept)
	r.DELETE("/me/follow-requests/:id", h.decline)
	r.GET("/me/blocks", h.blocked)

	// :sessionID, because gin takes one name per position in a path.
	r.PUT("/sessions/:sessionID/visibility", h.setVisibility)
	r.GET("/sessions/:sessionID/shares", h.shares)
	r.PUT("/sessions/:sessionID/shares/:driverID", h.share)
	r.DELETE("/sessions/:sessionID/shares/:driverID", h.unshare)
}

// SearchDrivers godoc
// @Summary      Find a driver by username
// @Description  Public profiles match by how the username starts, from three characters.
// @Description  A private profile is only found by its whole username. Case does not matter.
// @Description  The caller, and anyone blocked either way, is left out.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        username  query  string  true  "Username, or the start of one"
// @Success      200  {object}  model.DriverListResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/drivers [get]
func (h *SharingHandler) search(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	out, err := h.service.Search(c.Request.Context(), caller, c.Query("username"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, model.DriverListResponse{Drivers: out, Limit: len(out), TotalCount: len(out)})
}

// GetDriver godoc
// @Summary      Another driver's profile
// @Description  What the caller may see of a driver. While can_view is false that is a username,
// @Description  a first name with one letter of the last, and nothing else. stats only adds up
// @Description  sessions the caller can open.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Driver UUID"
// @Success      200  {object}  model.DriverProfile
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/drivers/{id} [get]
func (h *SharingHandler) driver(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	driver, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.Driver(c.Request.Context(), caller, driver)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// GetDriverPhoto godoc
// @Summary      Another driver's photo
// @Description  A JPEG. 404 with no photo, or when the caller cannot see the profile.
// @Tags         Sharing
// @Produce      jpeg
// @Security     OAuth2Password
// @Param        id  path  string  true  "Driver UUID"
// @Success      200  {file}  file
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/drivers/{id}/photo [get]
func (h *SharingHandler) photo(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	driver, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.DriverPhoto(c.Request.Context(), caller, driver)
	if err != nil {
		h.fail(c, err)
		return
	}
	// Access can end at any time, so nothing in between may answer for it.
	c.Header("Cache-Control", "private, no-cache")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "image/jpeg", out)
}

// FollowDriver godoc
// @Summary      Follow a driver
// @Description  Follows a public profile at once, and asks to follow a private one. Harmless to
// @Description  repeat. The caller needs a profile of their own.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Driver UUID"
// @Success      200  {object}  model.DriverCard
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/drivers/{id}/follow [put]
func (h *SharingHandler) follow(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	driver, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.Follow(c.Request.Context(), caller, driver)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// UnfollowDriver godoc
// @Summary      Stop following a driver
// @Description  Also takes back a request that has not been answered.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Driver UUID"
// @Success      200  {object}  model.DriverCard
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/drivers/{id}/follow [delete]
func (h *SharingHandler) unfollow(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	driver, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.Unfollow(c.Request.Context(), caller, driver)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// BlockDriver godoc
// @Summary      Block a driver
// @Description  Ends following and shared sessions in both directions. Neither can find the other
// @Description  afterwards. The blocked driver is not told.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Driver UUID"
// @Success      204
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/drivers/{id}/block [put]
func (h *SharingHandler) block(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	driver, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	if err := h.service.Block(c.Request.Context(), caller, driver); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// UnblockDriver godoc
// @Summary      Unblock a driver
// @Description  Nothing that blocking ended comes back.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Driver UUID"
// @Success      204
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/drivers/{id}/block [delete]
func (h *SharingHandler) unblock(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	driver, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	if err := h.service.Unblock(c.Request.Context(), caller, driver); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// GetSocialCounts godoc
// @Summary      The caller's follow counts
// @Description  Followers, drivers followed or asked, and requests waiting for an answer.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Success      200  {object}  model.SocialCounts
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/me/social [get]
func (h *SharingHandler) counts(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	out, err := h.service.Counts(c.Request.Context(), caller)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// ListFollowing godoc
// @Summary      Drivers the caller follows
// @Description  Includes requests still waiting, with following set to requested.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        limit   query  int  false  "Page size, 50 by default and 100 at most"
// @Param        offset  query  int  false  "How many to skip"
// @Success      200  {object}  model.DriverListResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/me/following [get]
func (h *SharingHandler) following(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	var page model.PageParams
	if err := c.ShouldBindQuery(&page); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}
	out, err := h.service.Following(c.Request.Context(), caller, page)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// ListFollowers godoc
// @Summary      The caller's followers
// @Description  Accepted followers, newest first.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        limit   query  int  false  "Page size, 50 by default and 100 at most"
// @Param        offset  query  int  false  "How many to skip"
// @Success      200  {object}  model.DriverListResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/me/followers [get]
func (h *SharingHandler) followers(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	var page model.PageParams
	if err := c.ShouldBindQuery(&page); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}
	out, err := h.service.Followers(c.Request.Context(), caller, page)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// RemoveFollower godoc
// @Summary      Remove a follower
// @Description  They stop seeing a private profile at once, and are not told.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Driver UUID"
// @Success      204
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/me/followers/{id} [delete]
func (h *SharingHandler) removeFollower(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	driver, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	if err := h.service.RemoveFollower(c.Request.Context(), caller, driver); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ListFollowRequests godoc
// @Summary      Follow requests waiting for the caller
// @Description  Newest first.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        limit   query  int  false  "Page size, 50 by default and 100 at most"
// @Param        offset  query  int  false  "How many to skip"
// @Success      200  {object}  model.DriverListResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/me/follow-requests [get]
func (h *SharingHandler) requests(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	var page model.PageParams
	if err := c.ShouldBindQuery(&page); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}
	out, err := h.service.Requests(c.Request.Context(), caller, page)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// AcceptFollowRequest godoc
// @Summary      Accept a follow request
// @Description  404 when it was taken back.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Driver UUID"
// @Success      200  {object}  model.DriverCard
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/me/follow-requests/{id} [put]
func (h *SharingHandler) accept(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	driver, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.AcceptFollower(c.Request.Context(), caller, driver)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// DeclineFollowRequest godoc
// @Summary      Decline a follow request
// @Description  The other driver is not told.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Driver UUID"
// @Success      204
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/me/follow-requests/{id} [delete]
func (h *SharingHandler) decline(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	driver, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	if err := h.service.RemoveFollower(c.Request.Context(), caller, driver); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ListBlocks godoc
// @Summary      Drivers the caller has blocked
// @Description  By username.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Success      200  {object}  model.DriverListResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/me/blocks [get]
func (h *SharingHandler) blocked(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	out, err := h.service.Blocked(c.Request.Context(), caller)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, model.DriverListResponse{Drivers: out, Limit: len(out), TotalCount: len(out)})
}

// SetSessionVisibility godoc
// @Summary      Choose who can open a session
// @Description  profile is whoever can see the driver's profile. private is nobody but the driver
// @Description  and those it was shared with by name. Only for the caller's own sessions.
// @Tags         Sharing
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Param        input  body  model.SetSessionVisibilityInput  true  "Who can open it"
// @Success      200  {object}  model.Session
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{id}/visibility [put]
func (h *SharingHandler) setVisibility(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "sessionID")
	if !ok {
		return
	}
	var input model.SetSessionVisibilityInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}
	out, err := h.service.SetSessionVisibility(c.Request.Context(), caller, session, input.Visibility)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// ListSessionShares godoc
// @Summary      Who a session was shared with
// @Description  Drivers it was shared with by name. Only for the caller's own sessions.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Success      200  {object}  model.SessionSharesResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{id}/shares [get]
func (h *SharingHandler) shares(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "sessionID")
	if !ok {
		return
	}
	out, err := h.service.SessionShares(c.Request.Context(), caller, session)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, model.SessionSharesResponse{Drivers: out})
}

// ShareSession godoc
// @Summary      Share a session with one driver
// @Description  They can open it whatever the profile and the session are set to. Up to 50
// @Description  drivers a session. Returns everyone it is shared with.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Param        driver_id  path  string  true  "Driver UUID"
// @Success      200  {object}  model.SessionSharesResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{id}/shares/{driver_id} [put]
func (h *SharingHandler) share(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "sessionID")
	if !ok {
		return
	}
	driver, ok := pathUUID(c, "driverID")
	if !ok {
		return
	}
	out, err := h.service.ShareSession(c.Request.Context(), caller, session, driver)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, model.SessionSharesResponse{Drivers: out})
}

// UnshareSession godoc
// @Summary      Stop sharing a session with one driver
// @Description  Returns everyone it is still shared with.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Param        driver_id  path  string  true  "Driver UUID"
// @Success      200  {object}  model.SessionSharesResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{id}/shares/{driver_id} [delete]
func (h *SharingHandler) unshare(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "sessionID")
	if !ok {
		return
	}
	driver, ok := pathUUID(c, "driverID")
	if !ok {
		return
	}
	out, err := h.service.UnshareSession(c.Request.Context(), caller, session, driver)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, model.SessionSharesResponse{Drivers: out})
}

func (h *SharingHandler) fail(c *gin.Context, err error) { respondSharingError(c, h.log, err) }

// callerID is who is asking. It answers 401 itself when that is unknown.
func callerID(c *gin.Context) (uuid.UUID, bool) {
	id, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
	}
	return id, ok
}

// pathUUID reads an id from the path, answering 400 itself when it isn't one.
func pathUUID(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return uuid.Nil, false
	}
	return id, true
}

func respondSharingError(c *gin.Context, log *zap.Logger, err error) {
	switch {
	case errors.Is(err, model.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
	case errors.Is(err, model.ErrBadRequest):
		c.JSON(http.StatusBadRequest, gin.H{"error": badRequestMessage(err)})
	default:
		log.Error("sharing request failed", zap.String("route", c.FullPath()), zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	}
}
