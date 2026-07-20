# TelegramFUSE

Sistema de archivos FUSE completo que monta un canal de Telegram como directorio local, con integración directa a Jellyfin para streaming de medios.

## 🎯 ¿Qué es TelegramFUSE?

TelegramFUSE es un sistema de archivos FUSE (Filesystem in Userspace) escrito en Go que transforma un canal de Telegram en un directorio local de Linux. Permite ver, leer y subir archivos a Telegram como si fueran archivos locales, con integración nativa a Jellyfin para streaming de video y audio.

### Características Principales

- 📂 **FUSE Filesystem**: Monta un canal de Telegram como directorio local
- 🎬 **Streaming**: Descarga archivos bajo demanda con caché local para reproducción instantánea
- 📤 **Upload**: Sube archivos al canal copiándolos al directorio montado
- 🔐 **Autenticación**: Login con OTP + 2FA de Telegram
- 💾 **Sesión persistente**: No necesitas loguearte cada vez
- 🔄 **Sync automático**: Detecta nuevos archivos del canal al iniciar
- 🎯 **Selección interactiva de canal**: Con memoria del último canal usado
- 🚀 **Uploads concurrentes**: 8 threads simultáneos para máxima velocidad
- 📊 **Detección de tipo de media**: Video, foto, audio, documento
- 🐳 **Integración Docker**: Jellyfin con mount propagation shared

## 📋 Tabla de Contenidos

