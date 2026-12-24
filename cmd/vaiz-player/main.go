package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"io"
	"log"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ebitengine/oto/v3"
	"github.com/gogpu/gg"
	_ "github.com/gogpu/gg/gpu"
	"github.com/gogpu/gg/integration/ggcanvas"
	"github.com/gogpu/gogpu"
	"github.com/gogpu/gogpu/gmath"
	// "github.com/gogpu/gogpu/input"

	"vaiz/pkg/ntsc"
	"vaiz/pkg/pal"
	"vaiz/pkg/vaiz"
)

func main() {
	inPath := flag.String("in", "", "Ruta al archivo .vaiz a reproducir")
	streamURL := flag.String("stream", "", "URL del canal VAIZ en vivo (ej. http://localhost:8090/stream)")
	realMode := flag.Bool("real", false, "Usar receptor real H/V-Sync + auto-calibración IRE + PLL (para grabaciones reales de cable amarillo)")
	crtScan := flag.Bool("scanlines", true, "Simular líneas de barrido CRT")
	crtMask := flag.Bool("grille", true, "Simular máscara de fósforos RGB (aperture grille)")
	tintDeg := flag.Float64("tint", 0.0, "Ajuste manual de matiz (TINT) en grados")
	colorGain := flag.Float64("color", 1.0, "Ganancia / saturación de color")
	flag.Parse()

	if *inPath == "" && *streamURL == "" {
		log.Fatal("Uso: vaiz-player -in <archivo.vaiz> | -stream <http://host:puerto/stream> [-real=true] [-scanlines=true] [-grille=true] [-tint=0] [-color=1.0]")
	}

	crtOpts := ntsc.CRTOptions{
		Scanlines:      *crtScan,
		ApertureGrille: *crtMask,
		Vignette:       true,
		Brightness:     1.08,
		TintRad:        *tintDeg * math.Pi / 180.0,
		ColorGain:      *colorGain,
	}

	var (
		frameSamples int
		fps          float64
		stdLabel     string
		decodeFn     func(cvbs []int16, frameIndex int, crt ntsc.CRTOptions) *image.RGBA
		decodeRealFn func(cvbs []int16, sampleRate uint32, crt ntsc.CRTOptions) []*image.RGBA
		realFrames   []*image.RGBA
		totalFrames  int
		useReal      bool
		pkg          vaiz.Package
		frameCache   *image.RGBA
		frameMu      sync.RWMutex
		isStream     = *streamURL != ""
		app          *gogpu.App
	)

	if isStream {
		resp, err := http.Get(*streamURL)
		if err != nil {
			log.Fatalf("Error conectando al canal %s: %v", *streamURL, err)
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			log.Fatalf("El canal %s respondió con estado %s", *streamURL, resp.Status)
		}
		hdr, err := vaiz.ReadStreamHeader(resp.Body)
		if err != nil {
			_ = resp.Body.Close()
			log.Fatalf("Error leyendo cabecera del canal: %v", err)
		}
		if hdr.IsPAL {
			fps = pal.FPS
			stdLabel = "PAL-B/G"
			decodeFn = pal.DecodeFrame
		} else {
			fps = ntsc.FPS
			stdLabel = "NTSC-M"
			decodeFn = ntsc.DecodeFrame
		}

		// Imagen inicial negra mientras llega el primer fotograma
		frameCache = image.NewRGBA(image.Rect(0, 0, 640, 480))

		var audioCh chan []byte
		if hdr.AudioSampleRate > 0 && hdr.AudioChannels > 0 {
			audioCh = make(chan []byte, 32)
			startAudioStream(int(hdr.AudioSampleRate), int(hdr.AudioChannels), &chanReader{ch: audioCh})
		}

		fmt.Printf("Sintonizando canal en vivo %s — %s (vídeo %d Hz, audio %d Hz)...\n",
			*streamURL, stdLabel, hdr.VideoSampleRate, hdr.AudioSampleRate)

		go func() {
			defer resp.Body.Close()
			if audioCh != nil {
				defer close(audioCh)
			}
			for {
				fIdx, vSamples, aSamples, err := vaiz.ReadStreamFrame(resp.Body)
				if err != nil {
					log.Printf("Canal desconectado: %v", err)
					return
				}
				if len(vSamples) > 0 {
					img := decodeFn(vSamples, int(fIdx), crtOpts)
					frameMu.Lock()
					frameCache = img
					frameMu.Unlock()
					if app != nil {
						app.RequestRedraw()
					}
				}
				if audioCh != nil && len(aSamples) > 0 {
					raw := make([]byte, len(aSamples)*2)
					for i, s := range aSamples {
						binary.LittleEndian.PutUint16(raw[i*2:i*2+2], uint16(s))
					}
					select {
					case audioCh <- raw:
					default:
						// Descartar audio si el buffer está lleno para no congelar el vídeo
					}
				}
			}
		}()
	} else {
		var err error
		pkg, err = vaiz.ReadFile(*inPath)
		if err != nil {
			log.Fatalf("Error abriendo %s: %v", *inPath, err)
		}

		// Autodetectar estándar de vídeo (NTSC-M vs PAL-B/G) desde manifest.json o frecuencia
		isPAL := strings.Contains(strings.ToUpper(pkg.Manifest.VideoStandard), "PAL") ||
			pkg.Video.SampleRate == pal.SampleRateHz

		if isPAL {
			frameSamples = pal.LinesPerFrame * pal.SamplesPerLine
			fps = pal.FPS
			stdLabel = "PAL-B/G"
			decodeFn = pal.DecodeFrame
			decodeRealFn = pal.DecodeRealCapture
		} else {
			frameSamples = ntsc.LinesPerFrame * ntsc.SamplesPerLine
			fps = ntsc.FPS
			stdLabel = "NTSC-M"
			decodeFn = ntsc.DecodeFrame
			decodeRealFn = ntsc.DecodeRealCapture
		}

		// Si la frecuencia no es exacta a 4*f_sc o el usuario activó -real, usar receptor real H/V-Sync
		useReal = *realMode ||
			(isPAL && pkg.Video.SampleRate != pal.SampleRateHz) ||
			(!isPAL && pkg.Video.SampleRate != ntsc.SampleRateHz)

		if useReal {
			fmt.Printf("Modo receptor real activo: sincronizando H/V-Sync, auto-calibración IRE y PLL de colorburst (%s @ %d Hz)...\n",
				stdLabel, pkg.Video.SampleRate)
			realFrames = decodeRealFn(pkg.Video.Samples, pkg.Video.SampleRate, crtOpts)
			totalFrames = len(realFrames)
			if totalFrames == 0 {
				log.Fatal("No se pudieron sincronizar fotogramas desde la señal real")
			}
			frameCache = realFrames[0]
		} else {
			totalFrames = len(pkg.Video.Samples) / frameSamples
			if totalFrames == 0 {
				log.Fatalf("video.wav no contiene ningún fotograma %s completo", stdLabel)
			}
			frameCache = decodeFn(pkg.Video.Samples[0:frameSamples], 0, crtOpts)
		}

		fmt.Printf("Reproduciendo %s — %s (%d fotogramas @ %.2f fps, vídeo %d Hz, audio %d Hz estéreo)\n",
			*inPath, stdLabel, totalFrames, fps, pkg.Video.SampleRate, pkg.Audio.SampleRate)

		// Iniciar salida de audio estéreo (RCA Blanco=L, RCA Rojo=R) con oto/v3
		startAudioLoop(pkg.Audio)
	}

	// Crear ventana GPU con gogpu + lienzo 2D ggcanvas (CGO_ENABLED=0, Pure Go)
	app = gogpu.NewApp(
		gogpu.DefaultConfig().
			WithTitle(fmt.Sprintf("VAIZ TV — Monitor CRT %s", stdLabel)).
			WithSize(960, 720).
			WithContinuousRender(true),
	)

	var canvas *ggcanvas.Canvas
	var canvasW, canvasH int
	start := time.Now()
	lastFrameIdx := 0

	app.OnDraw(func(dc *gogpu.Context) {
		// if app.Input().Keyboard().JustPressed(input.KeyF11) {
		// 	app.ToggleFullscreen()
		// }
		w, h := dc.Width(), dc.Height()
		if w <= 0 || h <= 0 {
			return
		}
		dc.ClearColor(gmath.Hex(0x090b0f))

		if canvas == nil {
			var err error
			canvas, err = ggcanvas.New(app.GPUContextProvider(), w, h)
			if err != nil {
				log.Printf("Error inicializando ggcanvas: %v", err)
				return
			}
			canvasW, canvasH = w, h
		} else if canvasW != w || canvasH != h {
			if err := canvas.Resize(w, h); err != nil {
				log.Printf("Error redimensionando ggcanvas: %v", err)
				return
			}
			canvasW, canvasH = w, h
		}

		var currentFrame *image.RGBA
		if isStream {
			frameMu.RLock()
			currentFrame = frameCache
			frameMu.RUnlock()
		} else {
			elapsed := time.Since(start).Seconds()
			frameIdx := int(elapsed*fps) % totalFrames
			if frameIdx != lastFrameIdx {
				if useReal {
					frameCache = realFrames[frameIdx]
				} else {
					base := frameIdx * frameSamples
					frameCache = decodeFn(pkg.Video.Samples[base:base+frameSamples], frameIdx, crtOpts)
				}
				lastFrameIdx = frameIdx
			}
			currentFrame = frameCache
		}

		cc := canvas.Context()
		cc.SetRGBA(0, 0, 0, 1)
		cc.Clear()

		// Escalar manteniendo relación de aspecto 4:3 de televisor clásico
		srcW := float64(currentFrame.Bounds().Dx())
		srcH := float64(currentFrame.Bounds().Dy())
		targetH := float64(h) * 0.92
		targetW := targetH * (4.0 / 3.0)
		if targetW > float64(w)*0.94 {
			targetW = float64(w) * 0.94
			targetH = targetW * (3.0 / 4.0)
		}
		ox := (float64(w) - targetW) * 0.5
		oy := (float64(h) - targetH) * 0.5

		cc.Push()
		cc.Translate(ox, oy)
		cc.Scale(targetW/srcW, targetH/srcH)
		cc.DrawImage(gg.ImageBufFromImage(currentFrame), 0, 0)
		cc.Pop()

		// Borde sutil tipo bisel CRT
		cc.SetHexColor("#1f2937")
		cc.SetLineWidth(4)
		cc.DrawRoundedRectangle(ox-2, oy-2, targetW+4, targetH+4, 16)
		cc.Stroke()

		canvas.MarkDirty()
		_ = canvas.RenderTo(dc.AsTextureDrawer())
	})

	_ = gg.White
	if err := app.Run(); err != nil {
		log.Fatalf("Error ejecutando reproductor gogpu: %v", err)
	}
}

