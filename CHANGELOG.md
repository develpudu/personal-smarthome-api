# Changelog

Todos los cambios notables de este proyecto se documentan acá.
El formato sigue [Keep a Changelog](https://keepachangelog.com/es-ES/1.1.0/)
y el versionado [SemVer](https://semver.org/lang/es/).

## [0.3.1] - 2026-12-17

### Corregido

- Si `SMARTHOME_SESSION_COOKIE` no devolvía token, la API fallaba en vez de
  usar `SMARTHOME_TOKEN`. Ahora las fuentes se prueban en cadena
  (memoria → cookie de sesión → token manual).
- `SMARTHOME_SESSION_COOKIE` acepta el valor solo o un Cookie header completo
  (útil cuando NextAuth divide la cookie en `.0`, `.1`, ...).
- Mensaje más claro cuando la cookie de sesión está vencida o incompleta.

### Documentación

- Demo grabada con asciinema y captura de las cámaras servidas por RTSP.

## [0.3.0] - 2026-12-17

### Agregado

- Autorenovación del token (fase 6): `SessionCookieSource` consulta
  `/api/auth/session` con la cookie de sesión y renueva solo cuando el BFF
  rechaza el token (renovación reactiva, sin descartar por `exp`).
- `POST /auth/token` para inyectar un token en caliente, con bookmarklet
  documentado.
- Reintento único de la request cuando el BFF responde 401, tras renovar.
- Binarios para macOS, Linux y Windows (amd64/arm64) publicados en cada release.

### Cambiado

- La versión se inyecta en el build (`-X main.version`) en lugar de estar fija.

## [0.2.0] - 2026-12-15

Primera release pública.

### Agregado

- CLI `personal-smarthome-api` con comandos `devices`, `scan`, `stream` y `version`.
- Cliente del BFF de Personal Smarthome (`device-list`, `get-device-webrtc`).
- Signaling JSON de Kinesis Video Streams WebRTC sobre WebSocket
  (`SDP_OFFER`/`SDP_ANSWER`/`ICE_CANDIDATE`).
- Viewer WebRTC (pion) con reconexión automática y extracción de H264.
- Servidor RTSP (gortsplib) multi-cámara y multi-cliente, con un path por MAC.
- Snapshot JPEG vía ffmpeg con caché y endpoint `/healthz`.
- Fallback de ICE a TURN sobre TLS/TCP (`SMARTHOME_ICE_MODE=auto|all|tls`).
- Descubrimiento de puertos locales por cámara con `scan`.
- Configuración de Homebridge (`homebridge-camera-ffmpeg`) documentada.
- `Dockerfile`, `docker-compose.yml` e imagen publicada en GHCR.

### Cambiado

- RTSP solo sobre TCP (interleaved); se descartó UDP por pérdida de paquetes.
- Los paths RTSP aceptan la MAC en mayúsculas o minúsculas.

### Limitaciones conocidas

- Token manual: la autorenovación es la fase 6 (plan en
  `docs/plan-autorenovacion-token.md`).
- La sesión WebRTC contra la nube puede tardar en establecerse o fallar en
  algún intento; el servicio reintenta solo.
- Solo video H264; el audio no se reenvía.
- Sin autenticación en el RTSP local (pensado para LAN).

[0.3.1]: https://github.com/develpudu/personal-smarthome-api/releases/tag/v0.3.1
[0.3.0]: https://github.com/develpudu/personal-smarthome-api/releases/tag/v0.3.0
[0.2.0]: https://github.com/develpudu/personal-smarthome-api/releases/tag/v0.2.0
