package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// No site sign-in endpoint accepts the device session. These handlers never
// return a website JWT, an API key, or a full user/administrative DTO.
func launcherReply(c *gin.Context, data any, err error) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	switch {
	case err == nil:
		response.Success(c, data)
	case errors.Is(err, service.ErrLauncherPending):
		response.Success(c, gin.H{"pending": true})
	case errors.Is(err, service.ErrLauncherDenied):
		// A failed browser consent must not clear an otherwise valid site JWT.
		if strings.HasPrefix(c.Request.URL.Path, "/api/v1/user/launcher") {
			response.Error(c, http.StatusForbidden, "授权链接已失效或设备不可用，请从启动器重新发起。")
		} else {
			response.Unauthorized(c, "设备授权已失效，请重新登录。")
		}
	case errors.Is(err, service.ErrLauncherGroup), errors.Is(err, service.ErrGroupNotAllowed):
		response.Forbidden(c, "该分组当前不可用，请刷新后重试。")
	case errors.Is(err, service.ErrLauncherVideoInput):
		response.BadRequest(c, "请检查视频模型、提示词、时长、画面比例和分辨率。")
	case errors.Is(err, service.ErrLauncherMediaInput):
		response.BadRequest(c, "请检查素材格式、文件大小和完整性。")
	case errors.Is(err, service.ErrLauncherMediaMode):
		response.Error(c, http.StatusConflict, "上传方式已变化，请刷新账户后再确认素材。")
	case errors.Is(err, service.ErrLauncherMediaLimited):
		response.Error(c, http.StatusTooManyRequests, "参考素材上传达到限制，请稍后再试。")
	case errors.Is(err, service.ErrLauncherMediaUnavailable):
		response.Error(c, http.StatusServiceUnavailable, "暂时无法上传本地参考素材，请稍后再试。")
	case errors.Is(err, service.ErrLauncherImageUnavailable):
		response.Error(c, http.StatusServiceUnavailable, "生图服务暂不可用，对话功能不受影响。")
	case errors.Is(err, service.ErrAPIKeyCreateLimited), errors.Is(err, service.ErrAPIKeyCountExceeded):
		response.Error(c, http.StatusTooManyRequests, "已达到密钥创建上限，请先清理停用的设备密钥或稍后重试。")
	default:
		response.Error(c, http.StatusServiceUnavailable, "暂时无法访问设备授权服务，请稍后重试。")
	}
}
func launcherBody(c *gin.Context, v any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
	if c.ContentType() != "application/json" || c.ShouldBindJSON(v) != nil {
		response.BadRequest(c, "请求格式不正确。")
		return false
	}
	return true
}
func launcherBearer(c *gin.Context) string {
	value, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return value
}

func (h *APIKeyHandler) LauncherStart(c *gin.Context) {
	pair, err := h.apiKeyService.StartLauncher()
	launcherReply(c, pair, err)
}
func (h *APIKeyHandler) LauncherExchange(c *gin.Context) {
	var body struct {
		Secret string `json:"secret" binding:"required"`
	}
	if !launcherBody(c, &body) {
		return
	}
	session, err := h.apiKeyService.ExchangeLauncher(c.Request.Context(), body.Secret)
	launcherReply(c, gin.H{"session": session}, err)
}
func (h *APIKeyHandler) LauncherStatus(c *gin.Context) {
	state, err := h.apiKeyService.LauncherStatus(c.Request.Context(), launcherBearer(c))
	if err == nil && state.Image != nil {
		img := state.Image
		img.Available = img.Available && h.imageTasks.LauncherImagesReady()
		img.CanSubmit = img.CanSubmit && img.Available
	}
	launcherReply(c, state, err)
}

func ProvideAPIKeyHandler(keys *service.APIKeyService, tasks *service.ImageTaskService) *APIKeyHandler {
	h := NewAPIKeyHandler(keys)
	h.imageTasks = tasks
	return h
}

// Allow exactly one explicit boolean. In particular, a second "enabled"
// field cannot silently override the first one and provision a paid key.
func launcherImageSwitch(c *gin.Context) (bool, bool) {
	if c.ContentType() != "application/json" {
		return false, false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 2048))
	for _, want := range []any{json.Delim('{'), "enabled"} {
		if got, err := decoder.Token(); err != nil || got != want {
			return false, false
		}
	}
	value, err := decoder.Token()
	enabled, ok := value.(bool)
	if err != nil || !ok {
		return false, false
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim('}') {
		return false, false
	}
	_, err = decoder.Token()
	return enabled, err == io.EOF
}

