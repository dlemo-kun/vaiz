package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"io"
	"log"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vaiz/pkg/ntsc"
	"vaiz/pkg/pal"
	"vaiz/pkg/vaiz"
)

type framePacket struct {
	idx   uint32
	video []int16
	audio []int16
}

type broadcaster struct {
	mu      sync.RWMutex
	clients map[chan framePacket]struct{}
	header  vaiz.StreamHeader
}

func newBroadcaster(h vaiz.StreamHeader) *broadcaster {
	return &broadcaster{
		clients: make(map[chan framePacket]struct{}),
		header:  h,
	}
}

func (b *broadcaster) addClient() chan framePacket {
	ch := make(chan framePacket, 4)
	b.mu.Lock()
	b.clients[ch] = struct{}{}
	n := len(b.clients)
	b.mu.Unlock()
	log.Printf("Espectador conectado (total: %d)", n)
	return ch
}

func (b *broadcaster) removeClient(ch chan framePacket) {
	b.mu.Lock()
	delete(b.clients, ch)
	n := len(b.clients)
	b.mu.Unlock()
	close(ch)
	log.Printf("Espectador desconectado (total: %d)", n)
}

func (b *broadcaster) broadcast(pkt framePacket) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for ch := range b.clients {
		select {
		case ch <- pkt:
		default:
			// Descartar fotograma si el cliente va lento para no frenar el canal
		}
	}
}

func main() {
	inPath := flag.String("in", "", "Ruta al archivo .vaiz o vídeo (.mp4/.mkv/.avi/.mov) a emitir en vivo")
	addr := flag.String("addr", ":8090", "Dirección HTTP de escucha (ej. :8090)")
	stdFlag := flag.String("standard", "ntsc", "Estándar para vídeos (ntsc o pal; se autodetecta si es .vaiz)")
	flag.Parse()

	if *inPath == "" {
		log.Fatal("Uso: vaiz-stream -in <archivo.vaiz | video.mp4> [-addr :8090] [-standard ntsc|pal]")
	}

	ext := strings.ToLower(filepath.Ext(*inPath))
	var b *broadcaster

	if ext == ".vaiz" {
		b = startVaizBroadcast(*inPath)
	} else {
		isPAL := strings.HasPrefix(strings.ToLower(strings.TrimSpace(*stdFlag)), "pal")
		b = startLiveVideoBroadcast(*inPath, isPAL)
	}

	http.HandleFunc("/stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "no-store")

		if err := vaiz.WriteStreamHeader(w, b.header); err != nil {
			return
		}
		flusher, canFlush := w.(http.Flusher)
		if canFlush {
			flusher.Flush()
		}

		ch := b.addClient()
		defer b.removeClient(ch)

		for {
			select {
			case <-r.Context().Done():
				return
			case pkt, ok := <-ch:
				if !ok {
					return
				}
				if err := vaiz.WriteStreamFrame(w, pkt.idx, pkt.video, pkt.audio); err != nil {
					return
				}
				if canFlush {
					flusher.Flush()
				}
			}
		}
	})

	fmt.Printf("Canal VAIZ emitiendo en http://localhost%s/stream\n", *addr)
	log.Fatal(http.ListenAndServe(*addr, nil))
}

func startVaizBroadcast(inPath string) *broadcaster {
	pkg, err := vaiz.ReadFile(inPath)
	if err != nil {
		log.Fatalf("Error abriendo %s: %v", inPath, err)
	}

	isPAL := strings.Contains(strings.ToUpper(pkg.Manifest.VideoStandard), "PAL") ||
		pkg.Video.SampleRate == pal.SampleRateHz

	var (
		frameSamples int
		fps          float64
		stdLabel     string
	)
	if isPAL {
		frameSamples = pal.LinesPerFrame * pal.SamplesPerLine
		fps = pal.FPS
		stdLabel = "PAL-B/G"
	} else {
		frameSamples = ntsc.LinesPerFrame * ntsc.SamplesPerLine
		fps = ntsc.FPS
		stdLabel = "NTSC-M"
	}

	totalFrames := len(pkg.Video.Samples) / frameSamples
	if totalFrames == 0 {
		log.Fatalf("video.wav no contiene ningún fotograma %s completo", stdLabel)
	}

	audioChannels := int(pkg.Audio.Channels)
	if audioChannels == 0 {
		audioChannels = 2
	}
	audioPerFrame := 0
	if pkg.Audio.SampleRate > 0 && len(pkg.Audio.Samples) > 0 {
		audioPerFrame = int(float64(pkg.Audio.SampleRate)/fps) * audioChannels
	}

	b := newBroadcaster(vaiz.StreamHeader{
		IsPAL:           isPAL,
		VideoSampleRate: pkg.Video.SampleRate,
		FrameSamples:    uint32(frameSamples),
		AudioSampleRate: pkg.Audio.SampleRate,
		AudioChannels:   uint16(audioChannels),
	})

	fmt.Printf("Modo .vaiz: %s (%s, %d fotogramas @ %.2f fps)\n", inPath, stdLabel, totalFrames, fps)

	go func() {
		interval := time.Duration(float64(time.Second) / fps)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		frameIdx := 0
		for range ticker.C {
			vStart := frameIdx * frameSamples
			vSlice := pkg.Video.Samples[vStart : vStart+frameSamples]

			var aSlice []int16
			if audioPerFrame > 0 && len(pkg.Audio.Samples) > 0 {
				aStart := (frameIdx * audioPerFrame) % len(pkg.Audio.Samples)
				aEnd := aStart + audioPerFrame
				if aEnd <= len(pkg.Audio.Samples) {
					aSlice = pkg.Audio.Samples[aStart:aEnd]
				} else {
					aSlice = append([]int16{}, pkg.Audio.Samples[aStart:]...)
					aSlice = append(aSlice, pkg.Audio.Samples[:aEnd-len(pkg.Audio.Samples)]...)
				}
			}

			b.broadcast(framePacket{idx: uint32(frameIdx), video: vSlice, audio: aSlice})
			frameIdx = (frameIdx + 1) % totalFrames
		}
	}()

	return b
}

