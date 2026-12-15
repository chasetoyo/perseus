package handler_test

import (
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"

	"perseus/internal/handler"
)

// /sessions/changes sits beside /sessions/:sessionID. Registering both must
// not panic, and the static path must reach its own handler rather than be
// read as a session called "changes".
func TestRegisterRoutes_ChangeFeedBesideSessionID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	h := handler.NewTelemetryHandler(handler.TelemetryHandlerDeps{Log: zap.NewNop()})

	assert.NotPanics(t, func() { h.RegisterRoutes(router.Group("")) })

	found := false
	for _, r := range router.Routes() {
		if r.Method == "GET" && r.Path == "/sessions/changes" {
			found = true
			assert.True(t, strings.HasSuffix(r.Handler, "listSessionChanges-fm"), r.Handler)
		}
	}
	assert.True(t, found)
}
