package handler

import (
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service"
)

// maxImportFieldBytes caps a text field of the multipart form. Options are a
// UUID or a name; anything longer is not one.
const maxImportFieldBytes = 1024

// ImportHandler serves telemetry file import.
type ImportHandler struct {
	service service.ImportService
	log     *zap.Logger
}

// NewImportHandler constructs an ImportHandler.
func NewImportHandler(svc service.ImportService, log *zap.Logger) *ImportHandler {
	return &ImportHandler{service: svc, log: log}
}

// RegisterRoutes wires the import route into the router group. Pass the auth
// middlewares as separate arguments, as for the other handlers.
func (h *ImportHandler) RegisterRoutes(router *gin.RouterGroup, middlewares ...gin.HandlerFunc) {
	chain := append(append([]gin.HandlerFunc{}, middlewares...), h.importFile)
	router.POST("/sessions/import", chain...)
}

// ImportFile godoc
// @Summary      Import a telemetry file as a session
// @Description  Upload a telemetry log and it appears as a session in the driver's
// @Description  history. Two formats are read, told apart by content: RaceRender CSV
// @Description  (TrackAddict, RaceBox, Harry's LapTimer and many other loggers) and
// @Description  Racelogic VBO (VBOX, RaceBox, Porsche Track Precision and others).
// @Description
// @Description  Send multipart/form-data with the file in a part named "file", or the
// @Description  raw file as the request body. The file's name, which can carry its date, is
// @Description  read from the part or from the filename parameter. Options may be
// @Description  query parameters or, in multipart, text parts placed before the file.
// @Description
// @Description  CSV columns are found by name, so files from different apps and in different
// @Description  units (mph, km/h, m/s, knots) are accepted. Only time, latitude and
// @Description  longitude are required. Rows without a valid position are skipped and
// @Description  counted rather than failing the import.
// @Description
// @Description  Which track the session belongs to is worked out from the file: the
// @Description  logger's finish point, its split points and the lap length are compared
// @Description  with every layout the driver can see. If one fits, the session is filed
// @Description  under it. If the track is known but this layout is not, a private layout
// @Description  is added to that track. If nothing nearby is known, a private track and
// @Description  layout are created from the laps. The track object in the response says
// @Description  which happened. Pass track_config_id to skip all of this.
// @Description
// @Description  Importing the same file again returns the first session with
// @Description  already_imported=true; nothing is duplicated. With dry_run=true
// @Description  nothing is written, and the response says what an import would do,
// @Description  already_imported included.
// @Description
// @Description  The session summary is computed in the background, so poll the session
// @Description  until it appears.
// @Tags         Telemetry
// @Accept       multipart/form-data
// @Accept       text/csv
// @Accept       application/octet-stream
// @Produce      json
// @Security     OAuth2Password
// @Param        file             formData  file    true   "RaceRender CSV or VBO file"
// @Param        filename         query     string  false  "The file's name, when it is sent as the raw body"
// @Param        session_type     query     string  false  "circuit (default), hill_climb, free_drive or drag. Only circuit sessions are matched to a track."
// @Param        track_config_id  query     string  false  "File the session under this layout instead of detecting one"
// @Param        vehicle_id       query     string  false  "Vehicle the session was driven in; omit for the default vehicle, or 'null' for none"
// @Param        track_name       query     string  false  "Name for a track created by this import"
// @Param        layout_name      query     string  false  "Name for a layout created by this import"
// @Param        dry_run          query     bool    false  "Report what would happen without writing anything"
// @Success      201              {object}  model.ImportResult
// @Success      200              {object}  model.ImportResult
// @Failure      400              {object}  model.ErrorResponse
// @Failure      401              {object}  model.ErrorResponse
// @Failure      413              {object}  model.ErrorResponse
// @Failure      429              {object}  model.ErrorResponse
// @Failure      500              {object}  model.ErrorResponse
// @Router       /api/v1/sessions/import [post]
func (h *ImportHandler) importFile(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	opts := model.ImportOptions{FileName: c.Query("filename")}
	if err := applyImportOption(&opts, queryValues(c)); err != nil {
		h.respond(c, err)
		return
	}

	var (
		result *model.ImportResult
		err    error
	)
	if c.ContentType() == "multipart/form-data" {
		result, err = h.importMultipart(c, userID, opts)
	} else {
		result, err = h.service.ImportFile(c.Request.Context(), userID, opts, c.Request.Body)
	}
	if err != nil {
		h.respond(c, err)
		return
	}

	status := http.StatusCreated
	if result.AlreadyImported || result.DryRun {
		status = http.StatusOK
	}
	c.JSON(status, result)
}