- [Arquitectura](#-arquitectura)
- [Tecnologías Utilizadas](#-tecnologías-utilizadas)
- [Requisitos](#-requisitos)
- [Inicio Rápido](#-inicio-rápido)
- [Estructura del Proyecto](#-estructura-del-proyecto)
- [Componentes del Código](#-componentes-del-código)
- [Flujo de Autenticación](#-flujo-de-autenticación)
- [Flujo de Descarga](#-flujo-de-descarga)
- [Flujo de Upload](#-flujo-de-upload)
- [Integración con Jellyfin](#-integración-con-jellyfin)
- [Gestión de Servicios](#-gestión-de-servicios)
- [Base de Datos SQLite](#-base-de-datos-sqlite)
- [Sistema de Caché](#-sistema-de-caché)
- [Manejo de Errores](#-manejo-de-errores)
- [Solución de Problemas](#-solución-de-problemas)
- [Seguridad](#-seguridad)
- [API de Telegram Utilizada](#-api-de-telegram-utilizada)
- [Licencia](#-licencia)

## 🏗️ Arquitectura

```
┌─────────────────────────────────────────────────────────────────────┐
│                              Usuario                                │
│                        (VLC / Jellyfin / CLI)                       │
└────────────────────────────┬────────────────────────────────────────┘
                             │ read/write syscalls
                             ▼
┌─────────────────────────────────────────────────────────────────────┐
│                        TelegramFUSE (FUSE)                          │
│                                                                     │
│  ┌──────────────┐  ┌──────────────┐  ┌──────────────────────────┐  │
│  │  RootNode    │  │  FileNode    │  │     FileHandle           │  │
│  │  (Directorio)│  │  (Archivo)   │  │  (Lectura/Escritura)     │  │
│  │              │  │              │  │                          │  │
│  │ • Readdir    │  │ • Getattr    │  │ • Read (desde caché)     │  │
│  │ • Lookup     │  │ • Open       │  │ • Write (a buffer)       │  │
│  │ • Mkdir      │  │              │  │ • Release (upload)       │  │
│  │ • Create     │  │              │  │                          │  │
│  │ • Unlink     │  │              │  │                          │  │
│  └──────┬───────┘  └──────┬───────┘  └──────────┬───────────────┘  │
│         │                 │                      │                  │
│         └─────────────────┴──────────────────────┘                  │
│                             │                                       │
│                    ┌────────▼────────┐                              │
│                    │   SQLite DB     │                              │
│                    │  (Metadatos)    │                              │
│                    │                 │                              │
│                    │ • inodes        │                              │
│                    │ • chunks        │                              │
│                    │ • file_refs     │                              │
│                    └────────┬────────┘                              │
│                             │                                       │
└─────────────────────────────┼───────────────────────────────────────┘
                              │ MTProto API (gotd/td)
                              ▼
┌─────────────────────────────────────────────────────────────────────┐
│                         Telegram Servers                            │
│                                                                     │
│  ┌──────────────┐  ┌──────────────┐  ┌──────────────────────────┐  │
│  │   Channel    │  │  Messages    │  │   Files (CDN)            │  │
│  │   (Peer)     │  │  (History)   │  │   (Chunks 512KB)         │  │
│  │              │  │              │  │                          │  │
│  │ • Resolve    │  │ • GetHistory │  │ • UploadGetFile          │  │
│  │ • GetMsgs    │  │ • GetMsg     │  │ • SaveBigFilePart        │  │
│  └──────────────┘  └──────────────┘  └──────────────────────────┘  │
└─────────────────────────────────────────────────────────────────────┘
```

## 🛠️ Tecnologías Utilizadas

### Lenguaje y Core

| Tecnología | Versión | Función |
|---|---|---|
| **Go (Golang)** | 1.25+ | Lenguaje principal. Concurrente, compilado, eficiente en I/O |
| **FUSE** | 3.x | Filesystem in Userspace. Monta filesystem sin modificar kernel |
| **SQLite** | 3.x | Base de datos embebida para metadatos del filesystem |

### Librerías de Go

| Paquete | Función | Documentación |
|---|---|---|
| **[gotd/td](https://github.com/gotd/td)** | Cliente MTProto de Telegram. Autenticación, uploads, downloads | [pkg.go.dev](https://pkg.go.dev/github.com/gotd/td) |
| **[hanwen/go-fuse](https://github.com/hanwen/go-fuse)** | Bindings FUSE para Go. Implementa operaciones del filesystem | [pkg.go.dev](https://pkg.go.dev/github.com/hanwen/go-fuse/v2) |
| **[mattn/go-sqlite3](https://github.com/mattn/go-sqlite3)** | Driver SQLite para Go. Almacena metadatos | [pkg.go.dev](https://pkg.go.dev/github.com/mattn/go-sqlite3) |
| **[golang.org/x/term](https://pkg.go.dev/golang.org/x/term)** | Detección de terminal interactiva | [pkg.go.dev](https://pkg.go.dev/golang.org/x/term) |

### API de Telegram

| Componente | Descripción |
|---|---|
| **MTProto 2.0** | Protocolo propietario de Telegram con cifrado de capa |
| **Upload API** | Sube archivos en partes de 512KB. Soporta archivos >2GB |
| **Download API** | Descarga archivos con soporte CDN y descargas parciales |
| **File Reference** | Token temporal para acceder archivos. Expira y requiere refresco |
| **ChannelsGetMessages** | Obtiene mensajes de un canal por ID y access hash |
| **MessagesGetHistory** | Obtiene historial de mensajes con paginación |

### Infraestructura

| Componente | Función |
|---|---|
| **Docker** | Contenedor para Jellyfin con mount propagation shared |
| **Jellyfin** | Servidor de medios open-source. Scrapea metadata de TMDB/TheTVDB |
| **Mount Propagation Shared** | Permite que mounts FUSE sean visibles dentro de contenedores Docker |
| **--privileged** | Flag de Docker para acceso completo a mounts del host |

## 📦 Requisitos

### Software

```bash
# Go 1.25+
sudo apt update
sudo apt install golang-go

# FUSE 3.x
sudo apt install fuse3 libfuse3-dev

# SQLite
sudo apt install libsqlite3-dev

# Docker
curl -fsSL https://get.docker.com | sh
sudo usermod -aG docker $USER
```

### Configuración

```bash
# Agregar user_allow_other a /etc/fuse.conf
echo "user_allow_other" | sudo tee -a /etc/fuse.conf
```

## 🚀 Inicio Rápido

### Opción 1: Setup Completo (Recomendado)

```bash
cd telegramfuse
./setup-jellyfin.sh
```

Script interactivo que:
1. Verifica requisitos (Go, Docker, FUSE)
2. Compila el binario si es necesario
3. Limpia servicios existentes
4. Inicia TelegramFUSE
5. Configura mount propagation shared
6. Inicia Jellyfin con acceso al FUSE

### Opción 2: Solo TelegramFUSE

```bash
cd telegramfuse
./run.sh
```

### Opción 3: Gestión de Servicios

```bash
./manage.sh
```

Panel interactivo con opciones para iniciar, reiniciar, detener servicios individualmente.

## 📁 Estructura del Proyecto

```
telegramfuse/
├── main.go                    # Código principal (~1450 líneas)
│   ├── Autenticación          # termAuth, login OTP + 2FA
│   ├── Base de Datos          # FileDB, SQLite schema
│   ├── FUSE Nodes             # RootNode, FileNode, FileHandle
│   ├── Download/Upload        # downloadFile, uploadFile
│   ├── Channel Sync           # syncChannelFiles, resolveChannelID
│   └── Main                   # Setup, signal handling, mount
│
├── go.mod / go.sum            # Dependencias de Go
├── run.sh                     # Inicia solo TelegramFUSE con logs
├── setup-jellyfin.sh          # Wizard interactivo completo
├── manage.sh                  # Panel de gestión de servicios
├── README.md                  # Esta documentación
│
├── telegram_session.dat       # Sesión de Telegram (NO COMPARTIR)
├── .telegramfs_config.json    # Canal seleccionado automáticamente
├── telegramfs.db              # Base de datos SQLite de metadatos
├── .telegramfs_cache/         # Archivos descargados en caché
└── telegramfs/                # Punto de montaje FUSE
```

## 🔧 Componentes del Código

### 1. Autenticación (`termAuth`)

Implementa la interfaz `auth.Flow` de gotd/td:

```go
type termAuth struct {
    mu    sync.Mutex
    codes chan string
}

// Métodos requeridos:
func (a *termAuth) Phone(ctx context.Context) (string, error)     // Retorna número
func (a *termAuth) Code(ctx context.Context, sentCode *tg.AuthSentCode) (string, error)  // Pide OTP
func (a *termAuth) Password(ctx context.Context) (string, error)  // Pide 2FA
func (a *termAuth) SignUp(ctx context.Context) (auth.UserInfo, error)  // No soportado
func (a *termAuth) AcceptTermsOfService(ctx context.Context, tos tg.HelpTermsOfService) error
```

**Flujo:**
1. `Phone()` → Retorna el número configurado
2. `Code()` → Espera input del usuario con código OTP
3. `Password()` → Espera input con contraseña 2FA
4. Sesión se guarda en `telegram_session.dat`

### 2. Base de Datos (`FileDB`)

Schema SQLite:

```sql
CREATE TABLE inodes (
    inode INTEGER PRIMARY KEY,          -- ID único del archivo
    parent INTEGER NOT NULL,            -- Inode del directorio padre
    mode INTEGER NOT NULL,              -- Permisos (S_IFREG|0644 o S_IFDIR|0755)
    size INTEGER DEFAULT 0,             -- Tamaño en bytes
    mtime INTEGER,                      -- Última modificación (nanoseconds)
    atime INTEGER,                      -- Último acceso
    ctime INTEGER,                      -- Creación
    name TEXT DEFAULT '',               -- Nombre del archivo
    telegram_message_id INTEGER,        -- ID del mensaje en Telegram
    telegram_file_ref TEXT,             -- Referencia temporal del archivo
    channel_id INTEGER DEFAULT 0        -- ID del canal de origen
);

CREATE TABLE chunks (
    inode INTEGER NOT NULL,             -- Inode del archivo
    chunk_index INTEGER NOT NULL,       -- Índice del chunk
    message_id INTEGER NOT NULL,        -- ID del mensaje
    file_ref TEXT,                      -- Referencia del archivo
    PRIMARY KEY (inode, chunk_index)
);
```

**Métodos principales:**
- `CreateInode()` / `CreateInodeForChannel()` - Crea nuevo inode
- `GetInode()` / `GetChild()` / `GetChildren()` - Consulta inodes
- `SetTelegramFile()` / `GetTelegramFile()` - Guarda/obtiene referencia a Telegram
- `UpdateSize()` - Actualiza tamaño del archivo
- `ClearChannel()` - Limpia datos de un canal específico

### 3. Nodos FUSE

#### RootNode (Directorio)

Implementa operaciones de directorio:

| Método | Función |
|---|---|
| `Getattr()` | Retorna atributos del directorio (modo, tiempos) |
| `Lookup()` | Busca un hijo por nombre, retorna inode |
| `Readdir()` | Lista todos los hijos del directorio |
| `Mkdir()` | Crea subdirectorio |
| `Create()` | Crea archivo nuevo |
| `Unlink()` | Elimina archivo |
| `Statfs()` | Retorna estadísticas del filesystem |

#### FileNode (Archivo)

Implementa operaciones de archivo:

| Método | Función |
|---|---|
| `Getattr()` | Retorna atributos del archivo (tamaño, modo, tiempos) |
| `Open()` | Abre archivo. Si es >1MB, descarga a caché local |

#### FileHandle (Lectura/Escritura)

Implementa I/O de archivos:

| Método | Función |
|---|---|
| `Read()` | Lee datos. Si hay caché local, lee de él. Si no, descarga |
| `Write()` | Escribe datos a buffer en memoria |
| `Release()` | Cierra handle. Si hubo writes, sube a Telegram |

### 4. Sistema de Caché

**Ubicación:** `.telegramfs_cache/`

**Nomenclatura:** `{inode}_{messageID}`

**Flujo:**
1. **Open()** de archivo >1MB → Verifica si existe en caché
2. Si no existe → Descarga completo usando `gotd/td/downloader`
3. Guarda en `.telegramfs_cache/{inode}_{messageID}`
4. **Read()** posteriores → Lee directamente del archivo en caché
5. **Release()** → Cierra el file handle

**Ventajas:**
- Lecturas posteriores son instantáneas (disco local)
- No consume RAM (todo en disco)
- Persiste entre reinicios del FUSE

### 5. Download/Upload

#### Download (gotd/td/downloader)

```go
// Para archivos >1MB (descarga completa al abrir)
dl := downloader.NewDownloader()
_, err = dl.Download(api, loc).
    WithThreads(4).
    Parallel(ctx, fileWriter)

// Para archivos <1MB (descarga bajo demanda)
_, err = dl.Download(api, loc).
    WithThreads(2).
    Parallel(ctx, &bytesWriter{buf})
```

#### Upload (gotd/td/uploader)

```go
up := uploader.NewUploader(api).WithThreads(8).WithProgress(prog)
inputFile, err := up.FromBytes(ctx, filename, data)

// Detectar tipo de media
switch ext {
case ".mp4": msg = UploadedDocument(...).Video()
case ".jpg": msg = UploadedPhoto(inputFile)
default:     msg = UploadedDocument(...)
}

sender.Media(ctx, msg)
```

### 6. Channel Sync

**Función:** `syncChannelFiles()`

**Flujo:**
1. Limpia datos viejos del canal (`ClearChannel()`)
2. Obtiene historial completo con paginación (`MessagesGetHistory`)
3. Para cada mensaje con media:
   - Extrae documento/foto
   - Obtiene nombre de atributos o caption
   - Crea inode con `CreateInodeForChannel()`
   - Guarda referencia (`SetTelegramFile()`)
4. Log de archivos sincronizados

**Paginación:**
```go
offsetID := 0
for {
    req := MessagesGetHistoryRequest{
        Limit: 100,
        OffsetID: offsetID,
    }
    result := api.MessagesGetHistory(ctx, req)
    // Procesar mensajes
    offsetID = minID  // ID más pequeño obtenido
    if len(messages) < 100 { break }
}
```

### 7. File Reference Refresh

Las `file_reference` de Telegram expiran. El sistema las refresca automáticamente:

**Método:** `getFreshLocation()`

1. Intenta `ChannelsGetMessages` con el message ID
2. Si falla, intenta `MessagesGetHistory` con offset
3. Extrae nueva `file_reference` del documento
4. Actualiza DB con `SetTelegramFileForInode()`
5. Retorna nueva ubicación con access hash correcto

## 🎬 Integración con Jellyfin

### Configuración de Docker

```bash
docker run -d \
  --name jellyfin \
  --privileged \              # Necesario para ver mounts FUSE
  --network host \            # Red del host para acceso directo
  -v $(pwd)/telegramfs:/media \  # Mount FUSE como /media
  -v jellyfin-config:/config \   # Configuración persistente
  -v jellyfin-cache:/cache \     # Caché de transcodificación
  --device /dev/dri:/dev/dri \   # Aceleración hardware (opcional)
  jellyfin/jellyfin
```

### Por qué `--privileged`

Docker tiene su propio namespace de mounts. Sin `--privileged`, el contenedor no puede ver mounts FUSE del host. Alternativas como `mount --make-shared` no funcionan consistentemente con FUSE.

### Configuración en Jellyfin

1. Abrir **http://localhost:8096**
2. Completar wizard inicial
3. Agregar biblioteca:
   - **Tipo**: Películas
   - **Ruta**: `/media`
   - **Idioma de metadatos**: Español

### Naming para Metadata

Jellyfin reconoce archivos con estos patrones:

**Películas:**
- `Nombre (Año).ext` → `Warcraft (2016).mp4`
- Con ID: `Nombre (Año) [imdbid-tt1234567].ext`

**Series:**
- Necesita estructura de carpetas (no soportado actualmente en FUSE plano)
- Alternativa: Nombrar con `SXXEXX` → `StellBallRun S01E01.mp4`

## 🎛️ Gestión de Servicios

### `manage.sh` - Panel Interactivo

```
1) Start TelegramFUSE          ← Inicia FUSE si está detenido
2) Start Jellyfin              ← Inicia Jellyfin si está detenido
3) Start both services         ← Inicia ambos desde cero
4) Restart TelegramFUSE        ← Reinicia FUSE (stop + start)
5) Restart Jellyfin            ← Reinicia Jellyfin (stop + start)
6) Restart both services       ← Reinicia ambos
7) Check status                ← Estado de todo + archivos visibles
8) View FUSE logs              ← Logs en vivo de TelegramFUSE
9) View Jellyfin logs          ← Logs en vivo de Jellyfin
10) Stop all services          ← Detiene todo
11) Rescan Jellyfin library    ← Fuerza escaneo de biblioteca
0) Exit
```

### Comandos Útiles

```bash
# Ver logs de FUSE
tail -f /tmp/telegramfs.log

# Ver logs de Jellyfin
docker logs -f jellyfin

# Ver archivos en mount
ls -la ./telegramfs/

# Ver archivos visibles a Jellyfin
docker exec jellyfin ls -la /media/

# Forzar escaneo de biblioteca
curl -X POST "http://localhost:8096/Library/Refresh"
```

## 🗄️ Base de Datos SQLite

### Tablas

**inodes:**
- Almacena metadatos de cada archivo/directorio
- `telegram_message_id` y `telegram_file_ref` vinculan con Telegram
- `channel_id` permite múltiples canales (futuro)

**chunks:**
- Para archivos divididos en múltiples mensajes de Telegram
- Actualmente no usado (archivos van en un solo mensaje)

### Consultas Útiles

```sql
-- Ver todos los archivos
SELECT inode, name, size, telegram_message_id FROM inodes WHERE name != '';

-- Ver archivos de un canal específico
SELECT * FROM inodes WHERE channel_id = 3828090013;

-- Ver tamaño total sincronizado
SELECT SUM(size) / 1024 / 1024 / 1024 AS GB FROM inodes WHERE name != '';

-- Limpiar datos de un canal
DELETE FROM inodes WHERE channel_id = 123456;
```

## 📂 Sistema de Caché

### Estructura

```
.telegramfs_cache/
├── 2_5        ← inode 2, message ID 5 (EP1.mp4)
├── 3_4        ← inode 3, message ID 4 (Serie:StellBallRun.mp4)
└── 4_3        ← inode 4, message ID 3 (file_3)
```

### Comportamiento

| Acción | Comportamiento |
|---|---|
| **Open() archivo >1MB** | Descarga completo a caché si no existe |
| **Open() archivo <1MB** | No descarga, lee bajo demanda |
| **Read() desde caché** | Lee directamente del archivo local |
| **Read() sin caché** | Descarga con `gotd/td/downloader` |
| **Release()** | Cierra file handle, no borra caché |
| **Reinicio FUSE** | Caché persiste, no re-descarga |

### Limpieza

```bash
# Limpiar caché completo
rm -rf .telegramfs_cache/

# Ver tamaño de caché
du -sh .telegramfs_cache/
```

## ⚠️ Manejo de Errores

### FILE_REFERENCE_EXPIRED

**Causa:** Las referencias de archivos de Telegram expiran después de un tiempo.

**Solución:** El sistema refresca automáticamente:
1. Intenta `ChannelsGetMessages` para obtener referencia fresca
2. Si falla, intenta `MessagesGetHistory` con offset
3. Actualiza DB con nueva referencia
4. Reintenta descarga

### LIMIT_INVALID

**Causa:** Se intenta leer más allá del EOF del archivo.

**Solución:** Retorna datos parciales o EOF limpio sin reintentar.

### FLOOD_WAIT

**Causa:** Telegram limita la cantidad de solicitudes en un período.

**Solución:** Esperar 1-24 horas. No hay workaround automático.

### Transport endpoint is not connected

**Causa:** Mount FUSE corrupto o proceso muerto.

**Solución:**
```bash
pkill -9 -f telegramfuse
sudo umount -l ./telegramfs
rm -rf ./telegramfs && mkdir ./telegramfs
./run.sh
```

## 🔒 Seguridad

### Archivos Sensibles (NO COMPARTIR)

| Archivo | Contenido |
|---|---|
| `telegram_session.dat` | Sesión de Telegram (equivalente a contraseña) |
| `.telegramfs_config.json` | Channel ID y access hash |
| Credenciales en `main.go` | API ID, API Hash, teléfono |

### .gitignore

```gitignore
telegram_session.dat
.telegramfs_config.json
*.db
.telegramfs_cache/
telegramfs/
telegramfuse
```

### Recomendaciones

1. **Nunca subas `telegram_session.dat`** a repositorios públicos
2. **Elimina credenciales** antes de compartir código
3. **Usa variables de entorno** para credenciales en producción
4. **Revoca sesión** desde Telegram si se compromete

## 📡 API de Telegram Utilizada

### Métodos MTProto

| Método | Función | Parámetros Clave |
|---|---|---|
| `auth.SendCode` | Envía código OTP | phone_number, api_id, api_hash |
| `auth.SignIn` | Inicia sesión con código | phone_number, phone_code, phone_code_hash |
| `auth.CheckPassword` | Verifica 2FA | password (SRP) |
| `contacts.ResolveUsername` | Resuelve username a ID | username |
| `channels.GetMessages` | Obtiene mensajes específicos | channel, id[] |
| `messages.GetHistory` | Obtiene historial | peer, limit, offset_id |
| `upload.GetFile` | Descarga archivo | location, offset, limit |
| `upload.SaveBigFilePart` | Sube parte de archivo | file_id, file_part, parts_total, bytes |
| `messages.SendMedia` | Envía archivo como mensaje | peer, media, random_id |

### Estructuras Clave

**InputPeerChannel:**
```go
&tg.InputPeerChannel{
    ChannelID:  123456,
    AccessHash: -949626743910962913,
}
```

**InputDocumentFileLocation:**
```go
&tg.InputDocumentFileLocation{
    ID:            123456,
    AccessHash:    987654321,
    FileReference: []byte("..."),
}
```

**Document:**
```go
&tg.Document{
    ID:            123456,
    AccessHash:    987654321,
    FileReference: []byte("..."),
    Size:          1250931070,
    Attributes:    []tg.DocumentAttributeClass{...},
}
```

## 📝 Licencia

Este proyecto es para uso educativo y personal. Úsalo bajo tu propia responsabilidad.

**Advertencias:**
- Telegram no es almacenamiento en la nube
- Los archivos pueden ser eliminados en cualquier momento
- No uses para archivos críticos
- Telegram puede limitar tu acceso si excedes límites de tasa
- Respeta los Términos de Servicio de Telegram

## 🙏 Créditos

- **[gotd/td](https://github.com/gotd/td)** - Cliente MTProto de Telegram en Go
- **[hanwen/go-fuse](https://github.com/hanwen/go-fuse)** - Bindings FUSE para Go
- **[Jellyfin](https://jellyfin.org/)** - Servidor de medios open-source
- **[SQLite](https://sqlite.org/)** - Base de datos embebida
