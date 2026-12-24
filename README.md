# VAIZ — Formato Compuesto Analógico (.vaiz) en Go + gogpu + Miniaturas Windows

Este proyecto implementa en **Golang puro (CGO_ENABLED=0)** un contenedor y una cadena completa de vídeo analógico compuesto (**CVBS NTSC-M** y **PAL-B/G**) + audio estéreo (**RCA Blanco/Rojo**), un codificador con **`thumbnail.png`**, un reproductor CRT acelerado por GPU con **`github.com/gogpu/gogpu`**, una extensión nativa de miniaturas en **C++ (`g++`)** para el Explorador de Windows y un instalador **Inno Setup (`.iss`)**.

## 1. Estructura del archivo `.vaiz`

Un archivo `.vaiz` es un **ZIP estándar** renombrado con la extensión `.vaiz`, que contiene:

| Archivo interno | Método ZIP | Descripción |
| :--- | :--- | :--- |
| `thumbnail.png` | `Store` (sin comprimir) | Primer fotograma (320×240 PNG) guardado primero para lectura instantánea en Windows. |
| `manifest.json` | `Deflate` | Metadatos del estándar (`NTSC-M` o `PAL-B/G`), frecuencia, mapeo IRE y duración. |
| `video.wav` | `Deflate` | Audio PCM mono 16 bits con la señal compuesta real del **cable RCA Amarillo**. |
| `audio.wav` | `Deflate` | Audio PCM estéreo 16 bits a **48,000 Hz** (**Izquierdo = RCA Blanco**, **Derecho = RCA Rojo**). |

## 2. Compilación de todo (Windows)

### A. Binarios Go (`vaiz-encode.exe` y `vaiz-player.exe`, requiere Go 1.27+)
```powershell
go mod tidy
mkdir bin -Force
go build -o bin\vaiz-encode.exe .\cmd\vaiz-encode
go build -o bin\vaiz-player.exe .\cmd\vaiz-player
```

### B. Extensión de miniaturas para Windows (`vaiz_thumbnail.dll`, requiere `g++` MinGW-w64)
```powershell
cd windows_shell
.\build.bat
cd ..
```

### C. Instalador `.exe` con Inno Setup (`installer\vaiz_setup.iss`)
1. Abre **`installer\vaiz_setup.iss`** en **Inno Setup Compiler** (o ejecuta `ISCC.exe installer\vaiz_setup.iss`).
2. Se generará **`bin\VAIZ_Setup.exe`**.
3. Al instalarlo, coloca `vaiz-encode.exe`, `vaiz-player.exe` y `vaiz_thumbnail.dll` en `Archivos de programa\VAIZ`, asocia `.vaiz` con `vaiz-player.exe` y **registra automáticamente** el proveedor de miniaturas `IThumbnailProvider` en el Explorador de Windows.

## 3. Uso rápido

```powershell
# Codificar imagen o vídeo (NTSC o PAL)
.\bin\vaiz-encode.exe -in foto.png -out salida_ntsc.vaiz -standard ntsc -duration 3.0
.\bin\vaiz-encode.exe -in video.mp4 -out salida_pal.vaiz -standard pal

# Reproducir en el monitor CRT (autodetecta NTSC/PAL)
.\bin\vaiz-player.exe -in salida_ntsc.vaiz -scanlines=true -grille=true

# Reproducir una grabación física real de cable amarillo
.\bin\vaiz-player.exe -in captura_real.vaiz -real=true -tint=0 -color=1.0
```
