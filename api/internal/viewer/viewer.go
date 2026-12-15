// Package viewer se conecta al stream WebRTC (KVS) de una cámara y
// entrega los access units H264 a un escritor.
package viewer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/logging"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"

	"github.com/develpudu/personal-smarthome-api/api/internal/kvs"
	"github.com/develpudu/personal-smarthome-api/api/internal/smarthome"
)

// AUWriter recibe access units H264 (lista de NALUs) con su timestamp RTP.
type AUWriter interface {
	WriteAU(au [][]byte, timestamp uint32) error
}

// State es el estado de la conexión para health checks.
type State struct {
	Connected bool
	Codec     string
	Err       error
}

// Viewer mantiene el stream WebRTC de una cámara con reconexión.
type Viewer struct {
	client  *smarthome.Client
	mac     string
	writer  AUWriter
	iceMode string
	log     *slog.Logger
	onState func(State)
}

// New crea un viewer para la cámara indicada.
// iceMode: "auto" (default), "all" o "tls".
func New(client *smarthome.Client, mac string, writer AUWriter, iceMode string, log *slog.Logger, onState func(State)) *Viewer {
	return &Viewer{client: client, mac: mac, writer: writer, iceMode: iceMode, log: log, onState: onState}
}

// Run se conecta y reconecta hasta que el contexto se cancele.
func (v *Viewer) Run(ctx context.Context) {
	backoff := 2 * time.Second
	attempt := 0
	for ctx.Err() == nil {
		attempt++
		start := time.Now()
		err := v.connect(ctx, attempt)
		if ctx.Err() != nil {
			return
		}
		v.report(State{Err: err})
		if time.Since(start) > time.Minute {
			backoff = 2 * time.Second
		}
		v.log.Warn("stream desconectado, reintentando", "error", err, "backoff", backoff, "attempt", attempt)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

// useTLSOnly decide el transporte TURN del intento actual.
// En "auto" el primero usa todo y los siguientes fuerzan TLS/TCP,
// que es lo que suele funcionar cuando UDP 443 está bloqueado.
func (v *Viewer) useTLSOnly(attempt int) bool {
	switch v.iceMode {
	case "tls":
		return true
	case "all", "udp":
		return false
	default:
		return attempt > 1
	}
}

func (v *Viewer) report(st State) {
	if v.onState != nil {
		v.onState(st)
	}
}

func (v *Viewer) connect(ctx context.Context, attempt int) error {
	data, err := v.client.DeviceWebRTC(ctx, v.mac)
	if err != nil {
		return fmt.Errorf("get-device-webrtc: %w", err)
	}
	if data.WSSSignURL == "" {
		return errors.New("el BFF no devolvió wss_sign_url")
	}

	ws, err := kvs.Dial(ctx, decodeURI(data.WSSSignURL))
	if err != nil {
		return err
	}
	defer ws.Close()

	tlsOnly := v.useTLSOnly(attempt)
	if tlsOnly {
		v.log.Info("ICE: forzando TURN sobre TLS/TCP", "attempt", attempt)
	}
	pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(iceSettingEngine())).
		NewPeerConnection(webrtc.Configuration{ICEServers: buildICEServers(data.ICEURI, tlsOnly)})
	if err != nil {
		return fmt.Errorf("creando PeerConnection: %w", err)
	}
	defer pc.Close()

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-runCtx.Done()
		_ = ws.Close()
		_ = pc.Close()
	}()

	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		return fmt.Errorf("agregando transceiver: %w", err)
	}
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		return fmt.Errorf("agregando transceiver de audio: %w", err)
	}

	var localCandidates []kvs.ICECandidate
	var candMu sync.Mutex

	pc.OnICECandidate(func(cand *webrtc.ICECandidate) {
		if cand == nil {
			return
		}
		init := cand.ToJSON()
		v.log.Debug("candidato ICE local", "type", cand.Typ.String(), "protocol", cand.Protocol.String())
		payload := kvs.ICECandidate{
			Candidate:        init.Candidate,
			SDPMid:           init.SDPMid,
			SDPMLineIndex:    init.SDPMLineIndex,
			UsernameFragment: init.UsernameFragment,
		}
		candMu.Lock()
		localCandidates = append(localCandidates, payload)
		candMu.Unlock()
		if err := ws.SendICECandidate(payload); err != nil {
			v.log.Debug("no se pudo enviar candidato ICE", "error", err)
		}
	})

	pc.OnICEConnectionStateChange(func(st webrtc.ICEConnectionState) {
		v.log.Debug("ice connection", "state", st.String())
		if st == webrtc.ICEConnectionStateFailed {
			v.dumpICEStats(pc)
		}
	})
	pc.OnICEGatheringStateChange(func(st webrtc.ICEGatheringState) {
		v.log.Debug("ice gathering", "state", st.String())
	})

	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		codec := track.Codec().MimeType
		v.log.Info("track remota recibida", "codec", codec, "kind", track.Kind().String(), "ssrc", track.SSRC())
		if track.Kind() != webrtc.RTPCodecTypeVideo {
			for {
				if _, _, err := track.ReadRTP(); err != nil {
					return
				}
			}
		}
		if codec != webrtc.MimeTypeH264 {
			v.report(State{Err: fmt.Errorf("códec %s no soportado: se necesita H264", codec)})
			cancel()
			return
		}
		v.report(State{Connected: true, Codec: codec})
		v.readTrack(track)
		cancel()
	})

	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		v.log.Debug("peer connection", "state", st.String())
		switch st {
		case webrtc.PeerConnectionStateFailed,
			webrtc.PeerConnectionStateClosed:
			cancel()
		}
	})

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return fmt.Errorf("creando oferta: %w", err)
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		return fmt.Errorf("setLocalDescription: %w", err)
	}
	if err := ws.SendOffer(kvs.SDP{Type: "offer", SDP: offer.SDP}); err != nil {
		return fmt.Errorf("enviando oferta: %w", err)
	}
	v.log.Debug("oferta SDP", "sdp", sdpSummary(offer.SDP))
	v.log.Info("oferta SDP enviada", "clientId", data.ClientID)

	var pending []webrtc.ICECandidateInit
	for {
		msg, err := ws.ReadMessage()
		if err != nil {
			if runCtx.Err() != nil {
				return nil
			}
			return fmt.Errorf("signaling cerrado: %w", err)
		}
		if msg.MessageType == "" && len(msg.StatusResponse) == 0 {
			v.log.Debug("frame de signaling sin tipo", "raw", msg.Raw)
			continue
		}
		v.log.Debug("mensaje de signaling", "type", msg.MessageType, "payloadLen", len(msg.MessagePayload))
		switch msg.MessageType {
		case "SDP_ANSWER":
			var sdp kvs.SDP
			if err := kvs.DecodePayload(msg, &sdp); err != nil {
				return err
			}
			v.log.Debug("SDP answer", "sdp", sdpSummary(sdp.SDP))
			if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdp.SDP}); err != nil {
				return fmt.Errorf("setRemoteDescription: %w", err)
			}
			v.log.Info("respuesta SDP recibida")
			for _, cand := range pending {
				if err := pc.AddICECandidate(cand); err != nil {
					v.log.Debug("ICE candidato pendiente rechazado", "error", err)
				}
			}
			pending = nil
			// El master puede haber descartado los candidatos enviados antes
			// de unirse a la sesión: los reenviamos ahora que respondió.
			candMu.Lock()
			for _, cand := range localCandidates {
				if err := ws.SendICECandidate(cand); err != nil {
					v.log.Debug("no se pudo reenviar candidato ICE", "error", err)
				}
			}
			candMu.Unlock()
		case "ICE_CANDIDATE":
			var cand webrtc.ICECandidateInit
			if err := kvs.DecodePayload(msg, &cand); err != nil {
				continue
			}
			if pc.RemoteDescription() == nil {
				pending = append(pending, cand)
				v.log.Debug("ICE remoto en cola", "mid", cand.SDPMid, "mline", cand.SDPMLineIndex)
			} else if err := pc.AddICECandidate(cand); err != nil {
				v.log.Debug("ICE candidato rechazado", "error", err)
			} else {
				v.log.Debug("ICE remoto agregado", "mid", cand.SDPMid, "mline", cand.SDPMLineIndex)
			}
		case "STATUS_RESPONSE":
			v.log.Debug("status de signaling", "raw", string(msg.StatusResponse))
		default:
			v.log.Debug("mensaje de signaling ignorado", "type", msg.MessageType)
		}
	}
}

