package rtsp

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
)

// CameraStream es un stream RTSP de una cámara: un track H264 que se
// distribuye a todos los clientes conectados.
type CameraStream struct {
	Path   string
	Desc   *description.Session
	Stream *gortsplib.ServerStream

	media *description.Media
	h264  *format.H264
	enc   *rtph264.Encoder
	log   *slog.Logger

	mu        sync.Mutex
	hasParams bool
	lastWrite time.Time
}

// NewCameraStream crea el track H264 y lo registra en el servidor.
func NewCameraStream(server *Server, path string, log *slog.Logger) (*CameraStream, error) {
	h264 := &format.H264{PayloadTyp: 96, PacketizationMode: 1}
	media := &description.Media{
		Type:    description.MediaTypeVideo,
		Formats: []format.Format{h264},
	}
	desc := &description.Session{Medias: []*description.Media{media}}

	st := &gortsplib.ServerStream{Server: server.inner, Desc: desc}
	if err := st.Initialize(); err != nil {
		return nil, fmt.Errorf("inicializando stream RTSP: %w", err)
	}
	enc, err := h264.CreateEncoder()
	if err != nil {
		st.Close()
		return nil, fmt.Errorf("creando encoder H264: %w", err)
	}
	cs := &CameraStream{
		Path:   path,
		Desc:   desc,
		Stream: st,
		media:  media,
		h264:   h264,
		enc:    enc,
		log:    log.With("rtspPath", path),
	}
	server.Register(cs)
	return cs, nil
}

// WriteAU empaqueta un access unit H264 en RTP y lo publica en el stream.
func (s *CameraStream) WriteAU(au [][]byte, timestamp uint32) error {
	if len(au) == 0 {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Guardar SPS/PPS para el DESCRIBE de los clientes que se conecten después.
	if !s.hasParams {
		var sps, pps []byte
		for _, nalu := range au {
			if len(nalu) == 0 {
				continue
			}
			switch nalu[0] & 0x1f {
			case 7:
				sps = nalu
			case 8:
				pps = nalu
			}
		}
		if sps != nil && pps != nil {
			s.h264.SPS = append([]byte(nil), sps...)
			s.h264.PPS = append([]byte(nil), pps...)
			s.hasParams = true
			s.Stream.ReloadDesc()
			s.log.Debug("SPS/PPS detectados y publicados en el DESCRIBE")
		}
	}

	packets, err := s.enc.Encode(au)
	if err != nil {
		return fmt.Errorf("empaquetando H264: %w", err)
	}
	for _, pkt := range packets {
		pkt.Timestamp = timestamp
		if err := s.Stream.WritePacketRTP(s.media, pkt); err != nil {
			return fmt.Errorf("escribiendo RTP en el stream RTSP: %w", err)
		}
	}
	s.lastWrite = time.Now()
	return nil
}

// LastWrite devuelve cuándo se escribió el último access unit.
func (s *CameraStream) LastWrite() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastWrite
}

// Close libera el stream.
func (s *CameraStream) Close() { s.Stream.Close() }

// Server es un servidor RTSP con múltiples cámaras registradas por path.
type Server struct {
	inner   *gortsplib.Server
	log     *slog.Logger
	mu      sync.RWMutex
	streams map[string]*CameraStream
}

// NewServer crea el servidor RTSP. Solo soporta RTSP over TCP (interleaved):
// el transporte UDP se descartó por ser poco confiable en redes domésticas.
func NewServer(rtspAddr string, log *slog.Logger) *Server {
	s := &Server{
		log:     log,
		streams: make(map[string]*CameraStream),
	}
	s.inner = &gortsplib.Server{
		RTSPAddress: rtspAddr,
		Handler:     s,
	}
	return s
}

// Register agrega un stream bajo su path.
func (s *Server) Register(cs *CameraStream) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.streams[strings.ToLower(normalizePath(cs.Path))] = cs
}

// Lookup busca un stream por path. El nombre de cámara (MAC) no distingue
// mayúsculas: /cam/185073072E96 y /cam/185073072e96 son el mismo stream.
func (s *Server) Lookup(path string) (*CameraStream, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cs, ok := s.streams[strings.ToLower(normalizePath(path))]
	return cs, ok
}

// Start inicia el servidor.
func (s *Server) Start() error { return s.inner.Start() }

// Close detiene el servidor.
func (s *Server) Close() { s.inner.Close() }

// Wait bloquea hasta que el servidor termine.
func (s *Server) Wait() error { return s.inner.Wait() }

// --- Handler de gortsplib ---

func (s *Server) OnConnOpen(_ *gortsplib.ServerHandlerOnConnOpenCtx) {
	s.log.Debug("RTSP: conexión abierta")
}

func (s *Server) OnConnClose(ctx *gortsplib.ServerHandlerOnConnCloseCtx) {
	s.log.Debug("RTSP: conexión cerrada", "error", ctx.Error)
}

func (s *Server) OnSessionOpen(_ *gortsplib.ServerHandlerOnSessionOpenCtx) {
	s.log.Debug("RTSP: sesión abierta")
}

func (s *Server) OnSessionClose(_ *gortsplib.ServerHandlerOnSessionCloseCtx) {
	s.log.Debug("RTSP: sesión cerrada")
}

func (s *Server) OnDescribe(ctx *gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	path := normalizePath(ctx.Path)
	cs, ok := s.Lookup(path)
	if !ok {
		s.log.Warn("RTSP: DESCRIBE de path desconocido", "path", ctx.Path)
		return &base.Response{StatusCode: base.StatusNotFound}, nil, nil
	}
	s.log.Info("RTSP: cliente conectado", "path", cs.Path)
	return &base.Response{StatusCode: base.StatusOK}, cs.Stream, nil
}

func (s *Server) OnSetup(ctx *gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	cs, ok := s.Lookup(ctx.Path)
	if !ok {
		return &base.Response{StatusCode: base.StatusNotFound}, nil, nil
	}
	return &base.Response{StatusCode: base.StatusOK}, cs.Stream, nil
}

func (s *Server) OnPlay(_ *gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	return &base.Response{StatusCode: base.StatusOK}, nil
}

func normalizePath(p string) string {
	for len(p) > 0 && p[0] == '/' {
		p = p[1:]
	}
	return p
}
