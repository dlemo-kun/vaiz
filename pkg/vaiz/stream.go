package vaiz

import (
	"encoding/binary"
	"fmt"
	"io"
)

const StreamMagic = "VAIZSTRM"

// StreamHeader describe los parámetros del canal de TV en vivo.
type StreamHeader struct {
	IsPAL           bool
	VideoSampleRate uint32
	FrameSamples    uint32
	AudioSampleRate uint32
	AudioChannels   uint16
}

// WriteStreamHeader escribe la cabecera binaria del stream.
func WriteStreamHeader(w io.Writer, h StreamHeader) error {
	if _, err := w.Write([]byte(StreamMagic)); err != nil {
		return err
	}
	var stdByte uint8
	if h.IsPAL {
		stdByte = 1
	}
	if err := binary.Write(w, binary.LittleEndian, stdByte); err != nil {
		return err
	}
	if err := binary.Write(w, binary.LittleEndian, h.VideoSampleRate); err != nil {
		return err
	}
	if err := binary.Write(w, binary.LittleEndian, h.FrameSamples); err != nil {
		return err
	}
	if err := binary.Write(w, binary.LittleEndian, h.AudioSampleRate); err != nil {
		return err
	}
	return binary.Write(w, binary.LittleEndian, h.AudioChannels)
}

// ReadStreamHeader lee la cabecera binaria del stream.
func ReadStreamHeader(r io.Reader) (StreamHeader, error) {
	var h StreamHeader
	magic := make([]byte, len(StreamMagic))
	if _, err := io.ReadFull(r, magic); err != nil {
		return h, err
	}
	if string(magic) != StreamMagic {
		return h, fmt.Errorf("cabecera de stream inválida: %q", string(magic))
	}
	var stdByte uint8
	if err := binary.Read(r, binary.LittleEndian, &stdByte); err != nil {
		return h, err
	}
	h.IsPAL = stdByte == 1
	if err := binary.Read(r, binary.LittleEndian, &h.VideoSampleRate); err != nil {
		return h, err
	}
	if err := binary.Read(r, binary.LittleEndian, &h.FrameSamples); err != nil {
		return h, err
	}
	if err := binary.Read(r, binary.LittleEndian, &h.AudioSampleRate); err != nil {
		return h, err
	}
	err := binary.Read(r, binary.LittleEndian, &h.AudioChannels)
	return h, err
}

// WriteStreamFrame escribe un fotograma de vídeo CVBS + su bloque de audio.
func WriteStreamFrame(w io.Writer, frameIdx uint32, videoSamples []int16, audioSamples []int16) error {
	if err := binary.Write(w, binary.LittleEndian, frameIdx); err != nil {
		return err
	}
	if err := binary.Write(w, binary.LittleEndian, uint32(len(videoSamples))); err != nil {
		return err
	}
	if len(videoSamples) > 0 {
		if err := binary.Write(w, binary.LittleEndian, videoSamples); err != nil {
			return err
		}
	}
	if err := binary.Write(w, binary.LittleEndian, uint32(len(audioSamples))); err != nil {
		return err
	}
	if len(audioSamples) > 0 {
		if err := binary.Write(w, binary.LittleEndian, audioSamples); err != nil {
			return err
		}
	}
	return nil
}

// ReadStreamFrame lee un fotograma de vídeo CVBS + su bloque de audio.
func ReadStreamFrame(r io.Reader) (frameIdx uint32, videoSamples []int16, audioSamples []int16, err error) {
	if err = binary.Read(r, binary.LittleEndian, &frameIdx); err != nil {
		return
	}
	var vLen uint32
	if err = binary.Read(r, binary.LittleEndian, &vLen); err != nil {
		return
	}
	if vLen > 0 {
		videoSamples = make([]int16, vLen)
		if err = binary.Read(r, binary.LittleEndian, videoSamples); err != nil {
			return
		}
	}
	var aLen uint32
	if err = binary.Read(r, binary.LittleEndian, &aLen); err != nil {
		return
	}
	if aLen > 0 {
		audioSamples = make([]int16, aLen)
		if err = binary.Read(r, binary.LittleEndian, audioSamples); err != nil {
			return
		}
	}
	return
}
