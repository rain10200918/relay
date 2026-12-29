package storage

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"time"

	"relay/internal/domain/media"
)

func inspect(ctx context.Context, file string, expected string) (media.Meta, error) {
	var out media.Meta
	f, e := os.Open(file)
	if e != nil {
		return out, e
	}
	defer f.Close()
	var sig [512]byte
	n, _ := f.Read(sig[:])
	mime := media.CanonicalMIME(http.DetectContentType(sig[:n]))
	var probe struct {
		Streams []struct {
			Type          string `json:"codec_type"`
			Width, Height int
		}
		Format struct{ Duration string }
	}
	// 只接收局部单文件，拒绝播放列表、协议和外部引用。
	if media.Kind(mime) == "" && !(n >= 12 && string(sig[4:8]) == "ftyp") && !(n > 4 && string(sig[:4]) == "fLaC") && !(n > 2 && sig[0] == 255 && sig[1]&224 == 224) {
		return out, errors.New("unsupported signature")
	}
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	b, e := exec.CommandContext(pctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file", "-show_entries", "stream=codec_type,width,height:format=duration", "-of", "json", file).Output()
	if e != nil || json.Unmarshal(b, &probe) != nil {
		return out, errors.New("invalid media")
	}
	hasAudio, hasVideo := false, false
	for _, s := range probe.Streams {
		if s.Type == "audio" {
			hasAudio = true
		}
		if s.Type == "video" {
			hasVideo = true
			out.Width = s.Width
			out.Height = s.Height
		}
	}
	if n >= 12 && string(sig[4:8]) == "ftyp" {
		if !hasVideo {
			mime = "audio/mp4"
		} else if string(sig[8:12]) == "qt  " {
			mime = "video/quicktime"
		} else {
			mime = "video/mp4"
		}
	}
	if n > 4 && string(sig[:4]) == "fLaC" {
		mime = "audio/flac"
	}
	if n > 2 && sig[0] == 255 && sig[1]&224 == 224 && hasAudio && !hasVideo {
		mime = "audio/mpeg"
	}
	if media.Kind(mime) != expected || expected == "audio" && (!hasAudio || hasVideo) || expected != "audio" && (!hasVideo || out.Width < 1 || out.Height < 1 || int64(out.Width)*int64(out.Height) > 64000000) {
		return out, errors.New("media type mismatch")
	}
	if expected != "image" {
		d, _ := strconv.ParseFloat(probe.Format.Duration, 64)
		out.Duration = int64(math.Round(d * 1000))
		if out.Duration <= 0 || out.Duration > 300000 {
			return out, errors.New("invalid duration")
		}
	}
	// 完整解码，截断文件不算可交付。
	if exec.CommandContext(pctx, "ffmpeg", "-nostdin", "-v", "error", "-xerror",
		"-filter_threads", "1", "-filter_complex_threads", "1", "-threads", "2",
		"-protocol_whitelist", "file", "-i", file, "-threads", "1", "-f", "null", "-").Run() != nil {
		return out, errors.New("decode failure")
	}
	out.MIME = mime
	return out, nil
}
