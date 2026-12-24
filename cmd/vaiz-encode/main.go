package main

import (
	"bytes"
	"flag"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"vaiz/pkg/ntsc"
	"vaiz/pkg/pal"
	"vaiz/pkg/vaiz"
)

type standardSpec struct {
	name           string
	sampleRateHz   uint32
	samplesPerLine int
	linesPerFrame  int
	activeWidth    int
	activeHeight   int
	fps            float64
	ffmpegFPS      string
	ireSync        float64
	ireBlack       float64
	encodeFrame    func(img image.Image, frameIdx int) []int16
}

func getSpec(std string) (standardSpec, error) {
	switch strings.ToLower(strings.TrimSpace(std)) {
	case "ntsc", "ntsc-m":
		return standardSpec{
			name:           "NTSC-M (RS-170A)",
			sampleRateHz:   ntsc.SampleRateHz,
			samplesPerLine: ntsc.SamplesPerLine,
			linesPerFrame:  ntsc.LinesPerFrame,
			activeWidth:    ntsc.HActiveLen,
			activeHeight:   ntsc.ActiveHeight,
			fps:            ntsc.FPS,
			ffmpegFPS:      "30000/1001",
			ireSync:        ntsc.IRESync,
			ireBlack:       ntsc.IREBlack,
			encodeFrame:    ntsc.EncodeFrame,
		}, nil
	case "pal", "pal-b", "pal-g", "pal-bg":
		return standardSpec{
			name:           "PAL-B/G (ITU-R BT.470)",
			sampleRateHz:   pal.SampleRateHz,
			samplesPerLine: pal.SamplesPerLine,
			linesPerFrame:  pal.LinesPerFrame,
			activeWidth:    pal.HActiveLen,
			activeHeight:   pal.ActiveHeight,
			fps:            pal.FPS,
			ffmpegFPS:      "25",
			ireSync:        pal.IRESync,
			ireBlack:       pal.IREBlack,
			encodeFrame:    pal.EncodeFrame,
		}, nil
	default:
		return standardSpec{}, fmt.Errorf("estándar no soportado %q (usa ntsc o pal)", std)
	}
}

func main() {
	inPath := flag.String("in", "", "Ruta de entrada: imagen (.png/.jpg) o vídeo (.mp4/.mkv/.avi/.mov)")
	outPath := flag.String("out", "salida.vaiz", "Ruta del archivo .vaiz de salida")
	stdFlag := flag.String("standard", "ntsc", "Estándar de vídeo analógico: ntsc o pal")
	durSec := flag.Float64("duration", 1.0, "Duración en segundos cuando la entrada es una imagen fija")
	flag.Parse()

	if *inPath == "" {
		log.Fatal("Uso: vaiz-encode -in <imagen_o_video> -out <archivo.vaiz> [-standard ntsc|pal] [-duration 1.0]")
	}

	spec, err := getSpec(*stdFlag)
	if err != nil {
		log.Fatal(err)
	}

	ext := strings.ToLower(filepath.Ext(*inPath))
	var videoPCM []int16
	var audioPCM []int16
	var thumbPNG []byte
	var frames int
	const audioSR = uint32(48000)

	switch ext {
	case ".png", ".jpg", ".jpeg":
		img, err := loadImage(*inPath)
		if err != nil {
			log.Fatalf("Error abriendo imagen: %v", err)
		}
		thumbPNG, err = encodeThumbnailPNG(img, 320, 240)
		if err != nil {
			log.Fatalf("Error generando thumbnail.png: %v", err)
		}
		frames = int(math.Max(1, math.Round(*durSec*spec.fps)))
		fmt.Printf("Codificando imagen fija en %s (%d fotogramas @ %d Hz)...\n", spec.name, frames, spec.sampleRateHz)

		for f := 0; f < frames; f++ {
			videoPCM = append(videoPCM, spec.encodeFrame(img, f)...)
		}
		duration := float64(len(videoPCM)) / float64(spec.sampleRateHz)
		audioPCM = make([]int16, int(math.Round(duration*float64(audioSR)))*2)

	default:
		var firstFrame image.Image
		videoPCM, frames, firstFrame, err = encodeVideoViaFFmpeg(*inPath, spec)
		if err != nil {
			log.Fatalf("Error codificando vídeo: %v", err)
		}
		if firstFrame != nil {
			thumbPNG, _ = encodeThumbnailPNG(firstFrame, 320, 240)
		}
		audioPCM, err = extractStereoAudioViaFFmpeg(*inPath, audioSR)
		if err != nil {
			log.Printf("Aviso: no se pudo extraer audio (%v); se generará silencio estéreo.", err)
			duration := float64(len(videoPCM)) / float64(spec.sampleRateHz)
			audioPCM = make([]int16, int(math.Round(duration*float64(audioSR)))*2)
		}
	}

	duration := float64(len(videoPCM)) / float64(spec.sampleRateHz)
	pkg := vaiz.Package{
		Manifest: vaiz.Manifest{
			Format:            vaiz.FormatName,
			Version:           vaiz.FormatVersion,
			VideoStandard:     spec.name,
			VideoFile:         vaiz.VideoFilename,
			VideoSampleRateHz: spec.sampleRateHz,
			VideoChannels:     1,
			VideoBitDepth:     16,
			SamplesPerLine:    spec.samplesPerLine,
			LinesPerFrame:     spec.linesPerFrame,
			FPS:               spec.fps,
			Frames:            frames,
			IREMapping: map[string]any{
				"sync_tip":       spec.ireSync,
				"blanking":       0.0,
				"black_pedestal": spec.ireBlack,
				"white_peak":     100.0,
				"formula":        "pcm16 = ire * 300 - 12000",
			},
			AudioFile:         vaiz.AudioFilename,
			AudioSampleRateHz: audioSR,
			AudioChannels:     2,
			AudioMapping: map[string]string{
				"left":  "RCA Blanco (L)",
				"right": "RCA Rojo (R)",
			},
			ThumbnailFile:   vaiz.ThumbnailFilename,
			DurationSeconds: duration,
		},
		Video: vaiz.WAVData{
			SampleRate: spec.sampleRateHz,
			Channels:   1,
			Samples:    videoPCM,
		},
		Audio: vaiz.WAVData{
			SampleRate: audioSR,
			Channels:   2,
			Samples:    audioPCM,
		},
		Thumbnail: thumbPNG,
	}

	if err := vaiz.WriteFile(*outPath, pkg); err != nil {
		log.Fatalf("Error guardando .vaiz: %v", err)
	}
	fmt.Printf("Listo! Archivo generado: %s [%s] (%d fotogramas, %.2f s, thumbnail.png incluido)\n", *outPath, spec.name, frames, duration)
}

