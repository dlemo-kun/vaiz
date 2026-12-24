package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"log"
	"math"
	"strings"
	"time"

	"github.com/ebitengine/oto/v3"
	"github.com/gogpu/gg"
	_ "github.com/gogpu/gg/gpu"
	"github.com/gogpu/gg/integration/ggcanvas"
	"github.com/gogpu/gogpu"
	"github.com/gogpu/gogpu/gmath"

	"vaiz/pkg/ntsc"
	"vaiz/pkg/pal"
	"vaiz/pkg/vaiz"
)

func main() {
	inPath := flag.String("in", "", "Ruta al archivo .vaiz a reproducir")
	realMode := flag.Bool("real", false, "Usar receptor real H/V-Sync + auto-calibración IRE + PLL (para grabaciones reales de cable amarillo)")
	crtScan := flag.Bool("scanlines", true, "Simular líneas de barrido CRT")
	crtMask := flag.Bool("grille", true, "Simular máscara de fósforos RGB (aperture grille)")
	tintDeg := flag.Float64("tint", 0.0, "Ajuste manual de matiz (TINT) en grados")
	colorGain := flag.Float64("color", 1.0, "Ganancia / saturación de color")
	flag.Parse()

	if *inPath == "" {
		log.Fatal("Uso: vaiz-player -in <archivo.vaiz> [-real=true] [-scanlines=true] [-grille=true] [-tint=0] [-color=1.0]")
	}

	pkg, err := vaiz.ReadFile(*inPath)
	if err != nil {
		log.Fatalf("Error abriendo %s: %v", *inPath, err)
	}

	// Autodetectar estándar de vídeo (NTSC-M vs PAL-B/G) desde manifest.json o frecuencia
	isPAL := strings.Contains(strings.ToUpper(pkg.Manifest.VideoStandard), "PAL") ||
		pkg.Video.SampleRate == pal.SampleRateHz

	var (
		frameSamples int
		fps          float64
		stdLabel     string
		decodeFn     func(cvbs []int16, frameIndex int, crt ntsc.CRTOptions) *image.RGBA
		decodeRealFn func(cvbs []int16, sampleRate uint32, crt ntsc.CRTOptions) []*image.RGBA
	)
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

	crtOpts := ntsc.CRTOptions{
		Scanlines:      *crtScan,
		ApertureGrille: *crtMask,
		Vignette:       true,
		Brightness:     1.08,
		TintRad:        *tintDeg * math.Pi / 180.0,
		ColorGain:      *colorGain,
	}

	// Si la frecuencia no es exacta a 4*f_sc o el usuario activó -real, usar receptor real H/V-Sync
	useReal := *realMode ||
		(isPAL && pkg.Video.SampleRate != pal.SampleRateHz) ||
		(!isPAL && pkg.Video.SampleRate != ntsc.SampleRateHz)

	var (
		realFrames  []*image.RGBA
		totalFrames int
		frameCache  *image.RGBA
	)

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

	// Crear ventana GPU con gogpu + lienzo 2D ggcanvas (CGO_ENABLED=0, Pure Go)
	app := gogpu.NewApp(
		gogpu.DefaultConfig().
			WithTitle(fmt.Sprintf("VAIZ TV — Monitor CRT %s", stdLabel)).
			WithSize(960, 720),
	)

	var canvas *ggcanvas.Canvas
	start := time.Now()
	lastFrameIdx := 0

	app.OnDraw(func(dc *gogpu.Context) {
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
		}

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

		cc := canvas.Context()
		cc.SetRGBA(0, 0, 0, 1)
		cc.Clear()

		// Escalar manteniendo relación de aspecto 4:3 de televisor clásico
		srcW := float64(frameCache.Bounds().Dx())
		srcH := float64(frameCache.Bounds().Dy())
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
		cc.DrawImage(gg.ImageBufFromImage(frameCache), 0, 0)
		cc.Pop()

		// Borde sutil tipo bisel CRT
		cc.SetHexColor("#1f2937")
		cc.SetLineWidth(4)
		cc.DrawRoundedRectangle(ox-2, oy-2, targetW+4, targetH+4, 16)
		cc.Stroke()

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
