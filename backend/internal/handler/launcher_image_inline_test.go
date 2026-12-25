//go:build unit

package handler

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLauncherImageInlineNormalization(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var p, j bytes.Buffer
	require.NoError(t, png.Encode(&p, img))
	require.NoError(t, jpeg.Encode(&j, img, nil))
	// Synthetic single-pixel lossless WebP, also used in the MCP codec tests.
	webp := []byte("RIFF\x1a\x00\x00\x00WEBPVP8L\r\x00\x00\x00\x2f\x00\x00\x00\x10\x07\x10\x11\x11\x88\x88\xfe\x07\x00")
	enc := base64.StdEncoding.EncodeToString
	png64, jpeg64, webp64 := enc(p.Bytes()), enc(j.Bytes()), enc(webp)
	for _, tc := range []struct {
		field, value, want string
	}{
		{"b64_json", png64, png64},
		{"base64", " \t" + jpeg64[:7] + "\r\n" + jpeg64[7:], jpeg64},
		{"image_base64", strings.TrimRight(webp64, "="), webp64},
		{"url", "data:image/png;base64," + png64, png64},
		{"url", "data:image/jpeg;base64," + jpeg64, jpeg64},
		{"url", "data:image/webp;base64," + webp64, webp64},
		{"b64_json", "data:image/png;base64,\r\n" + png64, png64},
	} {
		item := map[string]string{"url": "https://invalid.example/private", "revised_prompt": "ignored"}
		item[tc.field] = tc.value
		body, err := json.Marshal(map[string]any{"data": []any{item}})
		require.NoError(t, err)
		got, reason := normalizeLauncherImage(body)
		require.Empty(t, reason, tc.field)
		require.Equal(t, tc.want, got)
	}

	oversize := func(w, h uint32) string {
		data := bytes.Clone(p.Bytes())
		binary.BigEndian.PutUint32(data[16:], w)
		binary.BigEndian.PutUint32(data[20:], h)
		binary.BigEndian.PutUint32(data[29:], crc32.ChecksumIEEE(data[12:29]))
		return enc(data)
	}
	broken := bytes.Clone(p.Bytes())
	broken[len(broken)-13] ^= 1 // invalid IDAT checksum, valid IHDR
	for _, tc := range []struct{ value, why string }{
		{"YQ==", "not_image"},
		{"YR==", "invalid_base64"}, // nonzero unused bits
		{"YQ=", "invalid_base64"},
		{"_-aA", "invalid_base64"},
		{"data:image/png;charset=UTF-8;base64," + png64, "invalid_data_url"},
		{"data:image/webp;base64," + jpeg64, "format_mismatch"},
		{oversize(8193, 1), "invalid_dimensions"},
		{oversize(4097, 4096), "invalid_dimensions"},
		{enc(broken), "corrupt_image"},
		{enc(p.Bytes()[:p.Len()-1]), "corrupt_image"},
		{enc(j.Bytes()[:j.Len()-1]), "corrupt_image"},
		{enc(webp[:len(webp)-1]), "corrupt_image"},
		{enc(bytes.Repeat(j.Bytes(), 2)), "corrupt_image"},
	} {
		got, reason := normalizeLauncherImage([]byte(`{"data":[{"b64_json":"` + tc.value + `"}]}`))
		require.Empty(t, got)
		require.Equal(t, tc.why, reason)
	}
}

func TestLauncherImageInlineEnvelope(t *testing.T) {
	for _, tc := range []struct{ body, why string }{
		{"{", "invalid_json"},
		{`{"data":{}}`, "invalid_shape"},
		{`{"data":[]}`, "missing_image"},
		{`{"data":[{},{}]}`, "multiple_images"},
		{`{"data":[],"data":[{}]}`, "ambiguous_image"},
		{`{"data":[{"base64":"a","base64":"b"}]}`, "ambiguous_image"},
		{`{"data":[{"base64":"a","b64_json":"b"}]}`, "ambiguous_image"},
		{`{"data":[{"url":"https://invalid.example/private"}]}`, "url_only"},
		{`{"data":[{"url":"file:///private"}]}`, "invalid_data_url"},
	} {
		result, reason := normalizeLauncherImage([]byte(tc.body))
		require.Empty(t, result)
		require.Equal(t, tc.why, reason)
	}
	body := bytes.Repeat([]byte("A"), launcherMaxResponseBytes+1)
	_, reason := normalizeLauncherImage(body)
	require.Equal(t, "response_too_large", reason)
	body = body[:launcherMaxResponseBytes]
	const end = `"}]}`
	copy(body, `{"data":[{"b64_json":"`)
	copy(body[len(body)-len(end):], end)
	_, reason = normalizeLauncherImage(body)
	require.Equal(t, "image_too_large", reason)
}
