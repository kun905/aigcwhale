package handler

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

// normalizeLauncherImage accepts exactly one inline result. The second return
// value is a fixed diagnostic code, never provider data or a decoder error.
func normalizeLauncherImage(body []byte) (canonicalBase64 string, reason string) {
	if len(body) > launcherMaxResponseBytes {
		return "", "response_too_large"
	}
	if !utf8.Valid(body) || !json.Valid(body) {
		return "", "invalid_json"
	}
	payload, declared, reason := launcherInlinePayload(gjson.ParseBytes(body))
	if reason != "" {
		return "", reason
	}
	// Strip only ASCII wrapping whitespace. Reject URL-safe alphabets, partial
	// padding and non-zero unused bits. The decoded image is never transcoded.
	if strings.ContainsAny(payload, " \r\n\t") {
		payload = strings.Map(func(r rune) rune {
			switch r {
			case ' ', '\t', '\n', '\r':
				return -1
			}
			return r
		}, payload)
	}
	if len(payload) > base64.StdEncoding.EncodedLen(launcherMaxReferenceBytes) {
		return "", "image_too_large"
	}
	encoding := base64.StdEncoding.Strict()
	if len(payload)%4 != 0 {
		encoding = base64.RawStdEncoding.Strict()
	}
	raw, err := encoding.DecodeString(payload)
	if err != nil || len(raw) == 0 {
		return "", "invalid_base64"
	}
	if len(raw) > launcherMaxReferenceBytes {
		return "", "image_too_large"
	}
	if reason := validateLauncherImageBytes(raw, declared); reason != "" {
		return "", reason
	}
	// Preserve the original encoded bytes, adding only missing padding.
	padding := base64.StdEncoding.EncodedLen(len(raw)) - len(payload)
	return payload + strings.Repeat("=", padding), ""
}

func validateLauncherImageBytes(raw []byte, declared string) string {
	mime := http.DetectContentType(raw)
	if mime != "image/png" && mime != "image/jpeg" && mime != "image/webp" {
		return "not_image"
	}
	if declared != "" && declared != mime {
		return "format_mismatch"
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || mime != "image/"+format {
		return "corrupt_image"
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 16<<20 {
		return "invalid_dimensions"
	}
	if !launcherSingleFrame(raw, format) {
		return "corrupt_image"
	}
	// DecodeConfig alone accepts truncated IDAT, incomplete JPEG scans, etc.
	img, decodedFormat, err := image.Decode(bytes.NewReader(raw))
	if err != nil || decodedFormat != format || img.Bounds().Dx() != cfg.Width || img.Bounds().Dy() != cfg.Height {
		return "corrupt_image"
	}
	return ""
}

// Iterate lazily so huge arrays of small elements do not allocate a slice of
// results. json.Valid has already checked the entire envelope for syntax.
func launcherInlinePayload(root gjson.Result) (payload, declared, reason string) {
	if !root.IsObject() {
		return "", "", "invalid_shape"
	}
	var data, item gjson.Result
	root.ForEach(func(k, v gjson.Result) bool {
		if k.Str == "data" {
			if data.Exists() {
				reason = "ambiguous_image"
				return false
			}
			data = v
		}
		return true
	})
	if reason != "" {
		return "", "", reason
	}
	if !data.IsArray() {
		return "", "", "invalid_shape"
	}
	data.ForEach(func(_, v gjson.Result) bool {
		if item.Exists() {
			reason = "multiple_images"
			return false
		}
		item = v
		return true
	})
	if reason != "" {
		return "", "", reason
	}
	if !item.Exists() {
		return "", "", "missing_image"
	}
	if !item.IsObject() {
		return "", "", "invalid_shape"
	}
	seen := make(map[string]bool, 4)
	remote := false
	item.ForEach(func(k, v gjson.Result) bool {
		switch k.Str {
		case "b64_json", "base64", "image_base64", "url":
		default:
			return true
		}
		if seen[k.Str] {
			reason = "ambiguous_image"
			return false
		}
		seen[k.Str] = true
		if v.Type == gjson.Null {
			return true
		}
		if v.Type != gjson.String {
			reason = "invalid_shape"
			return false
		}
		s := strings.Trim(v.Str, " \r\n\t")
		if s == "" {
			return true
		}
		if k.Str == "url" && (strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")) {
			// Inline data always wins. Only a sole remote result is eligible
			// for the launcher's separate, bounded delivery step.
			remote = true
			return true
		}
		if payload != "" {
			reason = "ambiguous_image"
			return false
		}
		if strings.HasPrefix(s, "data:") {
			header, content, ok := strings.Cut(s, ",")
			switch header {
			case "data:image/png;base64", "data:image/jpeg;base64", "data:image/webp;base64":
				if ok && content != "" {
					declared = header[len("data:") : len(header)-len(";base64")]
					payload = content
					return true
				}
			}
			reason = "invalid_data_url"
			return false
		}
		if k.Str == "url" {
			reason = "invalid_data_url"
			return false
		}
		payload = s
		return true
	})
	if reason != "" {
		return "", "", reason
	}
	if payload == "" {
		if remote {
			return "", "", "url_only"
		}
		return "", "", "missing_image"
	}
	return payload, declared, ""
}

// Standard decoders can stop at the first frame or ignore animation chunks.
// Enforce the same single-image framing as the Windows helper before decoding.
func launcherSingleFrame(raw []byte, format string) bool {
	switch format {
	case "png":
		for b := raw[8:]; len(b) >= 12; {
			n := binary.BigEndian.Uint32(b)
			if n > uint32(len(b)-12) {
				return false
			}
			switch string(b[4:8]) {
			case "acTL", "fcTL", "fdAT":
				return false
			case "IEND":
				return len(b) == 12 && n == 0
			}
			b = b[12+n:]
		}
	case "webp":
		if binary.LittleEndian.Uint32(raw[4:]) != uint32(len(raw)-8) {
			return false
		}
		frame := false
		for b := raw[12:]; len(b) > 0; {
			if len(b) < 8 {
				return false
			}
			n := binary.LittleEndian.Uint32(b[4:])
			if n > uint32(len(b)-8) || n+n%2 > uint32(len(b)-8) {
				return false
			}
			switch string(b[:4]) {
			case "ANIM", "ANMF":
				return false
			case "VP8X":
				if n != 10 || frame || b[8]&2 != 0 {
					return false
				}
			case "VP8 ", "VP8L":
				if frame {
					return false
				}
				frame = true
			}
			b = b[8+n+n%2:]
		}
		return frame
	case "jpeg":
		// Skip length-delimited metadata, including embedded EXIF thumbnails.
		for b := raw[2:]; len(b) > 0; {
			i := bytes.IndexByte(b, 0xff)
			if i < 0 {
				return false
			}
			b = b[i+1:]
			for len(b) > 0 && b[0] == 0xff {
				b = b[1:]
			}
			if len(b) == 0 {
				return false
			}
			tag := b[0]
			b = b[1:]
			if tag == 0xd9 {
				return len(b) == 0
			}
			if tag == 0 || tag >= 0xd0 && tag <= 0xd7 {
				continue
			}
			if len(b) < 2 || tag == 0xd8 {
				return false
			}
			n := int(binary.BigEndian.Uint16(b))
			if n < 2 || n > len(b) || tag == 0xe2 && bytes.HasPrefix(b[2:n], []byte("MPF\x00")) {
				return false
			}
			b = b[n:]
		}
	}
	return false
}
