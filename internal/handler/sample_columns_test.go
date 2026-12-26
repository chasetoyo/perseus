package handler_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin/binding"
	"github.com/stretchr/testify/assert"

	"perseus/internal/model"
)

func TestTelemetryQueryParams_Columns(t *testing.T) {
	for query, valid := range map[string]bool{
		"limit=5&offset=0":      true,
		"format=columns":        true,
		"format=columns&hz=10":  true,
		"format=columns&hz=101": false,
		"format=columns&hz=-1":  false,
		"format=rows":           false,
	} {
		var params model.TelemetryQueryParams
		err := binding.Query.Bind(httptest.NewRequest(http.MethodGet, "/?"+query, nil), &params)
		assert.Equal(t, valid, err == nil, "%s: %v", query, err)
	}
}