func startLiveVideoBroadcast(inPath string, isPAL bool) *broadcaster {
	var (
		sampleRateHz uint32
		frameSamples int
		activeW      int
		activeH      int
		fps          float64
		ffmpegFPS    string
		stdLabel     string
		encodeFn     func(img image.Image, frameIdx int) []int16
	)
	if isPAL {
		sampleRateHz = pal.SampleRateHz
		frameSamples = pal.LinesPerFrame * pal.SamplesPerLine
		activeW = pal.HActiveLen
		activeH = pal.ActiveHeight
		fps = pal.FPS
		ffmpegFPS = "25"
		stdLabel = "PAL-B/G"
		encodeFn = pal.EncodeFrame
	} else {
		sampleRateHz = ntsc.SampleRateHz
		frameSamples = ntsc.LinesPerFrame * ntsc.SamplesPerLine
		activeW = ntsc.HActiveLen
		activeH = ntsc.ActiveHeight
		fps = ntsc.FPS
		ffmpegFPS = "30000/1001"
		stdLabel = "NTSC-M"
		encodeFn = ntsc.EncodeFrame
	}

	const audioSR = uint32(48000)
	const audioCh = uint16(2)
	audioSamplesPerFrameF := float64(audioSR) / fps

	b := newBroadcaster(vaiz.StreamHeader{
		IsPAL:           isPAL,
		VideoSampleRate: sampleRateHz,
		FrameSamples:    uint32(frameSamples),
		AudioSampleRate: audioSR,
		AudioChannels:   audioCh,
	})

	fmt.Printf("Modo conversión en vivo (sin archivos en disco): %s -> %s @ %.2f fps\n", inPath, stdLabel, fps)

	// Pipeline de vídeo en tiempo real con ffmpeg (-re como reloj maestro) directo a memoria
	vCmd := exec.Command("ffmpeg",
		"-re", "-stream_loop", "-1",
		"-i", inPath,
		"-vf", fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:black,fps=%s", activeW, activeH, activeW, activeH, ffmpegFPS),
		"-f", "rawvideo", "-pix_fmt", "rgba",
		"-loglevel", "error", "pipe:1",
	)
	vOut, err := vCmd.StdoutPipe()
	if err != nil {
		log.Fatalf("Error creando pipe de vídeo ffmpeg: %v", err)
	}
	if err := vCmd.Start(); err != nil {
		log.Fatalf("Error iniciando ffmpeg (vídeo): %v", err)
	}

	// Pipeline de audio sin -re: avanza exactamente al ritmo que consume el vídeo
	aCmd := exec.Command("ffmpeg",
		"-stream_loop", "-1",
		"-i", inPath,
		"-vn", "-ar", fmt.Sprintf("%d", audioSR), "-ac", "2",
		"-f", "s16le", "-loglevel", "error", "pipe:1",
	)
	aOut, err := aCmd.StdoutPipe()
	if err == nil {
		if err := aCmd.Start(); err != nil {
			aOut = nil
		}
	}

	go func() {
		rgbaBytes := make([]byte, activeW*activeH*4)
		maxAudioBytes := (int(audioSamplesPerFrameF) + 2) * int(audioCh) * 2
		audioBytes := make([]byte, maxAudioBytes)
		audioAccum := 0.0
		frameIdx := uint32(0)

		for {
			if _, err := io.ReadFull(vOut, rgbaBytes); err != nil {
				log.Printf("Fin de stream de vídeo: %v", err)
				return
			}

			img := &image.RGBA{
				Pix:    rgbaBytes,
				Stride: activeW * 4,
				Rect:   image.Rect(0, 0, activeW, activeH),
			}
			cvbs := encodeFn(img, int(frameIdx))

			audioAccum += audioSamplesPerFrameF
			stereoPairs := int(audioAccum)
			audioAccum -= float64(stereoPairs)
			nSamples := stereoPairs * int(audioCh)

			aSamples := make([]int16, nSamples)
			if aOut != nil {
				if _, err := io.ReadFull(aOut, audioBytes[:nSamples*2]); err == nil {
					for i := 0; i < nSamples; i++ {
						aSamples[i] = int16(binary.LittleEndian.Uint16(audioBytes[i*2 : i*2+2]))
					}
				}
			}

			b.broadcast(framePacket{
				idx:   frameIdx,
				video: cvbs,
				audio: aSamples,
			})
			frameIdx++
		}
	}()

	return b
}
