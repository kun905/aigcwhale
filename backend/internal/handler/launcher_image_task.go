package handler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
	_ "golang.org/x/image/webp"
)

func validLauncherRequestID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u != uuid.Nil && u.String() == id
}

const launcherMaxReferenceBytes = 12 << 20
const launcherImageOriginalPath = "launcher_image_original_path"
const launcherCaptureKey = "launcher_image_capture"

// LauncherImageBodyLimit also applies before model and group middleware
// preread the request for validation.
func LauncherImageBodyLimit(path string) int64 {
	if path == "/v1/images/edits/local" {
		return launcherMaxReferenceBytes + (64 << 10)
	}
	return 64 << 10
}

// Launcher templates are deliberately narrower than the public Images API.
// Never accept remote references, provider options, extra images or model aliases.
func launcherImageRequest(c *gin.Context, key *service.APIKey, body []byte) (service.LauncherImageRequest, bool) {
	var request service.LauncherImageRequest
	if int64(len(body)) > LauncherImageBodyLimit(c.Request.URL.Path) {
		imageTaskJSONError(c, http.StatusRequestEntityTooLarge, "invalid_request_error", "image request too large")
		return request, false
	}
	ids := c.Request.Header.Values("Idempotency-Key")
	if len(ids) != 1 || !validLauncherRequestID(ids[0]) {
		imageTaskJSONError(c, http.StatusBadRequest, "invalid_request_error", "expected a lowercase UUID Idempotency-Key")
		return request, false
	}
	if key.Group.Platform != service.PlatformOpenAI {
		imageTaskError(c, service.ErrImageTaskForbidden)
		return request, false
	}
	mediaType, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	path := c.Request.URL.Path
	var fields map[string]string
	if err == nil && len(c.Request.Header.Values("Content-Type")) == 1 && c.Request.URL.RawQuery == "" && c.GetHeader("Content-Encoding") == "" {
		switch path {
		case "/v1/images/generations/local":
			if mediaType == "application/json" {
				fields = launcherGenerationFields(body)
			}
		case "/v1/images/edits/local":
			if mediaType == "multipart/form-data" {
				fields = launcherEditFields(body, params["boundary"])
			}
		}
	}
	if !validLauncherImageFields(fields) {
		imageTaskJSONError(c, http.StatusBadRequest, "invalid_request_error", "invalid launcher image request")
		return request, false
	}
	if !slices.Contains(key.LauncherImageModels, fields["model"]) {
		imageTaskJSONError(c, http.StatusForbidden, "permission_error", "image model not available")
		return request, false
	}
	// Ignore form boundaries, part order, file names and JSON spelling. Include
	// the operation, all generation parameters and the actual reference bytes.
	data, _ := json.Marshal([]string{path, fields["model"], fields["prompt"], fields["size"], fields["image"]})
	digest := sha256.Sum256(data)
	request.ID, request.Digest = ids[0], hex.EncodeToString(digest[:])
	return request, true
}

func validLauncherImageFields(fields map[string]string) bool {
	if fields["model"] == "" || strings.TrimSpace(fields["prompt"]) == "" || utf8.RuneCountInString(fields["prompt"]) > 4000 {
		return false
	}
	for field, value := range fields {
		switch field {
		case "n":
			if value != "1" {
				return false
			}
		case "size":
			switch value {
			case "auto", "1024x1024", "1536x1024", "1024x1536":
			default:
				return false
			}
		case "model", "prompt", "image":
		default:
			return false
		}
	}
	return true
}

func launcherGenerationFields(body []byte) map[string]string {
	if !utf8.Valid(body) || !json.Valid(body) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return nil
	}
	fields := make(map[string]string)
	for d.More() {
		token, err := d.Token()
		name, ok := token.(string)
		if err != nil || !ok || name == "image" {
			return nil
		}
		if _, duplicate := fields[name]; duplicate {
			return nil
		}
		value, err := d.Token()
		if err != nil {
			return nil
		}
		if name == "n" {
			n, ok := value.(json.Number)
			if !ok {
				return nil
			}
			fields[name] = n.String()
		} else {
			str, ok := value.(string)
			if !ok {
				return nil
			}
			fields[name] = str
		}
	}
	return fields
}

