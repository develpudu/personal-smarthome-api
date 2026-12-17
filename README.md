# personal-smarthome-api

API en Go que conecta con Personal Smarthome (WebRTC/KVS) y expone las cámaras
como streams RTSP locales, con snapshot JPEG y health check, para Homebridge u
cualquier otro consumidor (VLC, NVR, Frigate, Scrypted, Home Assistant, etc.).

![demo](docs/demo.gif)

_Grabado con asciinema: `asciinema play docs/demo.cast`._

![Las 4 cámaras por RTSP en un visor RTSP](docs/screenshot-cameras.png)

_Las 4 cámaras servidas por RTSP, vistas desde un cliente RTSP._

Estado: fases 1–6 implementadas (autorenovación opcional con cookie de sesión).

## Estructura

```
.
├── Dockerfile / docker-compose.yml   # despliegue del proyecto
├── docs/                            # planes y notas
├── api/                             # módulo Go (código, go.mod, .env)
└── LICENSE
```

## Requisitos

- Go 1.27+ (standalone) o Docker
- ffmpeg (snapshots)

En cada release hay binarios para macOS, Linux y Windows (amd64/arm64), además
de la imagen Docker `ghcr.io/develpudu/personal-smarthome-api`.

## Token

El BFF de Smarthome requiere el header `H-AccessToken`. Se obtiene de la sesión
web logueada, en DevTools (F12) de `web.smarthome.personal.com.ar`:

```js
const t = (await (await fetch('/api/auth/session')).json()).token
copy(t)
```

Guardalo en `api/.env` (nunca lo commitees):

```bash
cp api/.env.sample api/.env
chmod 600 api/.env
```

```
SMARTHOME_TOKEN=eyJ...
SMARTHOME_DEVICE_UID=web_...
```

Dura ~1 hora; podés renovarlo a mano desde la web o configurar la
autorenovación (ver abajo).

`SMARTHOME_DEVICE_UID` es la cookie `deviceUID` de la web (DevTools →
Application → Cookies, empieza con `web_`). Sin ese valor `get-device-webrtc`
responde `PhoneInfoNotExist`.

### Autorenovación (opcional)

Si configurás la cookie de sesión de NextAuth (httpOnly), la API consulta
`/api/auth/session` y renueva el token sola cuando el BFF lo rechaza. No se
descarta el token por su `exp`: se usa hasta que deja de servir.

```
SMARTHOME_SESSION_COOKIE=...   # cookie __Secure-next-auth.session-token
# SMARTHOME_WEB_URL=https://web.smarthome.personal.com.ar
```

También podés inyectar un token en caliente, sin reiniciar el servicio. Desde
la consola de la web o como bookmarklet:

```js
javascript:(async()=>{const t=(await(await fetch('/api/auth/session')).json()).token;
fetch('http://127.0.0.1:8080/auth/token',{method:'POST',
headers:{'Content-Type':'application/json'},body:JSON.stringify({token:t})})})()
```

`POST /auth/token` solo acepta conexiones de loopback o LAN; si definís
`SMARTHOME_LOCAL_API_KEY`, exige `Authorization: Bearer <clave>`.

## Uso

Los comandos Go se corren desde `api/`:

```bash
cd api

# dispositivos de la cuenta (MAC, IP local, estado)
go run ./cmd/personal-smarthome-api devices

# probar puertos locales de cada cámara (554, 8554, 80, 8000)
go run ./cmd/personal-smarthome-api scan

# transmitir todas las cámaras
go run ./cmd/personal-smarthome-api stream

# o una sola cámara
go run ./cmd/personal-smarthome-api stream --mac 185073072E96
```

Al iniciar imprime las URLs, por ejemplo:

```
rtsp://127.0.0.1:8554/cam/185073072e96
http://127.0.0.1:8080/snapshot/185073072e96.jpg
http://127.0.0.1:8080/healthz
```

Puertos por defecto: RTSP `:8554` (TCP interleaved) y HTTP `:8080`.
Se pueden cambiar con `--rtsp` y `--http`. Otros flags:
`--ffmpeg` (binario) y `--snapshot-ttl` (caché del JPEG, 1s por defecto).

Si la red bloquea UDP hacia los servidores TURN, el cliente reintenta forzando
TURN sobre TLS/TCP (lo mismo que hace Chrome). Se controla con
`SMARTHOME_ICE_MODE`:

