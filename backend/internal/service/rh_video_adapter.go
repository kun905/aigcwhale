package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const rhVideoBase = "https://www.runninghub.ai/openapi/v2"

type rhVideoLimits struct {
	images, videos, audios int
}

// The upstream path may only be constructed from these documented model IDs.
func rhVideoModelLimits(model string) (rhVideoLimits, bool) {
	switch model {
	case "seedance-2.0-global-mini", "seedance-2.0-global-fast", "seedance-2.0-global":
		return rhVideoLimits{9, 3, 3}, true
	case "seedance-2.5-global-token", "seedance-2.6-global-token":
		return rhVideoLimits{30, 10, 10}, true
	case "seedance-2.5-flash-global-token", "seedance-2.6-flash-global-token":
		return rhVideoLimits{10, 5, 5}, true
	default:
		return rhVideoLimits{}, false
	}
}

type RHVideoInput struct {
	Model, Resolution string
	Seconds           int
	payload           rhVideoPayload
}

type rhVideoPayload struct {
	Prompt        string   `json:"prompt"`
	Resolution    string   `json:"resolution"`
	Duration      string   `json:"duration"`
	Ratio         string   `json:"ratio,omitempty"`
	GenerateAudio *bool    `json:"generateAudio,omitempty"`
	Seed          *int64   `json:"seed,omitempty"`
	FirstFrame    string   `json:"firstFrameUrl,omitempty"`
	LastFrame     string   `json:"lastFrameUrl,omitempty"`
	ImageURLs     []string `json:"imageUrls,omitempty"`
	VideoURLs     []string `json:"videoUrls,omitempty"`
	AudioURLs     []string `json:"audioUrls,omitempty"`
	OmniTask      string   `json:"omniReferenceTaskType,omitempty"`
}

func (p *rhVideoPayload) endpoint() string {
	if p.FirstFrame != "" {
		return "image-to-video"
	}
	if len(p.ImageURLs)+len(p.VideoURLs)+len(p.AudioURLs) > 0 {
		return "multimodal-video"
	}
	return "text-to-video"
}

type rhVideoURL struct {
	URL string `json:"url"`
}

type rhVideoContent struct {
	Type  string      `json:"type"`
	Role  string      `json:"role"`
	Text  string      `json:"text"`
	Image *rhVideoURL `json:"image_url"`
	Video *rhVideoURL `json:"video_url"`
	Audio *rhVideoURL `json:"audio_url"`
}

func validRHMediaURL(raw string, output bool) bool {
	if len(raw) > 16384 || strings.ContainsAny(raw, " \\\t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "https" && (output || u.Scheme != "http")) {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		return addr.IsGlobalUnicast() && !addr.IsPrivate()
	}
	return strings.Contains(host, ".") && !strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local")
}

func (p *rhVideoPayload) addReference(item rhVideoContent) error {
	var media *rhVideoURL
	var list *[]string
	switch item.Type {
	case "image_url":
		media, list = item.Image, &p.ImageURLs
	case "video_url":
		media, list = item.Video, &p.VideoURLs
	case "audio_url":
		media, list = item.Audio, &p.AudioURLs
	default:
		return errors.New("unsupported Seedance content type")
	}
	if media == nil || !validRHMediaURL(media.URL, false) {
		return errors.New("a public HTTP(S) reference URL is required")
	}
	switch {
	case item.Type == "image_url" && item.Role == "first_frame" && p.FirstFrame == "":
		p.FirstFrame = media.URL
	case item.Type == "image_url" && item.Role == "last_frame" && p.LastFrame == "":
		p.LastFrame = media.URL
	case item.Role == "" || item.Role == "reference_"+strings.TrimSuffix(item.Type, "_url"):
		*list = append(*list, media.URL)
	default:
		return errors.New("invalid Seedance reference role or duplicate frame")
	}
	return nil
}