func startAudioLoop(audio vaiz.WAVData) {
	if len(audio.Samples) == 0 || audio.SampleRate == 0 {
		return
	}
	go func() {
		op := &oto.NewContextOptions{
			SampleRate:   int(audio.SampleRate),
			ChannelCount: int(audio.Channels),
			Format:       oto.FormatSignedInt16LE,
		}
		ctx, readyChan, err := oto.NewContext(op)
		if err != nil {
			log.Printf("Audio no disponible: %v", err)
			return
		}
		<-readyChan

		raw := make([]byte, len(audio.Samples)*2)
		for i, s := range audio.Samples {
			binary.LittleEndian.PutUint16(raw[i*2:i*2+2], uint16(s))
		}
		for {
			p := ctx.NewPlayer(bytes.NewReader(raw))
			p.Play()
			for p.IsPlaying() {
				time.Sleep(10 * time.Millisecond)
			}
			_ = p.Close()
		}
	}()
}

type chanReader struct {
	ch  <-chan []byte
	buf []byte
}

func (c *chanReader) Read(p []byte) (int, error) {
	for len(c.buf) == 0 {
		chunk, ok := <-c.ch
		if !ok {
			return 0, io.EOF
		}
		c.buf = chunk
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	return n, nil
}

func startAudioStream(sampleRate, channels int, r io.Reader) {
	go func() {
		op := &oto.NewContextOptions{
			SampleRate:   sampleRate,
			ChannelCount: channels,
			Format:       oto.FormatSignedInt16LE,
		}
		ctx, readyChan, err := oto.NewContext(op)
		if err != nil {
			log.Printf("Audio stream no disponible: %v", err)
			return
		}
		<-readyChan
		p := ctx.NewPlayer(r)
		p.Play()
		for p.IsPlaying() {
			time.Sleep(50 * time.Millisecond)
		}
		_ = p.Close()
	}()
}
