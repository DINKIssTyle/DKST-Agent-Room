package room

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image/gif"
	"image/png"
	"net/http"
	"strings"
)

const avatarLimit = 8 << 20

func ValidAvatar(value string) bool {
	header, b64, ok := strings.Cut(value, ",")
	if !ok || len(b64) > base64.StdEncoding.EncodedLen(avatarLimit) {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) > avatarLimit {
		return false
	}
	switch header {
	case "data:image/png;base64":
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width != 128 || cfg.Height != 128 {
			return false
		}
		_, err = png.Decode(bytes.NewReader(raw))
		return err == nil
	case "data:image/gif;base64":
		cfg, err := gif.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > 32000000 || raw[len(raw)-1] != 0x3b {
			return false
		}
		// Check the first frame without expanding every frame in memory.
		_, err = gif.Decode(bytes.NewReader(raw))
		return err == nil
	case "data:image/webp;base64":
		return animatedWebP(raw)
	}
	return false
}

// Animated WebP uses a VP8X canvas, an ANIM header and ANMF frames.
// Preserve the encoded stream so the browser handles timing and compositing.
func animatedWebP(b []byte) bool {
	le := binary.LittleEndian
	if len(b) < 30 || string(b[:4]) != "RIFF" || int(le.Uint32(b[4:])) != len(b)-8 ||
		string(b[8:16]) != "WEBPVP8X" || le.Uint32(b[16:]) != 10 || b[20]&2 == 0 {
		return false
	}
	dim := func(p []byte) int64 { return 1 + int64(p[0]) + int64(p[1])<<8 + int64(p[2])<<16 }
	if dim(b[24:])*dim(b[27:]) > 32000000 {
		return false
	}
	anim, frame := false, false
	for b = b[30:]; len(b) > 0; {
		if len(b) < 8 {
			return false
		}
		n := int(le.Uint32(b[4:]))
		end := 8 + n + n%2
		if end > len(b) {
			return false
		}
		switch string(b[:4]) {
		case "ANIM":
			if anim || n != 6 {
				return false
			}
			anim = true
		case "ANMF":
			if !anim || n < 24 {
				return false
			}
			frame = true
		}
		b = b[end:]
	}
	return frame
}

// The desktop list uses versioned URLs to avoid embedding every animation
// in every admin state refresh.
func (s *Service) DesktopAvatar(w http.ResponseWriter, r *http.Request) {
	var data string
	if s.db.QueryRow("select data from avatars where version=?", r.PathValue("version")).Scan(&data) != nil {
		http.NotFound(w, r)
		return
	}
	_, encoded, _ := strings.Cut(data, ",")
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(raw))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Write(raw)
}
