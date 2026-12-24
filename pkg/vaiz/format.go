package vaiz

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	FormatName        = "VAIZ"
	FormatVersion     = "1.0"
	ManifestFilename  = "manifest.json"
	VideoFilename     = "video.wav"
	AudioFilename     = "audio.wav"
	ThumbnailFilename = "thumbnail.png"
)

// Manifest describe los metadatos técnicos dentro de un archivo .vaiz.
type Manifest struct {
	Format            string            `json:"format"`
	Version           string            `json:"version"`
	VideoStandard     string            `json:"video_standard"`
	VideoFile         string            `json:"video_file"`
	VideoSampleRateHz uint32            `json:"video_sample_rate_hz"`
	VideoChannels     uint16            `json:"video_channels"`
	VideoBitDepth     uint16            `json:"video_bit_depth"`
	SamplesPerLine    int               `json:"samples_per_line"`
	LinesPerFrame     int               `json:"lines_per_frame"`
	FPS               float64           `json:"fps"`
	Frames            int               `json:"frames"`
	IREMapping        map[string]any    `json:"ire_mapping"`
	AudioFile         string            `json:"audio_file"`
	AudioSampleRateHz uint32            `json:"audio_sample_rate_hz"`
	AudioChannels     uint16            `json:"audio_channels"`
	AudioMapping      map[string]string `json:"audio_mapping"`
	ThumbnailFile     string            `json:"thumbnail_file,omitempty"`
	DurationSeconds   float64           `json:"duration_seconds"`
}

// WAVData representa un flujo PCM de 16 bits con frecuencia arbitraria (uint32).
type WAVData struct {
	SampleRate uint32
	Channels   uint16
	Samples    []int16 // Intercalado si Channels > 1 (L, R, L, R...)
}

// EncodeWAV codifica muestras int16 en un archivo RIFF/WAVE PCM estándar.
func EncodeWAV(w WAVData) ([]byte, error) {
	if w.Channels == 0 {
		return nil, errors.New("vaiz: el número de canales WAV debe ser >= 1")
	}
	const bitsPerSample = uint16(16)
	byteRate := w.SampleRate * uint32(w.Channels) * uint32(bitsPerSample/8)
	blockAlign := w.Channels * (bitsPerSample / 8)
	dataSize := uint32(len(w.Samples) * 2)
	riffSize := uint32(36) + dataSize

	var buf bytes.Buffer
	buf.Grow(int(44 + dataSize))

	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, riffSize)
	buf.WriteString("WAVE")

	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, w.Channels)
	_ = binary.Write(&buf, binary.LittleEndian, w.SampleRate)
	_ = binary.Write(&buf, binary.LittleEndian, byteRate)
	_ = binary.Write(&buf, binary.LittleEndian, blockAlign)
	_ = binary.Write(&buf, binary.LittleEndian, bitsPerSample)

	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, dataSize)
	for _, s := range w.Samples {
		_ = binary.Write(&buf, binary.LittleEndian, s)
	}
	return buf.Bytes(), nil
}

// DecodeWAV lee un archivo RIFF/WAVE PCM de 16 bits con frecuencia arbitraria.
func DecodeWAV(raw []byte) (WAVData, error) {
	if len(raw) < 44 {
		return WAVData{}, errors.New("vaiz: archivo WAV demasiado corto")
	}
	if string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return WAVData{}, errors.New("vaiz: cabecera RIFF/WAVE inválida")
	}

	var out WAVData
	var foundFmt, foundData bool
	offset := 12

	for offset+8 <= len(raw) {
		chunkID := string(raw[offset : offset+4])
		chunkSize := int(binary.LittleEndian.Uint32(raw[offset+4 : offset+8]))
		offset += 8
		if offset+chunkSize > len(raw) {
			chunkSize = len(raw) - offset
		}
		chunk := raw[offset : offset+chunkSize]

		switch chunkID {
		case "fmt ":
			if len(chunk) < 16 {
				return WAVData{}, errors.New("vaiz: chunk fmt incompleto")
			}
			audioFmt := binary.LittleEndian.Uint16(chunk[0:2])
			if audioFmt != 1 {
				return WAVData{}, fmt.Errorf("vaiz: formato WAV no soportado (%d), se esperaba PCM (1)", audioFmt)
			}
			out.Channels = binary.LittleEndian.Uint16(chunk[2:4])
			out.SampleRate = binary.LittleEndian.Uint32(chunk[4:8])
			bits := binary.LittleEndian.Uint16(chunk[14:16])
			if bits != 16 {
				return WAVData{}, fmt.Errorf("vaiz: profundidad de bits no soportada (%d), se esperaba 16", bits)
			}
			foundFmt = true

		case "data":
			n := len(chunk) / 2
			out.Samples = make([]int16, n)
			for i := range n {
				out.Samples[i] = int16(binary.LittleEndian.Uint16(chunk[i*2 : i*2+2]))
			}
			foundData = true
		}

		offset += chunkSize
		if chunkSize%2 == 1 {
			offset++
		}
	}

	if !foundFmt || !foundData {
		return WAVData{}, errors.New("vaiz: faltan chunks fmt o data en el archivo WAV")
	}
	return out, nil
}