func (h *APIKeyHandler) LauncherImage(c *gin.Context) {
	enabled, ok := launcherImageSwitch(c)
	if !ok {
		response.BadRequest(c, "请明确选择开启或关闭生图。")
		return
	}
	if enabled && !h.imageTasks.LauncherImagesReady() {
		launcherReply(c, nil, service.ErrLauncherImageUnavailable)
		return
	}
	err := h.apiKeyService.SetLauncherImageEnabled(c.Request.Context(), launcherBearer(c), enabled)
	launcherReply(c, gin.H{"enabled": enabled}, err)
}

func (h *APIKeyHandler) LauncherImageToken(c *gin.Context) {
	if !h.imageTasks.LauncherImagesReady() {
		launcherReply(c, nil, service.ErrLauncherImageUnavailable)
		return
	}
	token, err := h.apiKeyService.LauncherImageAccess(c.Request.Context(), launcherBearer(c))
	launcherReply(c, gin.H{"token": token}, err)
}

func (h *APIKeyHandler) LauncherGroup(c *gin.Context) {
	var body struct {
		GroupID int64 `json:"group_id" binding:"gt=0"`
	}
	if !launcherBody(c, &body) {
		return
	}
	err := h.apiKeyService.SwitchLauncherGroup(c.Request.Context(), launcherBearer(c), body.GroupID)
	launcherReply(c, gin.H{"changed": true}, err)
}
func (h *APIKeyHandler) LauncherToken(c *gin.Context) {
	token, err := h.apiKeyService.LauncherAccess(c.Request.Context(), launcherBearer(c))
	launcherReply(c, gin.H{"token": token}, err)
}
func (h *APIKeyHandler) LauncherLogout(c *gin.Context) {
	err := h.apiKeyService.LogoutLauncher(c.Request.Context(), launcherBearer(c))
	launcherReply(c, gin.H{"revoked": true}, err)
}

// Authenticated, audited web operations only.
func (h *APIKeyHandler) LauncherConsent(c *gin.Context) {
	sub, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "请先登录")
		return
	}
	var body struct {
		Ticket string `json:"ticket" binding:"required,max=128"`
	}
	if !launcherBody(c, &body) {
		return
	}
	if strings.HasSuffix(c.FullPath(), "/preview") {
		code, err := h.apiKeyService.LauncherPreview(body.Ticket)
		launcherReply(c, gin.H{"code": code}, err)
		return
	}
	err := h.apiKeyService.ApproveLauncher(c.Request.Context(), sub.UserID, body.Ticket)
	launcherReply(c, gin.H{"approved": true}, err)
}
func (h *APIKeyHandler) LauncherDevices(c *gin.Context) {
	sub, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "请先登录")
		return
	}
	list, err := h.apiKeyService.LauncherDevices(c.Request.Context(), sub.UserID)
	launcherReply(c, list, err)
}
func (h *APIKeyHandler) LauncherRevoke(c *gin.Context) {
	sub, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "请先登录")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		response.BadRequest(c, "设备编号不正确。")
		return
	}
	err = h.apiKeyService.RevokeLauncher(c.Request.Context(), sub.UserID, id)
	launcherReply(c, gin.H{"revoked": true}, err)
}

func (h *APIKeyHandler) LauncherVideo(c *gin.Context) {
	enabled, ok := launcherImageSwitch(c)
	if !ok {
		response.BadRequest(c, "请明确选择开启或关闭视频。")
		return
	}
	err := h.apiKeyService.SetLauncherVideoEnabled(c.Request.Context(), launcherBearer(c), enabled)
	launcherReply(c, gin.H{"enabled": enabled}, err)
}

func (h *APIKeyHandler) LauncherVideoQuote(c *gin.Context) {
	if c.ContentType() != "application/json" || len(c.Request.Header.Values("Idempotency-Key")) != 1 {
		launcherReply(c, nil, service.ErrLauncherVideoInput)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 32768))
	if err != nil {
		launcherReply(c, nil, service.ErrLauncherVideoInput)
		return
	}
	quote, err := h.apiKeyService.LauncherVideoEstimate(c.Request.Context(), launcherBearer(c), c.GetHeader("Idempotency-Key"), body)
	launcherReply(c, quote, err)
}
func (h *APIKeyHandler) LauncherVideoToken(c *gin.Context) {
	token, err := h.apiKeyService.LauncherVideoReadAccess(c.Request.Context(), launcherBearer(c))
	launcherReply(c, gin.H{"token": token}, err)
}
