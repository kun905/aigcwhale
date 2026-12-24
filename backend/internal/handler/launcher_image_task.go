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

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	_ "golang.org/x/image/webp"
)

func validLauncherRequestID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u != uuid.Nil && u.String() == id
}

const launcherMaxReferenceBytes = 12 << 20

func launcherBodyLimit(path string) int64 {
	if path == "/v1/images/edits/async" {
		return launcherMaxReferenceBytes + (64 << 10)
	}
	return 64 << 10
}

// Launcher templates are deliberately narrower than the public Images API.
// Never accept remote references, provider options, extra images or model aliases.
func launcherImageRequest(c *gin.Context, key *service.APIKey, body []byte) (service.LauncherImageRequest, bool) {
	var request service.LauncherImageRequest
	if int64(len(body)) > launcherBodyLimit(c.Request.URL.Path) {
		imageTaskJSONError(c, http.StatusRequestEntityTooLarge, "invalid_request_error", "image request too large")
		return request, false
	}
	ids := c.Request.Header.Values("Idempotency-Key")
	if len(ids) != 1 || !validLauncherRequestID(ids[0]) {
		imageTaskJSONError(c, http.StatusBadRequest, "invalid_request_error", "expected a lowercase UUID Idempotency-Key")
		return request, false
	}
	if key.Group == nil || key.Group.Platform != service.PlatformOpenAI {
		imageTaskError(c, service.ErrImageTaskForbidden)
		return request, false
	}
	mediaType, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	path := c.Request.URL.Path
	var fields map[string]string
	if err == nil && len(c.Request.Header.Values("Content-Type")) == 1 && c.Request.URL.RawQuery == "" && c.GetHeader("Content-Encoding") == "" {
		switch path {
		case "/v1/images/generations/async":
			if mediaType == "application/json" {
				fields = launcherGenerationFields(body)
			}
		case "/v1/images/edits/async":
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