// Package representa el contenido completo de un contenedor .vaiz.
type Package struct {
	Manifest  Manifest
	Video     WAVData // Señal compuesta CVBS (RCA Amarillo)
	Audio     WAVData // Audio estéreo PCM (RCA Blanco=L, Rojo=R)
	Thumbnail []byte  // Bytes PNG de thumbnail.png (guardado sin recompresión ZIP/Store)
}

// WriteFile empaqueta manifest.json, thumbnail.png (Store), video.wav y audio.wav en un ZIP renombrado como .vaiz.
func WriteFile(path string, pkg Package) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	defer zw.Close()

	// Guardar thumbnail.png PRIMERO y con zip.Store (sin comprimir, ya que PNG ya está comprimido)
	// para que la extensión C++ del Explorador de Windows la lea al instante sin depender de zlib.
	if len(pkg.Thumbnail) > 0 {
		if err := writeZipEntryMethod(zw, ThumbnailFilename, pkg.Thumbnail, zip.Store); err != nil {
			return err
		}
	}

	mBytes, err := json.MarshalIndent(pkg.Manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := writeZipEntryMethod(zw, ManifestFilename, mBytes, zip.Deflate); err != nil {
		return err
	}

	vBytes, err := EncodeWAV(pkg.Video)
	if err != nil {
		return err
	}
	if err := writeZipEntryMethod(zw, VideoFilename, vBytes, zip.Deflate); err != nil {
		return err
	}

	aBytes, err := EncodeWAV(pkg.Audio)
	if err != nil {
		return err
	}
	if err := writeZipEntryMethod(zw, AudioFilename, aBytes, zip.Deflate); err != nil {
		return err
	}

	return zw.Close()
}

func writeZipEntryMethod(zw *zip.Writer, name string, data []byte, method uint16) error {
	h := &zip.FileHeader{
		Name:   name,
		Method: method,
	}
	w, err := zw.CreateHeader(h)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// ReadFile abre y lee un archivo .vaiz (ZIP renombrado).
func ReadFile(path string) (Package, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return Package{}, fmt.Errorf("vaiz: no se pudo abrir %s: %w", path, err)
	}
	defer zr.Close()

	var pkg Package
	var hasVideo, hasAudio bool

	for _, file := range zr.File {
		raw, err := readZipFile(file)
		if err != nil {
			return Package{}, err
		}
		switch file.Name {
		case ManifestFilename:
			if err := json.Unmarshal(raw, &pkg.Manifest); err != nil {
				return Package{}, fmt.Errorf("vaiz: manifest.json inválido: %w", err)
			}
		case ThumbnailFilename:
			pkg.Thumbnail = raw
		case VideoFilename:
			v, err := DecodeWAV(raw)
			if err != nil {
				return Package{}, fmt.Errorf("vaiz: video.wav inválido: %w", err)
			}
			pkg.Video = v
			hasVideo = true
		case AudioFilename:
			a, err := DecodeWAV(raw)
			if err != nil {
				return Package{}, fmt.Errorf("vaiz: audio.wav inválido: %w", err)
			}
			pkg.Audio = a
			hasAudio = true
		}
	}

	if !hasVideo {
		return Package{}, errors.New("vaiz: el contenedor no contiene video.wav")
	}
	if !hasAudio {
		return Package{}, errors.New("vaiz: el contenedor no contiene audio.wav")
	}
	return pkg, nil
}

func readZipFile(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}
