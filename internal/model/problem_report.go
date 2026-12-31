package model

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
)

const (
	maxProblemMessageChars = 2_000
	maxProblemDetailBytes  = 200
)

// ProblemReportInput is what a driver sends from "Report a problem".
type ProblemReportInput struct {
	// ID is made by the app. Sending the same report again with it is harmless.
	ID uuid.UUID `json:"id"`
	// Message is the driver's own words, 1 to 2,000 characters.
	Message string `json:"message"`
	// AppVersion is the version and build, such as "0.1.0+12".
	AppVersion string `json:"app_version"`
	// Platform is the operating system and its version.
	Platform string `json:"platform"`
	// Log is the app's log, oldest line first. May be empty.
	Log string `json:"log"`
}

// Clean trims the text and checks what must be there.
func (p *ProblemReportInput) Clean() error {
	p.Message = strings.TrimSpace(p.Message)
	p.AppVersion = CleanText(p.AppVersion, maxProblemDetailBytes)
	p.Platform = CleanText(p.Platform, maxProblemDetailBytes)
	switch {
	case p.ID == uuid.Nil:
		return fmt.Errorf("id is required: %w", ErrBadRequest)
	case p.Message == "":
		return fmt.Errorf("message is required: %w", ErrBadRequest)
	case len([]rune(p.Message)) > maxProblemMessageChars:
		return fmt.Errorf("message must be at most %d characters: %w", maxProblemMessageChars, ErrBadRequest)
	}
	return nil
}
