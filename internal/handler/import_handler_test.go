package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/middleware"
	"perseus/internal/model"
)

type fakeImportService struct {
	opts   model.ImportOptions
	body   string
	result *model.ImportResult
	err    error
}

func (f *fakeImportService) ImportFile(_ context.Context, _ uuid.UUID, opts model.ImportOptions, src io.Reader) (*model.ImportResult, error) {
	f.opts = opts
	b, err := io.ReadAll(src)
	if err != nil {
		return nil, err
	}
	f.body = string(b)
	return f.result, f.err
}

func importRouter(svc *fakeImportService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.BodyLimit(middleware.DefaultMaxBodyBytes, map[string]int64{"/api/v1/sessions/import": 2048}))
	withUser := func(c *gin.Context) { c.Set("user_uuid", uuid.New().String()); c.Next() }
	NewImportHandler(svc, zap.NewNop()).RegisterRoutes(r.Group("/api/v1"), withUser)
	return r
}

func multipartBody(t *testing.T, fields map[string]string, fileName, content string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if fileName != "" {
		part, _ := w.CreateFormFile("file", fileName)
		_, _ = part.Write([]byte(content))
	}
	_ = w.Close()
	return &buf, w.FormDataContentType()
}

func post(r http.Handler, url string, body io.Reader, contentType string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, url, body)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestImportMultipartPassesFileAndOptions(t *testing.T) {
	svc := &fakeImportService{result: &model.ImportResult{}}
	id := uuid.New()
	body, ct := multipartBody(t, map[string]string{
		"session_type": "circuit", "track_name": "My Track", "track_config_id": id.String(), "dry_run": "false",
	}, "Log-20251102-144232.csv", "Time,Latitude,Longitude\n")

	rec := post(importRouter(svc), "/api/v1/sessions/import", body, ct)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if svc.body != "Time,Latitude,Longitude\n" {
		t.Errorf("service saw %q", svc.body)
	}
	if svc.opts.FileName != "Log-20251102-144232.csv" || svc.opts.TrackName != "My Track" ||
		svc.opts.TrackConfigID == nil || *svc.opts.TrackConfigID != id || svc.opts.DryRun {
		t.Errorf("options = %+v", svc.opts)
	}
}

func TestImportRawCSVWithQueryOptions(t *testing.T) {
	svc := &fakeImportService{result: &model.ImportResult{}}

	rec := post(importRouter(svc),
		"/api/v1/sessions/import?session_type=free_drive&vehicle_id=null&filename=a.csv",
		strings.NewReader("Time,Latitude,Longitude\n"), "text/csv")

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if svc.opts.SessionType != model.SessionTypeFreeDrive || !svc.opts.VehicleID.Present || svc.opts.VehicleID.Value != nil || svc.opts.FileName != "a.csv" {
		t.Errorf("options = %+v", svc.opts)
	}
}

func TestImportStatusReflectsWhatHappened(t *testing.T) {
	cases := map[string]struct {
		result model.ImportResult
		url    string
		want   int
	}{
		"created":          {model.ImportResult{}, "/api/v1/sessions/import", http.StatusCreated},
		"already imported": {model.ImportResult{AlreadyImported: true}, "/api/v1/sessions/import", http.StatusOK},
		"dry run":          {model.ImportResult{DryRun: true}, "/api/v1/sessions/import?dry_run=true", http.StatusOK},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			svc := &fakeImportService{result: &tc.result}
			rec := post(importRouter(svc), tc.url, strings.NewReader("x"), "text/csv")
			if rec.Code != tc.want {
				t.Errorf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}
}

func TestImportRejectsBadOptions(t *testing.T) {
	for _, q := range []string{"track_config_id=nope", "vehicle_id=nope", "dry_run=maybe"} {
		rec := post(importRouter(&fakeImportService{}), "/api/v1/sessions/import?"+q, strings.NewReader("x"), "text/csv")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", q, rec.Code)
		}
	}
}

func TestImportMultipartWithoutAFileIsABadRequest(t *testing.T) {
	body, ct := multipartBody(t, map[string]string{"session_type": "circuit"}, "", "")
	rec := post(importRouter(&fakeImportService{}), "/api/v1/sessions/import", body, ct)

	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "file") {
		t.Errorf("status = %d body %s", rec.Code, rec.Body)
	}
}

func TestImportMapsServiceErrors(t *testing.T) {
	cases := map[string]struct {
		err  error
		want int
	}{
		"bad file":  {badRequest("no usable rows"), http.StatusBadRequest},
		"not found": {model.ErrNotFound, http.StatusNotFound},
		"busy":      {model.ErrBusy, http.StatusTooManyRequests},
		"internal":  {io.ErrUnexpectedEOF, http.StatusInternalServerError},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := post(importRouter(&fakeImportService{err: tc.err}), "/api/v1/sessions/import", strings.NewReader("x"), "text/csv")
			if rec.Code != tc.want {
				t.Errorf("status = %d, want %d", rec.Code, tc.want)
			}
			if tc.want == http.StatusInternalServerError && strings.Contains(rec.Body.String(), "EOF") {
				t.Error("internal error detail leaked to the client")
			}
		})
	}
}

func TestImportOversizeBodyIs413(t *testing.T) {
	big := strings.Repeat("a", 5000)
	rec := post(importRouter(&fakeImportService{result: &model.ImportResult{}}), "/api/v1/sessions/import", strings.NewReader(big), "text/csv")

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", rec.Code)
	}
	var out map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["error"] == "" {
		t.Error("no error message")
	}
}