// ParseRHVideo translates the supported subset of Ark's content[] protocol.
// Never accept arbitrary upstream fields, URLs for callbacks or a client-supplied price.
func ParseRHVideo(body []byte, mappedModel string) (*RHVideoInput, error) {
	limits, ok := rhVideoModelLimits(mappedModel)
	if !ok {
		return nil, errors.New("unsupported RunningHub video model")
	}
	var req struct {
		Model         string           `json:"model"`
		Content       []rhVideoContent `json:"content"`
		Duration      *int             `json:"duration"`
		Resolution    string           `json:"resolution"`
		Ratio         string           `json:"ratio"`
		GenerateAudio *bool            `json:"generate_audio"`
		Seed          *int64           `json:"seed"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if !json.Valid(body) || decoder.Decode(&req) != nil || strings.TrimSpace(req.Model) == "" {
		return nil, errors.New("invalid Seedance JSON, model or unsupported parameter")
	}
	in := &RHVideoInput{Model: mappedModel, Seconds: 4, Resolution: req.Resolution}
	if req.Duration != nil {
		in.Seconds = *req.Duration
	}
	if in.Seconds < 4 || in.Seconds > 15 {
		return nil, errors.New("duration must be 4 to 15 seconds")
	}
	if mappedModel == "seedance-2.6-global-token" {
		if in.Resolution != "" && in.Resolution != "720p" {
			return nil, errors.New("Seedance 2.6 standard requires 720p")
		}
		in.Resolution = "720p"
	} else if in.Resolution == "" {
		in.Resolution = "480p"
	}
	if in.Resolution != "480p" && in.Resolution != "720p" {
		return nil, errors.New("resolution must be 480p or 720p")
	}
	if !slices.Contains([]string{"", "adaptive", "16:9", "4:3", "1:1", "3:4", "9:16", "21:9"}, req.Ratio) {
		return nil, errors.New("unsupported aspect ratio")
	}
	if req.Seed != nil && (*req.Seed < -1 || *req.Seed > math.MaxInt32) {
		return nil, errors.New("seed out of range")
	}
	in.payload = rhVideoPayload{Duration: strconv.Itoa(in.Seconds), Resolution: in.Resolution, Ratio: req.Ratio, GenerateAudio: req.GenerateAudio, Seed: req.Seed}
	p := &in.payload
	var text []string
	for _, item := range req.Content {
		if item.Type == "text" {
			text = append(text, item.Text)
		} else if err := p.addReference(item); err != nil {
			return nil, err
		}
	}
	p.Prompt = strings.TrimSpace(strings.Join(text, "\n"))
	if p.Prompt == "" || utf8.RuneCountInString(p.Prompt) > 20480 {
		return nil, errors.New("prompt must contain 1 to 20480 characters")
	}
	if len(p.ImageURLs) > limits.images || len(p.VideoURLs) > limits.videos || len(p.AudioURLs) > limits.audios {
		return nil, errors.New("too many reference files for this model")
	}
	if p.LastFrame != "" && p.FirstFrame == "" {
		return nil, errors.New("last_frame requires first_frame")
	}
	if p.FirstFrame != "" && len(p.ImageURLs)+len(p.VideoURLs)+len(p.AudioURLs) > 0 {
		return nil, errors.New("first/last frames cannot be mixed with references")
	}
	if p.endpoint() == "multimodal-video" {
		if strings.HasPrefix(mappedModel, "seedance-2.0-") {
			if len(p.AudioURLs) > 0 && len(p.ImageURLs)+len(p.VideoURLs) == 0 {
				return nil, errors.New("Seedance 2.0 audio requires an image or video reference")
			}
		} else {
			p.OmniTask = "reference"
		}
	}
	return in, nil
}

type RHVideoResult struct {
	ID, Status, URL, ErrorCode string
	USD                        *float64
	BillingSeconds             int
}

func (s *OpenAIGatewayService) SubmitRHVideo(ctx context.Context, a *Account, in *RHVideoInput) (*RHVideoResult, error) {
	if in == nil || in.payload.Prompt == "" {
		return nil, errors.New("missing RunningHub video input")
	}
	if _, ok := rhVideoModelLimits(in.Model); !ok {
		return nil, errors.New("unsupported RunningHub video model")
	}
	return s.postRHVideo(ctx, a, "/bytedance/"+in.Model+"/"+in.payload.endpoint(), in.payload, "")
}

func (s *OpenAIGatewayService) QueryRHVideo(ctx context.Context, a *Account, upstreamID string) (*RHVideoResult, error) {
	if !rhVideoTaskID(upstreamID) {
		return nil, errors.New("invalid RunningHub task ID")
	}
	return s.postRHVideo(ctx, a, "/query", map[string]string{"taskId": upstreamID}, upstreamID)
}

func (s *OpenAIGatewayService) postRHVideo(ctx context.Context, a *Account, path string, payload any, expectedID string) (*RHVideoResult, error) {
	if s == nil || s.httpUpstream == nil || a == nil || a.Type != AccountTypeAPIKey || a.Platform != PlatformOpenAI ||
		strings.TrimRight(strings.TrimSpace(a.GetCredential("base_url")), "/") != rhVideoBase {
		return nil, errors.New("invalid RunningHub video account")
	}
	key := strings.TrimSpace(a.GetCredential("api_key"))
	if _, err := s.validateUpstreamBaseURL(rhVideoBase); err != nil || key == "" || strings.ContainsAny(key, "\r\n") {
		return nil, errors.New("RunningHub video account is not configured")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, errors.New("invalid RunningHub payload")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	ctx = WithHTTPUpstreamRedirectsDisabled(WithHTTPUpstreamPublicHostsOnly(ctx))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rhVideoBase+path, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid RunningHub request")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	proxy := ""
	if a.ProxyID != nil && a.Proxy != nil {
		proxy = a.Proxy.URL()
	}
	// No automatic retries: a timeout can mean a billable task was already accepted.
	resp, err := s.httpUpstream.Do(req, proxy, a.ID, a.Concurrency)
	if err != nil || resp == nil || resp.Body == nil {
		return nil, errors.New("RunningHub request outcome unknown")
	}
	defer func() { _ = resp.Body.Close() }()
	const maxResponse = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse {
		return nil, errors.New("invalid RunningHub response size")
	}
	return parseRHVideoResponse(raw, resp.StatusCode, expectedID)
}

func rhVideoTaskID(id string) bool {
	return id != "" && len(id) <= 64 && strings.Trim(id, "0123456789") == ""
}

// RunningHub uses both JSON strings and numbers for usage fields.
func rhVideoNumber(raw json.RawMessage) string {
	if len(raw) > 0 && raw[0] == '"' {
		var v string
		if json.Unmarshal(raw, &v) == nil {
			return v
		}
	}
	return string(raw)
}

func parseRHVideoResponse(raw []byte, code int, expectedID string) (*RHVideoResult, error) {
	var data struct {
		ID      string `json:"taskId"`
		Status  string `json:"status"`
		Results []struct {
			URL  string `json:"url"`
			Type string `json:"outputType"`
		} `json:"results"`
		Usage struct {
			USD        json.RawMessage `json:"thirdPartyConsumeMoney"`
			SettleMode string          `json:"settleMode"`
			Currency   string          `json:"currency"`
			Seconds    json.RawMessage `json:"billingSeconds"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return nil, errors.New("malformed RunningHub response")
	}
	creating := expectedID == ""
	if code < 200 || code >= 300 {
		if creating && data.ID == "" && slices.Contains([]int{400, 401, 403, 404, 413, 415, 422, 429}, code) {
			return &RHVideoResult{Status: "failed", ErrorCode: "runninghub_rejected"}, nil
		}
		return nil, errors.New("RunningHub HTTP request unsuccessful")
	}
	if creating && data.Status == "FAILED" && data.ID == "" {
		return &RHVideoResult{Status: "failed", ErrorCode: "runninghub_rejected"}, nil
	}
	if !rhVideoTaskID(data.ID) || (!creating && data.ID != expectedID) {
		return nil, errors.New("missing or mismatched RunningHub task ID")
	}
	r := &RHVideoResult{ID: data.ID}
	switch data.Status {
	case "QUEUED":
		r.Status = "queued"
	case "RUNNING":
		r.Status = "running"
	case "FAILED":
		r.Status, r.ErrorCode = "failed", "runninghub_task_failed"
	case "CANCELLED":
		r.Status, r.ErrorCode = "cancelled", "runninghub_task_cancelled"
	case "SUCCESS":
		if creating {
			// Always let the query path check ownership, price and output.
			r.Status = "running"
			return r, nil
		}
		r.Status = "succeeded"
		for _, f := range data.Results {
			if strings.EqualFold(f.Type, "mp4") && validRHMediaURL(f.URL, true) {
				r.URL = f.URL
				break
			}
		}
		if r.URL == "" {
			return nil, errors.New("completed RunningHub video missing MP4")
		}
		// Only the third-party cash amount is a USD charge. Missing pricing is
		// unresolved, never free. The caller can query this same ID again.
		if strings.EqualFold(strings.TrimSpace(data.Usage.SettleMode), "POINT") || (data.Usage.Currency != "" && !strings.EqualFold(data.Usage.Currency, "USD")) {
			return r, nil
		}
		if usd, err := strconv.ParseFloat(rhVideoNumber(data.Usage.USD), 64); err == nil && usd > 0 && !math.IsInf(usd, 0) {
			r.USD = &usd
		}
		if secs, err := strconv.Atoi(rhVideoNumber(data.Usage.Seconds)); err == nil && secs > 0 {
			r.BillingSeconds = secs
		}
	default:
		return nil, errors.New("unknown RunningHub status")
	}
	return r, nil
}
