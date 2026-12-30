package service

import (
	"bufio"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"golang.org/x/image/webp"
)

var errLauncherMediaFormat = errors.New("invalid launcher media format")

// Validate the declared format and container structure without expanding pixels
// or decoding untrusted streams. The caller already enforces per-kind byte limits.
func validateLauncherMedia(f *os.File, contentType string) error {
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < 12 || st.Size() > 50<<20 {
		return errLauncherMediaFormat
	}
	r := io.NewSectionReader(f, 0, st.Size())
	var cfg image.Config
	switch contentType {
	case "image/jpeg":
		var tail [2]byte
		if _, err := r.ReadAt(tail[:], r.Size()-2); err != nil || tail != [2]byte{0xff, 0xd9} {
			return errLauncherMediaFormat
		}
		cfg, err = jpeg.DecodeConfig(r)
	case "image/png":
		if !launcherPNGChunks(r) {
			return errLauncherMediaFormat
		}
		cfg, err = png.DecodeConfig(r)
	case "image/webp":
		if !launcherRIFF(r, "WEBP") {
			return errLauncherMediaFormat
		}
		cfg, err = webp.DecodeConfig(r)
	case "audio/wav":
		if launcherRIFF(r, "WAVE") {
			return nil
		}
		return errLauncherMediaFormat
	case "audio/mpeg":
		return launcherMP3(r)
	case "video/mp4":
		return launcherMP4(r)
	default:
		return errLauncherMediaFormat
	}
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 64<<20 {
		return errLauncherMediaFormat
	}
	return nil
}

// DecodeConfig alone can succeed on a file ending just after IHDR.
func launcherPNGChunks(r *io.SectionReader) bool {
	var h [12]byte
	data := false
	pos := int64(8)
	for i := 0; i < 16384 && pos+12 <= r.Size(); i++ {
		if _, err := r.ReadAt(h[:], pos); err != nil {
			return false
		}
		n := int64(binary.BigEndian.Uint32(h[:]))
		pos += 12 + n
		switch string(h[4:8]) {
		case "IDAT":
			data = data || n > 0
		case "IEND":
			return data && n == 0 && pos == r.Size() && binary.BigEndian.Uint32(h[8:]) == 0xae426082
		}
	}
	return false
}

func launcherRIFF(r *io.SectionReader, form string) bool {
	var h [16]byte
	le := binary.LittleEndian
	if _, err := r.ReadAt(h[:12], 0); err != nil || string(h[:4]) != "RIFF" ||
		string(h[8:12]) != form || int64(le.Uint32(h[4:]))+8 != r.Size() {
		return false
	}
	var align int64
	var payload bool
	pos := int64(12)
	for i := 0; i < 4096 && pos+8 <= r.Size(); i++ {
		if _, err := r.ReadAt(h[:8], pos); err != nil {
			return false
		}
		n := int64(le.Uint32(h[4:]))
		pos += 8
		if pos+n > r.Size() {
			return false
		}
		chunk := string(h[:4])
		switch {
		case form == "WEBP":
			// DecodeConfig stops at the VP8X canvas for extended WebP.
			// Require a real, single static frame as well.
			switch chunk {
			case "ANIM", "ANMF":
				return false
			case "VP8 ", "VP8L":
				if _, err := r.ReadAt(h[:6], pos); err != nil || payload {
					return false
				}
				payload = chunk == "VP8 " && n > 10 && string(h[3:6]) == "\x9d\x01\x2a" ||
					chunk == "VP8L" && n > 5 && h[0] == 0x2f
				if !payload {
					return false
				}
			}
		case chunk == "fmt ":
			if _, err := r.ReadAt(h[:], pos); err != nil || n < 16 || align != 0 {
				return false
			}
			code, channels, rate := le.Uint16(h[:]), int64(le.Uint16(h[2:])), int64(le.Uint32(h[4:]))
			byteRate := int64(le.Uint32(h[8:]))
			align = int64(le.Uint16(h[12:]))
			bits := int64(le.Uint16(h[14:]))
			if code == 0xfffe { // WAVE_FORMAT_EXTENSIBLE carries the encoding in its subformat GUID.
				if _, err := r.ReadAt(h[:], pos+24); n < 40 || err != nil ||
					string(h[2:]) != "\x00\x00\x00\x00\x10\x00\x80\x00\x00\xaa\x00\x38\x9b\x71" {
					return false
				}
				code = le.Uint16(h[:])
			}
			if (code != 1 && code != 3) || rate == 0 ||
				channels == 0 || bits == 0 || bits > 64 || align != channels*((bits+7)/8) || byteRate != rate*align {
				return false
			}
		case chunk == "data":
			if align == 0 || n == 0 || n%align != 0 {
				return false
			}
			payload = true
		}
		pos += n + n%2 // RIFF pads odd-sized chunks to a word boundary.
	}
	return pos == r.Size() && payload
}

