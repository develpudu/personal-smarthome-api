# Plan: autorenovación del token (fase 6)

Estado: **implementado en v0.3.0** (opciones A + D). Las opciones B (SSO directo)
y C (refresh token del IdP) quedan fuera de alcance hasta que haga falta.

## Decisiones ya tomadas

- Bookmarklet para el bridge manual (opción D).
- Endpoint `POST /auth/token` en la API local.
- Enfoque automático A: cookie de sesión NextAuth → `GET /api/auth/session`.
- **Renovación reactiva**: el token se renueva solo cuando el BFF lo rechaza,
  no por horario.

## Por qué reactiva

El `exp` del JWT no es confiable: a veces marca 40 minutos restantes cuando el
token ya no sirve, y a veces sigue funcionando pasado su vencimiento. Por eso:

1. Se usa el token actual siempre, incluso si `exp` ya pasó.
2. Solo ante un rechazo de autenticación (HTTP 401 o `code` de unauthorized)
   se invalida y se intenta renovar.
3. Si la renovación falla, el estado pasa a `auth_expired` (visible en
   `/healthz`) y se reintenta con backoff.
4. `exp` se usa únicamente como dato informativo en logs y `/healthz`, nunca
   para descartar un token.

## Contexto técnico

- `H-AccessToken` es un id_token JWT de ForgeRock
  (`idpsesion.personal.com.ar`), ~1 h de vida nominal.
- `GET https://web.smarthome.personal.com.ar/api/auth/session` devuelve
  `{ token, expires, tokenExpiresAt }` y NextAuth refresca por debajo.
- Cookies: `iPlanetDirectoryPro` (SSO, legible desde JS), sesión NextAuth
  (**httpOnly**), `deviceUID`.

## Diseño

```go
// internal/auth
type Source interface {
    Token(ctx context.Context) (string, error)
    Invalidate()
    Describe() string
}
```

- `StaticSource`: `SMARTHOME_TOKEN` (comportamiento actual).
- `SessionCookieSource`: `GET {SMARTHOME_WEB_URL}/api/auth/session` con
  `Cookie: <SMARTHOME_SESSION_COOKIE>`; cachea el token y lo refresca solo
  cuando se lo invalida.
- `RotatingSource`: envuelve al source; ante un 401 invalida y reintenta la
  request una sola vez.
- `MemorySource`: permite inyectar un token en caliente vía
  `POST /auth/token`.
- `smarthome.Client` deja de guardar el token fijo: pide el token al source en
  cada request.

### Configuración

```
SMARTHOME_TOKEN=            # opcional (modo manual)
SMARTHOME_SESSION_COOKIE=    # cookie httpOnly de NextAuth (opción A)
SMARTHOME_WEB_URL=https://web.smarthome.personal.com.ar
SMARTHOME_LOCAL_API_KEY=     # opcional, para POST /auth/token
```

Precedencia: si hay token manual se usa; si no, cookie de sesión; el token
inyectado en memoria tiene prioridad hasta su próximo rechazo.

### POST /auth/token

- Escucha solo en loopback (`127.0.0.1`) y acepta únicamente conexiones
  locales; con `SMARTHOME_LOCAL_API_KEY` exige `Authorization: Bearer`.
- Body: `{ "token": "eyJ..." }`.
- Respuesta: `{ "ok": true, "expiresAt": ... }` sin devolver el token.
- CORS: permitir el origen `https://web.smarthome.personal.com.ar` (el
  bookmarklet corre allí y hace fetch a localhost). Si se evita el preflight
  con `mode: "no-cors"` y `Content-Type: text/plain`, no hace falta CORS, pero
  no se puede leer la respuesta.

### Bookmarklet (opción D)

En la consola de la web, o como bookmarklet:

```js
javascript:(async()=>{const t=(await(await fetch('/api/auth/session')).json()).token;
fetch('http://127.0.0.1:8080/auth/token',{method:'POST',
headers:{'Content-Type':'application/json'},
body:JSON.stringify({token:t})})})()
```

## Milestones

1. **Refactor sin cambio de comportamiento**
   - `auth.Source` + `StaticSource` + retry en 401.
   - Criterio: `devices` y `stream` funcionan igual con `SMARTHOME_TOKEN`.
2. **SessionCookieSource**
   - Cache, invalidación, errores claros.
   - Tests con `httptest` simulando NextAuth.
   - Criterio: con la cookie real, `devices` sigue funcionando después de
     que la web renueve el token, sin reiniciar el proceso.
3. **POST /auth/token + bookmarklet**
   - Endpoint loopback, `MemorySource`, CORS o `no-cors`, README.
   - Criterio: se inyecta un token nuevo sin reiniciar y el próximo request lo usa.
4. **Health y docs**
   - `/healthz` con `auth: { source, expiresAt, state }` (sin secretos).
   - Actualizar README, `.env.sample`, Docker (passthrough de env).

## Tests

- Unitarios: cache/invalidación del source, retry único en 401, parsing de
  `/api/auth/session`, validación del body de `/auth/token`.
- Integración: token vencido a mano → 401 del BFF → renovación desde cookie →
  request exitoso.
- Manual: dejar el servicio una hora y ver que sigue transmitiendo.

## Riesgos y mitigaciones

- **Rotación de cookie / refresh token**: fallback bookmarklet + `auth_expired`
  visible en `/healthz`.
- **2FA al vencer el SSO**: inevitablemente interactivo; el servicio avisa y
  sigue con el último token hasta que deje de servir.
- **API privada y sin contrato**: todo el acceso queda aislado en
  `internal/auth` y `internal/smarthome`.
- **Seguridad**: cookies y tokens nunca en logs; `.env` con 600 e ignorado por
  git; `/auth/token` solo loopback.

## Fuera de alcance

- Login completo con OTP/2FA.
- Flujo OAuth2 SSO directo contra ForgeRock (opción B) y refresh token
  (opción C): se evalúan solo si A + D se vuelve inestable.