func (v *Viewer) readTrack(track *webrtc.TrackRemote) {
	depack := &codecs.H264Packet{}
	var au [][]byte

	for {
		pkt, _, err := track.ReadRTP()
		if err != nil {
			return
		}
		annexB, err := depack.Unmarshal(pkt.Payload)
		if err != nil || len(annexB) == 0 {
			continue
		}
		for _, nalu := range splitAnnexB(annexB) {
			au = append(au, append([]byte(nil), nalu...))
		}
		if pkt.Marker {
			if err := v.writer.WriteAU(au, pkt.Timestamp); err != nil {
				v.log.Warn("no se pudo publicar el access unit", "error", err)
			}
			au = au[:0]
		}
	}
}

// splitAnnexB separa un buffer Annex-B en NALUs sin start codes.
func splitAnnexB(b []byte) [][]byte {
	var out [][]byte
	for len(b) > 0 {
		i := bytes.Index(b, []byte{0, 0, 1})
		if i < 0 {
			if len(b) > 0 {
				out = append(out, b)
			}
			break
		}
		b = b[i+3:]
		j := bytes.Index(b, []byte{0, 0, 1})
		if j < 0 {
			if len(b) > 0 {
				out = append(out, b)
			}
			break
		}
		nalu := b[:j]
		// start code de 4 bytes: el cero extra queda al final del NALU previo
		if len(nalu) > 0 && nalu[len(nalu)-1] == 0 {
			nalu = nalu[:len(nalu)-1]
		}
		if len(nalu) > 0 {
			out = append(out, nalu)
		}
		b = b[j+3:]
	}
	return out
}

