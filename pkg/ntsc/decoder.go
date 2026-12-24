package ntsc

import (
	"image"
	"math"

	vsync "vaiz/pkg/sync"
)

func yiqToRGB(y, i, q float64) (r, g, b float64) {
	r = y + 0.956*i + 0.619*q
	g = y - 0.272*i - 0.647*q
	b = y - 1.106*i + 1.703*q
	return clamp01(r), clamp01(g), clamp01(b)
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// CRTOptions controla la emulación física del televisor de tubo (CRT).
type CRTOptions struct {
	Scanlines      bool    // Atenuación entre líneas de barrido
	ApertureGrille bool    // Máscara de fósforos RGB vertical
	Vignette       bool    // Oscurecimiento sutil en esquinas
	Brightness     float64 // Factor de brillo (1.0 por defecto)
	TintRad        float64 // Ajuste manual de matiz (TINT) en radianes
	ColorGain      float64 // Saturación de color (1.0 por defecto)
}

// DefaultCRTOptions devuelve ajustes equilibrados de televisor CRT clásico.
func DefaultCRTOptions() CRTOptions {
	return CRTOptions{
		Scanlines:      true,
		ApertureGrille: true,
		Vignette:       true,
		Brightness:     1.08,
		ColorGain:      1.0,
	}
}

// DecodeFrame reconstruye un fotograma RGBA (755×480) desde una señal alineada
// de 525 líneas NTSC-M (como la generada por vaiz-encode).
func DecodeFrame(cvbs []int16, frameIndex int, crt CRTOptions) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, HActiveLen, ActiveHeight))
	expectedLen := LinesPerFrame * SamplesPerLine
	if len(cvbs) < expectedLen {
		return img
	}

	lineOffset := frameIndex * LinesPerFrame
	var lineIRE [SamplesPerLine]float64

	samplePtr := 0
	for field := 0; field < 2; field++ {
		fieldLines := 262
		if field == 1 {
			fieldLines = 263
		}
		for fline := 0; fline < fieldLines; fline++ {
			absLine := lineOffset + fline
			if field == 1 {
				absLine += 262
			}
			for x := 0; x < SamplesPerLine; x++ {
				lineIRE[x] = PCMToIRE(cvbs[samplePtr+x])
			}
			samplePtr += SamplesPerLine

			if fline < 21 {
				continue
			}
			dstY := (fline-21)*2 + field
			if dstY >= ActiveHeight {
				continue
			}
			decodeActiveLine(lineIRE[:], dstY, math.Pi*float64(absLine%2), true, crt, img)
		}
	}
	return img
}

// DecodeRealCapture decodifica una grabación "real" de un cable RCA amarillo
// (con offset de inicio arbitrario, distinto voltaje/DC o frecuencia de muestreo)
// usando el receptor H/V-Sync, auto-calibración IRE y PLL de fase continua sobre el colorburst.
func DecodeRealCapture(cvbs []int16, sampleRate uint32, crt CRTOptions) []*image.RGBA {
	cal := vsync.Calibrate(cvbs, sampleRate, IRESync)
	events := vsync.DetectLines(cvbs, sampleRate, cal)
	if len(events) < 200 {
		// Fallback si la señal no contiene suficientes pulsos detectables
		return []*image.RGBA{DecodeFrame(cvbs, 0, crt)}
	}

	fieldStarts := vsync.FindFieldStarts(events)
	if len(fieldStarts) == 0 {
		// Si la captura no incluyó V-sync, empezar en la primera línea detectada
		fieldStarts = []int{0}
	}

	var frames []*image.RGBA
	var lineIRE [SamplesPerLine]float64
	expectedLineLen := int(math.Round(float64(sampleRate) * 63.555e-6))

	for pair := 0; pair < len(fieldStarts); pair += 2 {
		img := image.NewRGBA(image.Rect(0, 0, HActiveLen, ActiveHeight))
		for field := 0; field < 2; field++ {
			if pair+field >= len(fieldStarts) {
				break
			}
			evStart := fieldStarts[pair+field]
			for rel := 0; rel < 240; rel++ {
				// Saltar las ~14 líneas de borrado vertical posteriores al fin de V-sync
				evIdx := evStart + 14 + rel
				if evIdx >= len(events) {
					break
				}
				ev := events[evIdx]
				if ev.IsVSync {
					break
				}
				lLen := ev.LineLen
				if lLen <= expectedLineLen/2 || lLen > expectedLineLen*2 {
					lLen = expectedLineLen
				}
				// Alinear el inicio de línea incluyendo el front porch previo al flanco de H-sync
				frontOffset := int(math.Round(float64(HFrontPorch) * float64(lLen) / float64(SamplesPerLine)))
				vsync.SampleResampledLine(cvbs, ev.StartSample-frontOffset, lLen, SamplesPerLine, cal, lineIRE[:])

				// Medir fase continua del colorburst (el PLL real)
				burstPhase, _, hasColor := vsync.MeasureBurstPhase(lineIRE[:], HBurstStart, HBurstLen)
				// NTSC burst nominal está a 180° (math.Pi) + phaseLine
				subcarrierPhase := burstPhase - math.Pi

				dstY := rel*2 + field
				if dstY >= ActiveHeight {
					continue
				}
				decodeActiveLine(lineIRE[:], dstY, subcarrierPhase, hasColor, crt, img)
			}
		}
		frames = append(frames, img)
	}
	return frames
}

