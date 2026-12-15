// Package snapshot obtiene frames JPEG del stream RTSP local usando ffmpeg.
package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Grabber captura un JPEG del RTSP con caché para no ejecutar ffmpeg
// en cada pedido de HomeKit.
type Grabber struct {
	rtspURL string
	ffmpeg  string
	ttl     time.Duration
	timeout time.Duration

	mu   sync.Mutex
	jpeg []byte
	at   time.Time
}

// New crea un grabber para la URL RTSP indicada.
func New(rtspURL, ffmpeg string, ttl time.Duration) *Grabber {
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	return &Grabber{rtspURL: rtspURL, ffmpeg: ffmpeg, ttl: ttl, timeout: 15 * time.Second}
}

// Get devuelve un JPEG, usando la caché si sigue vigente.
func (g *Grabber) Get(ctx context.Context) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if len(g.jpeg) > 0 && time.Since(g.at) < g.ttl {
		return g.jpeg, nil
	}

	img, err := g.grab(ctx)
	if err != nil {
		return nil, err
	}
	g.jpeg = img
	g.at = time.Now()
	return img, nil
}

func (g *Grabber) grab(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, g.ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-rtsp_transport", "tcp",
		"-i", g.rtspURL,
		"-frames:v", "1",
		"-f", "image2pipe",
		"-vcodec", "mjpeg",
		"-q:v", "3",
		"pipe:1",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if ctx.Err() != nil {
			return nil, fmt.Errorf("ffmpeg agotó el tiempo (%s): %s", g.timeout, msg)
		}
		return nil, fmt.Errorf("ffmpeg: %v: %s", err, msg)
	}
	if stdout.Len() == 0 {
		return nil, errors.New("ffmpeg no devolvió imagen")
	}
	return stdout.Bytes(), nil
}