func launcherEditFields(body []byte, boundary string) map[string]string {
	if boundary == "" || strings.TrimSpace(boundary) != boundary {
		return nil
	}
	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	fields := make(map[string]string)
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil || len(part.Header.Values("Content-Disposition")) != 1 || len(part.Header.Values("Content-Type")) > 1 || part.Header.Get("Content-Transfer-Encoding") != "" {
			return nil
		}
		name := part.FormName()
		if _, duplicate := fields[name]; duplicate || name == "" || len(fields) >= 5 {
			return nil
		}
		if name == "image" {
			if strings.TrimSpace(part.FileName()) == "" {
				return nil
			}
			data, err := io.ReadAll(io.LimitReader(part, launcherMaxReferenceBytes+1))
			if err != nil || len(data) > launcherMaxReferenceBytes {
				return nil
			}
			mimeType := http.DetectContentType(data)
			if mimeType != "image/png" && mimeType != "image/jpeg" && mimeType != "image/webp" {
				return nil
			}
			declared := part.Header.Get("Content-Type")
			if declared != "" && declared != "application/octet-stream" && declared != mimeType {
				return nil
			}
			cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
			if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 16<<20 {
				return nil
			}
			hash := sha256.Sum256(data)
			fields[name] = hex.EncodeToString(hash[:])
			continue
		}
		if part.FileName() != "" {
			return nil
		}
		value, err := io.ReadAll(io.LimitReader(part, 16001))
		if err != nil || len(value) > 16000 || !utf8.Valid(value) {
			return nil
		}
		fields[name] = string(value)
	}
	if fields["image"] == "" {
		return nil
	}
	return fields
}