// importMultipart streams the form: option fields that precede the file are
// applied, the file is handed to the service as it arrives, and the rest of
// the body is ignored. Nothing is spooled to disk or buffered whole, so memory
// stays flat however large an (allowed) upload is.
func (h *ImportHandler) importMultipart(c *gin.Context, userID uuid.UUID, opts model.ImportOptions) (*model.ImportResult, error) {
	reader, err := c.Request.MultipartReader()
	if err != nil {
		return nil, badRequest("expected a multipart/form-data body")
	}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return nil, badRequest(`no file: send it in a part named "file"`)
		}
		if err != nil {
			return nil, badRequest("could not read the multipart body")
		}
		if part.FileName() == "" {
			if err := readOptionPart(&opts, part); err != nil {
				return nil, err
			}
			continue
		}
		if opts.FileName == "" {
			opts.FileName = part.FileName()
		}
		return h.service.ImportFile(c.Request.Context(), userID, opts, part)
	}
}

func readOptionPart(opts *model.ImportOptions, part *multipart.Part) error {
	name := part.FormName()
	value, err := io.ReadAll(io.LimitReader(part, maxImportFieldBytes+1))
	if err != nil || len(value) > maxImportFieldBytes {
		return badRequest(fmt.Sprintf("form field %q is too long", name))
	}
	return applyImportOption(opts, map[string]string{name: strings.TrimSpace(string(value))})
}

func queryValues(c *gin.Context) map[string]string {
	m := map[string]string{}
	for _, k := range []string{"session_type", "track_config_id", "vehicle_id", "track_name", "layout_name", "dry_run"} {
		if v, ok := c.GetQuery(k); ok {
			m[k] = strings.TrimSpace(v)
		}
	}
	return m
}

// applyImportOption sets the options named in values. Unknown names are
// ignored so a client may send extra form fields without breaking.
func applyImportOption(opts *model.ImportOptions, values map[string]string) error {
	for k, v := range values {
		switch k {
		case "session_type":
			if v != "" {
				opts.SessionType = model.SessionType(v)
			}
		case "track_config_id":
			if v == "" {
				continue
			}
			id, err := uuid.Parse(v)
			if err != nil {
				return badRequest("track_config_id must be a UUID")
			}
			opts.TrackConfigID = &id
		case "vehicle_id":
			if err := applyVehicle(opts, v); err != nil {
				return err
			}
		case "track_name":
			opts.TrackName = model.CleanText(v, 255)
		case "layout_name":
			opts.ConfigName = model.CleanText(v, 255)
		case "dry_run":
			if v == "" {
				continue
			}
			b, err := strconv.ParseBool(v)
			if err != nil {
				return badRequest("dry_run must be true or false")
			}
			opts.DryRun = b
		}
	}
	return nil
}

// applyVehicle mirrors the JSON backfill field: absent means the default
// vehicle, "null" or an empty value means no vehicle, a UUID names one.
func applyVehicle(opts *model.ImportOptions, v string) error {
	switch v {
	case "":
		return nil
	case "null":
		opts.VehicleID = model.OptionalUUID{Present: true}
		return nil
	}
	id, err := uuid.Parse(v)
	if err != nil {
		return badRequest("vehicle_id must be a UUID or null")
	}
	opts.VehicleID = model.OptionalUUID{Present: true, Value: &id}
	return nil
}

func badRequest(msg string) error {
	return fmt.Errorf("%s: %w", msg, model.ErrBadRequest)
}

func (h *ImportHandler) respond(c *gin.Context, err error) {
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "file too large"})
	case errors.Is(err, model.ErrBadRequest):
		c.JSON(http.StatusBadRequest, gin.H{"error": badRequestMessage(err)})
	case errors.Is(err, model.ErrBusy):
		c.Header("Retry-After", "15")
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "too many imports are running, try again shortly"})
	case errors.Is(err, model.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
	default:
		h.log.Error("import failed", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	}
}