func decodeActiveLine(lineIRE []float64, dstY int, subcarrierPhase float64, hasColor bool, crt CRTOptions, img *image.RGBA) {
	var yBuf [HActiveLen]float64
	var cBuf [HActiveLen]float64
	var iRaw [HActiveLen]float64
	var qRaw [HActiveLen]float64

	// Separación Luma / Chroma con filtro notch de 4 muestras (exacto a 4×f_sc)
	for x := 0; x < HActiveLen; x++ {
		var sum float64
		for k := -1; k <= 2; k++ {
			idx := x + k
			if idx < 0 {
				idx = 0
			} else if idx >= HActiveLen {
				idx = HActiveLen - 1
			}
			sum += lineIRE[HActiveStart+idx]
		}
		yIRE := sum * 0.25
		yBuf[x] = yIRE
		cBuf[x] = lineIRE[HActiveStart+x] - yIRE
	}

	if hasColor {
		for x := 0; x < HActiveLen; x++ {
			tx := float64(HActiveStart + x)
			ang := 0.5*math.Pi*tx + subcarrierPhase + phaseOffsetRad + crt.TintRad
			iRaw[x] = 2.0 * cBuf[x] * math.Cos(ang)
			qRaw[x] = 2.0 * cBuf[x] * math.Sin(ang)
		}
	}

	colorGain := crt.ColorGain
	if colorGain == 0 {
		colorGain = 1.0
	}
	scale := IREWhite - IREBlack
	scanMul := 1.0
	if crt.Scanlines && dstY%2 == 1 {
		scanMul = 0.72
	}
	ny := (float64(dstY)/float64(ActiveHeight))*2.0 - 1.0

	for x := 0; x < HActiveLen; x++ {
		var iNorm, qNorm float64
		if hasColor {
			var iSum, qSum float64
			for k := -1; k <= 2; k++ {
				idx := x + k
				if idx < 0 {
					idx = 0
				} else if idx >= HActiveLen {
					idx = HActiveLen - 1
				}
				iSum += iRaw[idx]
				qSum += qRaw[idx]
			}
			iNorm = ((iSum * 0.25) / scale) * colorGain
			qNorm = ((qSum * 0.25) / scale) * colorGain
		}
		yNorm := (yBuf[x] - IREBlack) / scale
		r, g, b := yiqToRGB(yNorm, iNorm, qNorm)

		mul := scanMul * crt.Brightness
		if crt.Vignette {
			nx := (float64(x)/float64(HActiveLen))*2.0 - 1.0
			rad2 := nx*nx + ny*ny
			v := 1.0 - 0.18*rad2*rad2
			if v < 0.45 {
				v = 0.45
			}
			mul *= v
		}
		r *= mul
		g *= mul
		b *= mul

		if crt.ApertureGrille {
			switch x % 3 {
			case 0:
				g *= 0.88
				b *= 0.88
			case 1:
				r *= 0.88
				b *= 0.88
			case 2:
				r *= 0.88
				g *= 0.88
			}
		}

		off := img.PixOffset(x, dstY)
		img.Pix[off+0] = uint8(clamp01(r) * 255.0)
		img.Pix[off+1] = uint8(clamp01(g) * 255.0)
		img.Pix[off+2] = uint8(clamp01(b) * 255.0)
		img.Pix[off+3] = 255
	}
}