// SubmitLocal is synchronous on the wire. The launcher worker, not the
// gateway, owns the background task and writes the resulting image to disk.
func (h *AsyncImageHandler) SubmitLocal(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	key, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || key == nil || key.Group == nil || !key.LauncherImage || key.UserID <= 0 || key.ID <= 0 ||
		!service.GroupAllowsImageGeneration(key.Group) || c.Request.Method != http.MethodPost {
		imageTaskError(c, service.ErrImageTaskForbidden)
		return
	}
	if h == nil || h.execute == nil || !h.tasks.LauncherImagesReady() {
		imageTaskError(c, service.ErrImageTaskUnavailable)
		return
	}
	limit := LauncherImageBodyLimit(c.Request.URL.Path)
	if c.Request.ContentLength > limit {
		imageTaskJSONError(c, http.StatusRequestEntityTooLarge, "invalid_request_error", "image request too large")
		return
	}
	if _, buffered := c.Request.Body.(*pkghttputil.PrereadBody); !buffered && c.Request.Body != nil {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
	}
	body, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
	if err != nil {
		log := requestLogger(c, "handler.launcher_image")
		if !handleRequestBodyReadError(c, log, err) {
			status, message := requestBodyReadFailure(log, c.Request, err)
			imageTaskJSONError(c, status, "invalid_request_error", message)
		}
		return
	}
	req, valid := launcherImageRequest(c, key, body)
	if !valid {
		return
	}
	owner := service.ImageTaskOwner{UserID: key.UserID, APIKeyID: key.ID}
	if err := h.tasks.ReserveLauncherImage(c.Request.Context(), owner, req); err != nil {
		imageTaskError(c, err)
		return
	}

	// Use the normal synchronous moderation, scheduling and billing path.
	// Keep client cancellation and the ingress memory reservation. Only the
	// upstream adapter may select a provider-specific response format.
	inner := c.Copy()
	inner.Set(launcherImageOriginalPath, c.Request.URL.Path)
	r := c.Request.Clone(c.Request.Context())
	r.URL.Path = strings.TrimSuffix(r.URL.Path, "/local")
	r.URL.RawPath = ""
	r.RequestURI = r.URL.Path
	r.Body = pkghttputil.NewPrereadBody(body)
	r.GetBody = func() (io.ReadCloser, error) { return pkghttputil.NewPrereadBody(body), nil }
	r.ContentLength = int64(len(body))
	for _, name := range []string{"Authorization", "X-Api-Key", "Cookie", "Idempotency-Key"} {
		r.Header.Del(name)
	}
	inner.Request = r
	capture := &launcherImageCapture{header: make(http.Header)}
	inner.Set(launcherCaptureKey, capture)
	writerCtx, _ := gin.CreateTestContext(capture)
	inner.Writer = writerCtx.Writer
	h.execute(service.PlatformOpenAI, inner)

	// Never forward upstream headers, errors, signed URLs or revised prompts.
	status := inner.Writer.Status()
	encoded, reason := capture.validatedResult(status)
	// Only an already executed, billable device operation may deliver a
	// provider-hosted result. Never forward links or issue a second POST.
	if reason == "url_only" && capture.submitUsage != nil && h.launcherResult != nil {
		encoded, reason = h.launcherResult.read(c.Request.Context(), capture.buf.Bytes())
		if reason == "" {
			requestLogger(c, "handler.launcher_image").Info("launcher.image.link_delivered")
		}
	}
	if encoded != "" {
		// A completed upstream request is not proof of a usable image. Submit
		// usage only after validating the exact bytes we will send. As for the
		// ordinary endpoint, a later client disconnect cannot undo settlement.
		if capture.submitUsage != nil {
			capture.submitUsage()
		}
		c.JSON(http.StatusOK, gin.H{"data": []gin.H{{"b64_json": encoded}}})
		return
	}
	requestLogger(c, "handler.launcher_image").Warn("launcher.image.delivery_rejected",
		zap.String("reason", reason), zap.Int("inner_status", status),
		zap.Int("captured_bytes", capture.buf.Len()), zap.Bool("overflow", capture.overflow))
	if status == http.StatusOK {
		// A fixed receipt distinguishes rejection before settlement from a
		// proxy failure, cancellation or disconnection after settlement.
		imageTaskJSONError(c, http.StatusBadGateway, "image_delivery_rejected", "image not delivered; usage not submitted")
		return
	}
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	imageTaskJSONError(c, status, "image_response_error", "image unavailable; check usage before starting another request")
}

// Keep the request claim intact even when the upstream result is unusable.
const launcherMaxResponseBytes = (launcherMaxReferenceBytes * 4 / 3) + (64 << 10)

type launcherImageCapture struct {
	header      http.Header
	buf         bytes.Buffer
	overflow    bool
	submitUsage func()
}

func (w *launcherImageCapture) Header() http.Header { return w.header }
func (*launcherImageCapture) WriteHeader(int)       {}
func (*launcherImageCapture) Flush()                {}
func (w *launcherImageCapture) Write(p []byte) (int, error) {
	if w.overflow || len(p) > launcherMaxResponseBytes-w.buf.Len() {
		w.overflow = true
		return len(p), nil
	}
	return w.buf.Write(p)
}

func (w *launcherImageCapture) validatedResult(status int) (string, string) {
	if status != http.StatusOK {
		return "", "upstream_status"
	}
	if w.overflow {
		return "", "response_too_large"
	}
	return normalizeLauncherImage(w.buf.Bytes())
}

// submitImageUsage preserves the ordinary Images billing path. For the
// launcher, SubmitLocal owns the only decision to commit the usage task.
func (h *OpenAIGatewayHandler) submitImageUsage(c *gin.Context, key *service.APIKey, task service.UsageRecordTask) {
	ctx := c.Request.Context()
	if !key.LauncherImage {
		h.submitMandatoryUsageRecordTask(ctx, task)
		return
	}
	v, _ := c.Get(launcherCaptureKey)
	capture, ok := v.(*launcherImageCapture)
	if !ok || capture == nil || capture.submitUsage != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	capture.submitUsage = func() { h.submitMandatoryUsageRecordTask(ctx, task) }
}