- `auto` (default): primer intento con todos los transportes, siguientes solo TLS/TCP.
- `all`: siempre todos los transportes.
- `tls`: siempre TURN sobre TLS/TCP.

### Verificar el stream

```bash
ffprobe -rtsp_transport tcp rtsp://127.0.0.1:8554/cam/185073072e96
ffplay  -rtsp_transport tcp rtsp://127.0.0.1:8554/cam/185073072e96   # o VLC
curl -o snap.jpg http://127.0.0.1:8080/snapshot/185073072e96.jpg
```

Validado con la cámara Patio: H264 1920x1080 @ 20 fps por RTSP y snapshot JPEG
1920x1080.

## Homebridge

Con `homebridge-camera-ffmpeg`:

```json
{
  "platform": "Camera-ffmpeg",
  "cameras": [
    {
      "name": "Patio",
      "videoConfig": {
        "source": "-rtsp_transport tcp -i rtsp://192.168.1.10:8554/cam/185073072e96",
        "stillImageSource": "-i http://192.168.1.10:8080/snapshot/185073072e96.jpg",
        "maxStreams": 2,
        "maxWidth": 1920,
        "maxHeight": 1080,
        "maxFPS": 15,
        "vcodec": "copy",
        "audio": false
      }
    }
  ]
}
```

Reemplazá `192.168.1.10` por la IP del equipo donde corre esta API.

## Docker

Desde la raíz del repo:

```bash
docker compose up -d --build
```

O con la imagen publicada:

```bash
docker run -d --name personal-smarthome-api \
  --env-file api/.env \
  -p 8554:8554 -p 8080:8080 \
  ghcr.io/develpudu/personal-smarthome-api:0.3.1
```

El compose usa `api/.env` para el token y publica 8554/tcp (RTSP) y 8080/tcp
(snapshot/health).

## Desarrollo

```bash
cd api
go build ./...            # compilar
go vet ./...              # análisis estático
go build -o bin/personal-smarthome-api ./cmd/personal-smarthome-api
```

`.env` se busca en el directorio de trabajo, así que los comandos se corren
desde `api/` (o se exportan las variables).

## Arquitectura

```
[Personal Smarthome BFF + KVS signaling] --WebRTC/SRTP--> [personal-smarthome-api]
                                                             ├── RTSP :8554/cam/<mac>
                                                             └── HTTP :8080 snapshot + health
```

- `internal/smarthome`: cliente del BFF (device-list, get-device-webrtc).
- `internal/kvs`: signaling JSON sobre WebSocket (SDP_OFFER/ANSWER, ICE).
- `internal/viewer`: PeerConnection pion, extrae H264 y arma access units.
- `internal/rtsp`: servidor RTSP (gortsplib) y track H264.
- `internal/snapshot`: JPEG vía ffmpeg con caché.
- `internal/scan`: prueba de puertos TCP en la IP local de cada cámara.
- `internal/stream`: orquesta cámaras, HTTP y health.

## Troubleshooting

- `PhoneInfoNotExist`: falta `SMARTHOME_DEVICE_UID` o no es la cookie `deviceUID` de la web (`web_...`).
- `token inválido o vencido`: regenerar `SMARTHOME_TOKEN` desde la web.
- ffprobe devuelve 404: el path usa la MAC en minúsculas (`/cam/185073072e96`).
- Una cámara no conecta (`/healthz` sin `connected`): el servicio reintenta solo.
  Verificá que la cámara se vea en la web de Smarthome; la sesión ICE contra el
  master puede fallar por límites del cloud o del número de espectadores.

## Limitaciones actuales

- Solo video H264 (el audio Opus no se reenvía; HomeKit necesita AAC).
- Si la cámara entregara H265 habría que transcodificar (hoy se rechaza).
- La sesión WebRTC contra el cloud puede tardar en establecerse o fallar en
  algún intento; el servicio reintenta solo con backoff. No hay candidatos ICE
  del lado del master vía signaling: la conexión depende de los candidatos del
  SDP y de los relays TURN.
- Token manual con vencimiento ~1 h; con `SMARTHOME_SESSION_COOKIE` se renueva
  solo mientras la cookie siga vigente.
- RTSP solo sobre TCP (interleaved); UDP se descartó por pérdida de paquetes con buffers chicos.
- Sin autenticación en el RTSP local (pensado para LAN).
- Las cámaras no exponen RTSP/ONVIF local (probado con `scan`); el video sale
  por WebRTC desde la nube.

## Licencia

MIT. Ver [LICENSE](LICENSE).