// iceSettingEngine da más margen a ICE: el master de la cámara puede tardar
// en responder y las checks via TURN son lentas.
func iceSettingEngine() webrtc.SettingEngine {
	se := webrtc.SettingEngine{}
	se.SetICETimeouts(10*time.Second, 60*time.Second, 2*time.Second)
	if os.Getenv("SMARTHOME_PION_DEBUG") != "" {
		lf := logging.NewDefaultLoggerFactory()
		lf.DefaultLogLevel = logging.LogLevelDebug
		se.LoggerFactory = lf
	}
	return se
}

func buildICEServers(ice smarthome.ICEURI, tlsOnly bool) []webrtc.ICEServer {
	var servers []webrtc.ICEServer
	if ice.STUNURI != "" {
		servers = append(servers, webrtc.ICEServer{URLs: []string{ice.STUNURI}})
	}
	for _, turn := range ice.TURNURIList {
		urls := []string(turn.URIs)
		if tlsOnly {
			var filtered []string
			for _, u := range urls {
				if strings.HasPrefix(u, "turns:") {
					filtered = append(filtered, u)
				}
			}
			urls = filtered
		}
		if len(urls) == 0 {
			continue
		}
		servers = append(servers, webrtc.ICEServer{
			URLs:       urls,
			Username:   turn.Username,
			Credential: turn.Password,
		})
	}
	return servers
}

// sdpSummary resume un SDP para logs: m-lines, codecs, candidatos y opciones ICE.
func sdpSummary(sdp string) string {
	var out []string
	for _, line := range strings.Split(sdp, "\r\n") {
		switch {
		case strings.HasPrefix(line, "m="),
			strings.HasPrefix(line, "a=rtpmap"),
			strings.HasPrefix(line, "a=fmtp"),
			strings.HasPrefix(line, "a=ice-options"),
			strings.HasPrefix(line, "a=setup"),
			strings.HasPrefix(line, "a=group"):
			out = append(out, line)
		case strings.HasPrefix(line, "a=candidate:"):
			f := strings.Fields(line)
			get := func(i int) string {
				if i < len(f) {
					return f[i]
				}
				return "?"
			}
			typ := "?"
			for i, x := range f {
				if x == "typ" && i+1 < len(f) {
					typ = f[i+1]
				}
			}
			ip := get(4)
			fam, masked := "?", ip
			switch {
			case strings.Contains(ip, ":"):
				fam = "v6"
			case strings.Count(ip, ".") == 3:
				fam = "v4"
				parts := strings.Split(ip, ".")
				masked = parts[0] + "." + parts[1] + ".x.x"
			}
			out = append(out, fmt.Sprintf("cand:%s/%s/%s prio=%s %s %s:%s", typ, get(2), get(1), get(3), fam, masked, get(5)))
		case strings.HasPrefix(line, "a=ice-ufrag"):
			out = append(out, fmt.Sprintf("ufrag(len=%d)", len(strings.TrimPrefix(line, "a=ice-ufrag:"))))
		case strings.HasPrefix(line, "a=ice-pwd"):
			out = append(out, "pwd(presente)")
		}
	}
	return strings.Join(out, " | ")
}

// dumpICEStats loguea el estado de los pares ICE cuando la conexión falla.
func (v *Viewer) dumpICEStats(pc *webrtc.PeerConnection) {
	report := pc.GetStats()
	pairs := 0
	for id, stat := range report {
		switch s := stat.(type) {
		case webrtc.ICECandidatePairStats:
			pairs++
			v.log.Debug("ice par", "id", id, "state", s.State, "nominated", s.Nominated,
				"local", s.LocalCandidateID, "remote", s.RemoteCandidateID)
		case webrtc.ICECandidateStats:
			v.log.Debug("ice candidato", "id", id, "type", s.CandidateType, "proto", s.Protocol, "url", s.URL)
		}
	}
	v.log.Debug("ice pares totales", "count", pairs)
}

// decodeURI replica el decodeURI de JavaScript: decodifica %XX salvo
// caracteres reservados, que mantiene escapados.
func decodeURI(s string) string {
	const reserved = ";/?:@&=+$,#"
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if value, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				ch := byte(value)
				if strings.ContainsRune(reserved, rune(ch)) {
					b.WriteString(s[i : i+3])
				} else {
					b.WriteByte(ch)
				}
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