func encodeThumbnailPNG(src image.Image, dstW, dstH int) ([]byte, error) {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < dstH; y++ {
		sy := b.Min.Y + (y*sh)/dstH
		for x := 0; x < dstW; x++ {
			sx := b.Min.X + (x*sw)/dstW
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func loadImage(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	return img, err
}

func encodeVideoViaFFmpeg(path string, spec standardSpec) ([]int16, int, image.Image, error) {
	cmd := exec.Command(
		"ffmpeg", "-v", "error",
		"-i", path,
		"-vf", fmt.Sprintf("fps=%s,scale=%d:%d", spec.ffmpegFPS, spec.activeWidth, spec.activeHeight),
		"-f", "rawvideo", "-pix_fmt", "rgb24", "-",
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 0, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, 0, nil, fmt.Errorf("ffmpeg no disponible: %w", err)
	}

	frameBytes := spec.activeWidth * spec.activeHeight * 3
	buf := make([]byte, frameBytes)
	rgba := image.NewRGBA(image.Rect(0, 0, spec.activeWidth, spec.activeHeight))
	var videoPCM []int16
	var firstFrame *image.RGBA
	frameIdx := 0

	for {
		_, err := io.ReadFull(stdout, buf)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			_ = cmd.Wait()
			return nil, 0, nil, err
		}
		for i := 0; i < spec.activeWidth*spec.activeHeight; i++ {
			rgba.Pix[i*4+0] = buf[i*3+0]
			rgba.Pix[i*4+1] = buf[i*3+1]
			rgba.Pix[i*4+2] = buf[i*3+2]
			rgba.Pix[i*4+3] = 255
		}
		if frameIdx == 0 {
			firstFrame = image.NewRGBA(rgba.Bounds())
			copy(firstFrame.Pix, rgba.Pix)
		}
		videoPCM = append(videoPCM, spec.encodeFrame(rgba, frameIdx)...)
		frameIdx++
	}
	if err := cmd.Wait(); err != nil {
		return nil, 0, nil, err
	}
	return videoPCM, frameIdx, firstFrame, nil
}

func extractStereoAudioViaFFmpeg(path string, sampleRate uint32) ([]int16, error) {
	cmd := exec.Command(
		"ffmpeg", "-v", "error",
		"-i", path,
		"-vn", "-ac", "2", "-ar", fmt.Sprintf("%d", sampleRate),
		"-f", "s16le", "-",
	)
	raw, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	n := len(raw) / 2
	samples := make([]int16, n)
	for i := range n {
		samples[i] = int16(uint16(raw[i*2]) | uint16(raw[i*2+1])<<8)
	}
	return samples, nil
}