// Verify the full chain of MPEG Layer III frame lengths, including VBR files.
func launcherMP3(r *io.SectionReader) error {
	br := bufio.NewReader(r)
	h, err := br.Peek(10)
	if err != nil {
		return errLauncherMediaFormat
	}
	left := int(r.Size())
	if string(h[:3]) == "ID3" {
		if h[3] < 2 || h[3] > 4 || (h[6]|h[7]|h[8]|h[9])&128 != 0 {
			return errLauncherMediaFormat
		}
		n := 10 + int(h[6])<<21 + int(h[7])<<14 + int(h[8])<<7 + int(h[9])
		if h[3] == 4 && h[5]&0x10 != 0 {
			n += 10 // ID3v2.4 footer
		}
		if n >= left {
			return errLauncherMediaFormat
		}
		if _, err := br.Discard(n); err != nil {
			return errLauncherMediaFormat
		}
		left -= n
	}
	for frames := 0; left > 0; frames++ {
		h, err = br.Peek(4)
		if err != nil {
			return errLauncherMediaFormat
		}
		if frames > 0 && left == 128 && string(h[:3]) == "TAG" {
			return nil
		}
		version, bitrate, freq := h[1]>>3&3, h[2]>>4, h[2]>>2&3
		if h[0] != 0xff || h[1]&0xe6 != 0xe2 || version == 1 || bitrate == 0 || bitrate == 15 || freq == 3 {
			return errLauncherMediaFormat
		}
		rate := [...]int{44100, 48000, 32000}[freq]
		kbps := [...]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}[bitrate]
		if version != 3 {
			kbps = [...]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}[bitrate]
			// MPEG-2 has half as many samples per frame at half the sample
			// rate. MPEG-2.5 halves the rate once more.
			if version == 0 {
				rate /= 2
			}
		}
		n := 144000*kbps/rate + int(h[2]>>1&1)
		if _, err := br.Discard(n); err != nil {
			return errLauncherMediaFormat
		}
		left -= n
	}
	return nil
}

// Avoid copying a whole 50 MiB video into RAM. Walk actual top-level box
// lengths, then pass bounded metadata and a media marker to the shared
// MP4 validator for brand and video-track checks.
func launcherMP4(r *io.SectionReader) error {
	be := binary.BigEndian
	var h [16]byte
	var metadata []byte
	var media bool
	pos := int64(0)
	for i := 0; i < 4096 && pos < r.Size(); i++ {
		if _, err := r.ReadAt(h[:8], pos); err != nil {
			return errLauncherMediaFormat
		}
		typ := string(h[4:8])
		header, n := int64(8), int64(be.Uint32(h[:4]))
		switch n {
		case 0:
			n = r.Size() - pos
		case 1:
			if _, err := r.ReadAt(h[8:], pos+8); err != nil {
				return errLauncherMediaFormat
			}
			header, n = 16, int64(be.Uint64(h[8:]))
		}
		if n < header || n > r.Size()-pos || i == 0 && typ != "ftyp" {
			return errLauncherMediaFormat
		}
		switch typ {
		case "ftyp", "moov":
			if int64(len(metadata))+n > 4<<20 {
				return errLauncherMediaFormat
			}
			be.PutUint32(h[:4], uint32(8+n-header))
			metadata = append(metadata, h[:8]...)
			start := len(metadata)
			metadata = append(metadata, make([]byte, n-header)...)
			if _, err := r.ReadAt(metadata[start:], pos+header); err != nil {
				return errLauncherMediaFormat
			}
		case "mdat":
			media = media || n > header
		}
		pos += n
	}
	if !media || pos != r.Size() {
		return errLauncherMediaFormat
	}
	return openaivideo.ValidateMP4(append(metadata, "\x00\x00\x00\x08mdat"...))
}
