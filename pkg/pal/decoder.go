package pal

import (
	"image"
	"math"

	"vaiz/pkg/ntsc"
	vsync "vaiz/pkg/sync"
)

func yuvToRGB(y, u, v float64) (r, g, b float64) {
	r = y + 1.140*v
	g = y - 0.395*u - 0.581*v
	b = y + 2.032*u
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

// DecodeFrame reconstruye un fotograma RGBA (922×576) desde una señal alineada
// de 625 líneas PAL-B/G.
func DecodeFrame(cvbs []int16, frameIndex int, crt ntsc.CRTOptions) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, HActiveLen, ActiveHeight))
	expectedLen := LinesPerFrame * SamplesPerLine
	if len(cvbs) < expectedLen {
		return img
	}

	lineOffset := frameIndex * LinesPerFrame
	var lineIRE [SamplesPerLine]float64

	samplePtr := 0
	for field := 0; field < 2; field++ {
		fieldLines := 312
		if field == 1 {
			fieldLines = 313
		}
		for fline := 0; fline < fieldLines; fline++ {
			absLine := lineOffset + fline
			if field == 1 {
				absLine += 312
			}
			for x := 0; x < SamplesPerLine; x++ {
				lineIRE[x] = PCMToIRE(cvbs[samplePtr+x])
			}
			samplePtr += SamplesPerLine

			if fline < 23 {
				continue
			}
			dstY := (fline-23)*2 + field
			if dstY >= ActiveHeight {
				continue
			}

			vSign := 1.0
			if absLine%2 == 1 {
				vSign = -1.0
			}
			burstPhase, _, hasColor := vsync.MeasureBurstPhase(lineIRE[:], HBurstStart, HBurstLen)
			// En PAL el burst oscila entre +135° (+V) y -135° (-V)
			if hasColor {
				if math.Sin(burstPhase) < 0 {
					vSign = -1.0
				} else {
					vSign = 1.0
				}
			}
			subcarrierPhase := 0.0
			if hasColor {
				subcarrierPhase = burstPhase - (3.0 * math.Pi / 4.0 * vSign)
			}
			decodeActiveLine(lineIRE[:], dstY, vSign, subcarrierPhase, hasColor, crt, img)
		}
	}
	return img
}

// DecodeRealCapture decodifica una grabación real de un cable RCA amarillo PAL-B/G
// (cualquier punto de inicio, nivel DC/ganancia o frecuencia de muestreo) usando
// H/V-Sync real, auto-calibración IRE y enganche de fase sobre el swinging burst.
func DecodeRealCapture(cvbs []int16, sampleRate uint32, crt ntsc.CRTOptions) []*image.RGBA {
	cal := vsync.Calibrate(cvbs, sampleRate, IRESync)
	events := vsync.DetectLines(cvbs, sampleRate, cal)
	if len(events) < 250 {
		return []*image.RGBA{DecodeFrame(cvbs, 0, crt)}
	}

	fieldStarts := vsync.FindFieldStarts(events)
	if len(fieldStarts) == 0 {
		fieldStarts = []int{0}
	}

	var frames []*image.RGBA
	var lineIRE [SamplesPerLine]float64
	expectedLineLen := int(math.Round(float64(sampleRate) * 64.0e-6))

	for pair := 0; pair < len(fieldStarts); pair += 2 {
		img := image.NewRGBA(image.Rect(0, 0, HActiveLen, ActiveHeight))
		for field := 0; field < 2; field++ {
			if pair+field >= len(fieldStarts) {
				break
			}
			evStart := fieldStarts[pair+field]
			for rel := 0; rel < 288; rel++ {
				// Saltar líneas de borrado vertical posteriores al fin de V-sync
				evIdx := evStart + 16 + rel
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
				frontOffset := int(math.Round(float64(HFrontPorch) * float64(lLen) / float64(SamplesPerLine)))
				vsync.SampleResampledLine(cvbs, ev.StartSample-frontOffset, lLen, SamplesPerLine, cal, lineIRE[:])

				vSign := 1.0
				if rel%2 == 1 {
					vSign = -1.0
				}
				burstPhase, _, hasColor := vsync.MeasureBurstPhase(lineIRE[:], HBurstStart, HBurstLen)
				subcarrierPhase := 0.0
				if hasColor {
					if math.Sin(burstPhase) < 0 {
						vSign = -1.0
					} else {
						vSign = 1.0
					}
					subcarrierPhase = burstPhase - (3.0 * math.Pi / 4.0 * vSign)
				}

				dstY := rel*2 + field
				if dstY >= ActiveHeight {
					continue
				}
				decodeActiveLine(lineIRE[:], dstY, vSign, subcarrierPhase, hasColor, crt, img)
			}
		}
		frames = append(frames, img)
	}
	return frames
}

func decodeActiveLine(lineIRE []float64, dstY int, vSign float64, subcarrierPhase float64, hasColor bool, crt ntsc.CRTOptions, img *image.RGBA) {
	var yBuf [HActiveLen]float64
	var cBuf [HActiveLen]float64
	var uRaw [HActiveLen]float64
	var vRaw [HActiveLen]float64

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
			ang := 0.5*math.Pi*float64(HActiveStart+x) + subcarrierPhase + crt.TintRad
			uRaw[x] = 2.0 * cBuf[x] * math.Sin(ang)
			vRaw[x] = 2.0 * vSign * cBuf[x] * math.Cos(ang)
		}
	}

	colorGain := crt.ColorGain
	if colorGain == 0 {
		colorGain = 1.0
	}
	scanMul := 1.0
	if crt.Scanlines && dstY%2 == 1 {
		scanMul = 0.72
	}
	ny := (float64(dstY)/float64(ActiveHeight))*2.0 - 1.0

	for x := 0; x < HActiveLen; x++ {
		var uNorm, vNorm float64
		if hasColor {
			var uSum, vSum float64
			for k := -1; k <= 2; k++ {
				idx := x + k
				if idx < 0 {
					idx = 0
				} else if idx >= HActiveLen {
					idx = HActiveLen - 1
				}
				uSum += uRaw[idx]
				vSum += vRaw[idx]
			}
			uNorm = ((uSum * 0.25) / IREWhite) * colorGain
			vNorm = ((vSum * 0.25) / IREWhite) * colorGain
		}
		yNorm := yBuf[x] / IREWhite
		r, g, b := yuvToRGB(yNorm, uNorm, vNorm)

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
