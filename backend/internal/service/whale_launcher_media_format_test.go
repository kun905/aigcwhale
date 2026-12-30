package service

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestLauncherMediaFormat(t *testing.T) {
	var jpg, pngData bytes.Buffer
	im := image.NewRGBA(image.Rect(0, 0, 8, 8))
	if err := jpeg.Encode(&jpg, im, nil); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&pngData, im); err != nil {
		t.Fatal(err)
	}
	tinyWebP, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	if err != nil {
		t.Fatal(err)
	}
	wave := []byte("RIFF&\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x44\xac\x00\x00\x88\x58\x01\x00\x02\x00\x10\x00data\x02\x00\x00\x00\x00\x00")
	frame := make([]byte, 417) // MPEG-1 Layer III, 128 kbps at 44.1 kHz.
	copy(frame, "\xff\xfb\x90\x00")
	mp3 := append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), bytes.Repeat(frame, 2)...)
	box := func(name, body string) string {
		s := []byte("0000" + name + body)
		binary.BigEndian.PutUint32(s, uint32(len(s)))
		return string(s)
	}
	video := box("ftyp", "isom0000") + box("moov", box("trak", box("mdia", box("hdlr", "00000000vide")))) + box("mdat", "sample")
	dir := t.TempDir()
	check := func(t *testing.T, mime string, content []byte, ok bool) {
		t.Helper()
		f, err := os.CreateTemp(dir, "media-*")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.Write(content); err != nil {
			t.Fatal(err)
		}
		// Validate with the caller's file offset still at EOF.
		if err := validateLauncherMedia(f, mime); (err == nil) != ok {
			t.Fatalf("mime=%s bytes=%d accepted=%t, expected %t, err=%v", mime, len(content), err == nil, ok, err)
		}
	}
	valid := map[string][]byte{
		"image/jpeg": jpg.Bytes(), "image/png": pngData.Bytes(), "image/webp": tinyWebP,
		"video/mp4": []byte(video), "audio/wav": wave, "audio/mpeg": mp3,
	}
	for mime, b := range valid {
		t.Run(mime, func(t *testing.T) {
			check(t, mime, b, true)
			check(t, mime, b[:len(b)-1], false)
			check(t, mime, b[:12], false)
			check(t, mime, nil, false)
			for other := range valid {
				if other != mime {
					check(t, other, b, false)
				}
			}
		})
	}
	check(t, "application/octet-stream", jpg.Bytes(), false)
	check(t, "video/mp4", bytes.Replace([]byte(video), []byte("vide"), []byte("soun"), 1), false)
	check(t, "video/mp4", []byte(box("ftyp", "isom0000")+"\x00\x00\x00\x01moov\xff\xff\xff\xff\xff\xff\xff\xff"), false)
	check(t, "audio/mpeg", []byte("ID3\x04\x00\x00\x00\x00\x00\x04junk"), false)
	check(t, "audio/mpeg", frame, true)
	check(t, "audio/wav", bytes.Replace(wave, []byte("data"), []byte("JUNK"), 1), false)
	extended := append(bytes.Clone(wave[:36]), []byte("\x16\x00\x10\x00\x04\x00\x00\x00\x01\x00\x00\x00\x00\x00\x10\x00\x80\x00\x00\xaa\x00\x38\x9b\x71")...)
	extended = append(extended, wave[36:]...)
	extended[4], extended[16], extended[20], extended[21] = 62, 40, 0xfe, 0xff
	check(t, "audio/wav", extended, true)
	extended[44] = 0x55 // non-PCM, non-float subtype
	check(t, "audio/wav", extended, false)
	check(t, "image/webp", bytes.Replace(tinyWebP, []byte("VP8 "), []byte("ANIM"), 1), false)
	check(t, "image/png", append(bytes.Clone(pngData.Bytes()[:33]), pngData.Bytes()[pngData.Len()-12:]...), false)
}

// Optional local end-to-end fixtures stay outside the repository.
func TestLauncherMediaFormatSamples(t *testing.T) {
	dir := os.Getenv("AIWHALE_VIDEO_SAMPLE_DIR")
	if dir == "" {
		t.Skip("set AIWHALE_VIDEO_SAMPLE_DIR to the launcher test media directory")
	}
	for name, mime := range map[string]string{"dog.jpg": "image/jpeg", "flower.mp4": "video/mp4", "bark2.wav": "audio/wav"} {
		t.Run(name, func(t *testing.T) {
			f, err := os.Open(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := validateLauncherMedia(f, mime); err != nil {
				t.Fatal(err)
			}
		})
	}
}
