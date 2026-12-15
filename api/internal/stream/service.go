// Package stream orquesta las cámaras: WebRTC -> RTSP, snapshots y health.
package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/develpudu/personal-smarthome-api/api/internal/config"
	"github.com/develpudu/personal-smarthome-api/api/internal/rtsp"
	"github.com/develpudu/personal-smarthome-api/api/internal/smarthome"
	"github.com/develpudu/personal-smarthome-api/api/internal/snapshot"
	"github.com/develpudu/personal-smarthome-api/api/internal/viewer"
)

// Options configura el servicio.
type Options struct {
	RTSPAddr    string
	RTPAddr     string
	RTCPAddr    string
	HTTPAddr    string
	FFmpegPath  string
	SnapshotTTL time.Duration
}

// Health es el estado visible de una cámara.
type Health struct {
	Connected bool      `json:"connected"`
	Codec     string    `json:"codec,omitempty"`
	LastError string    `json:"lastError,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Camera es una cámara con su stream RTSP, snapshot y conexión WebRTC.
type Camera struct {
	Device  smarthome.Device
	Slug    string
	Path    string
	RTSPURL string

	stream *rtsp.CameraStream
	snap   *snapshot.Grabber
	viewer *viewer.Viewer

	mu     sync.RWMutex
	health Health
}

// Health devuelve una copia del estado.
func (c *Camera) Health() Health {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.health
}

// Service contiene todas las cámaras y los servidores locales.
type Service struct {
	cfg  config.Config
	opts Options
	log  *slog.Logger

	client  *smarthome.Client
	rtspSrv *rtsp.Server
	httpSrv *http.Server

	cameras []*Camera
	bySlug  map[string]*Camera
}

// New crea el servicio.
func New(cfg config.Config, opts Options, log *slog.Logger) *Service {
	return &Service{
		cfg:    cfg,
		opts:   opts,
		log:    log,
		client: smarthome.NewClient(cfg.BaseURL, cfg.Token, cfg.DeviceUID),
		rtspSrv: rtsp.NewServer(opts.RTSPAddr, opts.RTPAddr, opts.RTCPAddr,
			log.With("component", "rtsp")),
		bySlug: make(map[string]*Camera),
	}
}

// AddCamera registra una cámara. El stream se inicializa en Run, cuando el
// servidor RTSP ya está escuchando.
func (s *Service) AddCamera(device smarthome.Device) error {
	slug := Slug(device.MAC)
	if _, ok := s.bySlug[slug]; ok {
		return fmt.Errorf("cámara %s duplicada", device.MAC)
	}
	cam := &Camera{
		Device: device,
		Slug:   slug,
		Path:   "cam/" + slug,
	}
	cam.health = Health{UpdatedAt: time.Now()}

	s.cameras = append(s.cameras, cam)
	s.bySlug[slug] = cam
	return nil
}

// initCamera crea el stream RTSP, el snapshot y el viewer de una cámara.
func (s *Service) initCamera(cam *Camera) error {
	cs, err := rtsp.NewCameraStream(s.rtspSrv, cam.Path, s.log.With("component", "rtsp"))
	if err != nil {
		return err
	}
	cam.stream = cs
	cam.RTSPURL = fmt.Sprintf("rtsp://127.0.0.1:%s/%s", portOf(s.opts.RTSPAddr), cam.Path)
	cam.snap = snapshot.New(cam.RTSPURL, s.opts.FFmpegPath, s.opts.SnapshotTTL)

	cam.viewer = viewer.New(s.client, cam.Device.MAC, cs,
		s.log.With("camera", cam.Device.Nickname, "mac", cam.Device.MAC),
		func(st viewer.State) {
			cam.mu.Lock()
			defer cam.mu.Unlock()
			if st.Connected {
				cam.health.Connected = true
				cam.health.Codec = st.Codec
				cam.health.LastError = ""
			} else {
				cam.health.Connected = false
				if st.Err != nil {
					cam.health.LastError = st.Err.Error()
				}
			}
			cam.health.UpdatedAt = time.Now()
		})
	return nil
}

// Run levanta RTSP + HTTP y mantiene los streams hasta cancelar ctx.
func (s *Service) Run(ctx context.Context) error {
	if err := s.rtspSrv.Start(); err != nil {
		return fmt.Errorf("iniciando RTSP: %w", err)
	}
	defer s.rtspSrv.Close()

	for _, cam := range s.cameras {
		if err := s.initCamera(cam); err != nil {
			return fmt.Errorf("cámara %s: %w", cam.Device.Nickname, err)
		}
		go cam.viewer.Run(ctx)
		s.log.Info("cámara lista",
			"name", cam.Device.Nickname,
			"ip", cam.Device.IP(),
			"rtsp", cam.RTSPURL,
			"snapshot", fmt.Sprintf("http://127.0.0.1:%s/snapshot/%s.jpg", portOf(s.opts.HTTPAddr), cam.Slug))
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /snapshot/{name}", s.handleSnapshot)
	mux.HandleFunc("GET /{$}", s.handleIndex)

	s.httpSrv = &http.Server{
		Addr:              s.opts.HTTPAddr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- s.httpSrv.ListenAndServe() }()
	s.log.Info("HTTP escuchando", "addr", s.opts.HTTPAddr)

	select {
	case <-ctx.Done():
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.httpSrv.Shutdown(shutdownCtx)
	return nil
}

func (s *Service) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSuffix(r.PathValue("name"), ".jpg")
	cam, ok := s.bySlug[slug]
	if !ok {
		http.Error(w, "cámara desconocida", http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	img, err := cam.snap.Get(ctx)
	if err != nil {
		s.log.Warn("snapshot falló", "camera", cam.Device.Nickname, "error", err)
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(img)
}

func (s *Service) handleHealth(w http.ResponseWriter, _ *http.Request) {
	type cameraHealth struct {
		Name string `json:"name"`
		MAC  string `json:"mac"`
		IP   string `json:"ip"`
		Slug string `json:"slug"`
		RTSP string `json:"rtsp"`
		Health
	}
	out := make([]cameraHealth, 0, len(s.cameras))
	for _, cam := range s.cameras {
		out = append(out, cameraHealth{
			Name: cam.Device.Nickname, MAC: cam.Device.MAC, IP: cam.Device.IP(),
			Slug: cam.Slug, RTSP: cam.RTSPURL, Health: cam.Health(),
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "cameras": out})
}

func (s *Service) handleIndex(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var b strings.Builder
	b.WriteString("<!doctype html><html><head><title>personal-smarthome-api</title></head><body><h1>personal-smarthome-api</h1><ul>")
	for _, cam := range s.cameras {
		h := cam.Health()
		state := "desconectada"
		if h.Connected {
			state = "conectada " + h.Codec
		}
		fmt.Fprintf(&b, `<li><strong>%s</strong> (%s) — %s<br>RTSP: <code>%s</code> · <a href="/snapshot/%s.jpg">snapshot</a></li>`,
			html.EscapeString(cam.Device.Nickname), html.EscapeString(cam.Device.IP()),
			html.EscapeString(state), html.EscapeString(cam.RTSPURL), html.EscapeString(cam.Slug))
	}
	b.WriteString("</ul></body></html>")
	_, _ = w.Write([]byte(b.String()))
}

// Slug normaliza una MAC para usarla en URLs: 185073072E96 -> 185073072e96.
func Slug(mac string) string {
	repl := strings.NewReplacer(":", "", "-", "", ".", "")
	return strings.ToLower(repl.Replace(strings.TrimSpace(mac)))
}

func portOf(addr string) string {
	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return "8554"
	}
	return port
}
