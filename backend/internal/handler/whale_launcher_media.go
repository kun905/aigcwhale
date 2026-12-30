package handler

import (
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *APIKeyHandler) LauncherVideoUpload(c *gin.Context) {
	r := c.Request
	if len(r.Header.Values("Authorization")) != 1 {
		launcherReply(c, nil, service.ErrLauncherDenied)
		return
	}
	kind, ok := strings.CutPrefix(r.URL.RawQuery, "kind=")
	mode := r.Header.Values("X-AIWhale-Upload-Mode")
	if !ok || r.ContentLength <= 0 || len(r.TransferEncoding) != 0 || len(r.Header.Values("Content-Type")) != 1 ||
		len(mode) > 1 || (len(mode) == 1 && mode[0] == "") ||
		len(r.Header.Values("Content-Encoding")) != 0 || len(r.Header.Values("Content-Range")) != 0 {
		launcherReply(c, nil, service.ErrLauncherMediaInput)
		return
	}
	media, err := h.apiKeyService.UploadLauncherVideoMedia(r.Context(), launcherBearer(c), r.Header.Get("X-AIWhale-Upload-Mode"), kind, r.Header.Get("Content-Type"), r.ContentLength, r.Body)
	launcherReply(c, media, err)
}

func launcherMaterialToken(c *gin.Context) string {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("X-Robots-Tag", "noindex, nofollow, noarchive")
	token, ok := strings.CutPrefix(c.Request.URL.RawQuery, "token=")
	c.Request.URL.RawQuery = ""
	c.Request.RequestURI = c.Request.URL.Path
	if !ok {
		return ""
	}
	return token
}

func (h *APIKeyHandler) LauncherVideoMaterial(c *gin.Context) {
	file, kind := h.apiKeyService.OpenLauncherVideoMedia(launcherMaterialToken(c))
	if file == nil {
		c.Status(http.StatusNotFound)
		return
	}
	defer file.Close()
	c.Header("Content-Type", kind)
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(c.Writer, c.Request, "", time.Time{}, file)
}

func (h *APIKeyHandler) LauncherVideoMaterialDelete(c *gin.Context) {
	token := launcherMaterialToken(c)
	if len(c.Request.Header.Values("Authorization")) != 1 {
		launcherReply(c, nil, service.ErrLauncherDenied)
		return
	}
	err := h.apiKeyService.DeleteLauncherVideoMedia(c.Request.Context(), launcherBearer(c), token)
	launcherReply(c, gin.H{"deleted": true}, err)
}
