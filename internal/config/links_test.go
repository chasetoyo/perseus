package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLinkBaseURL(t *testing.T) {
	for _, c := range []struct {
		env, raw, want string
		refused        bool
	}{
		{env: "development", want: "http://localhost:8080"},
		{env: "production"},
		{env: "production", raw: "https://links.example.com/", want: "https://links.example.com"},
		{env: "development", raw: "http://10.0.2.2:8080", want: "http://10.0.2.2:8080"},
		{env: "production", raw: "http://links.example.com", refused: true},
		{env: "production", raw: "links.example.com", refused: true},
	} {
		t.Setenv("LINK_BASE_URL", c.raw)
		cfg := &Config{Environment: c.env, Port: "8080"}
		err := cfg.loadLinkBaseURL()
		assert.Equal(t, c.refused, err != nil, c.raw)
		assert.Equal(t, c.want, cfg.LinkBaseURL, c.raw)
	}
}
