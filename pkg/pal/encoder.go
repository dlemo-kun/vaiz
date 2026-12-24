package pal

import (
	"image"
	"math"
)

// Parámetros PAL-B/G (ITU-R BT.470) muestreados exactamente a 4 × f_sc.
const (
	ColorSubcarrierHz = 4_433_618.75 // 4.43361875 MHz
	SampleRateHz      = 17_734_475   // 4 × f_sc
	SamplesPerLine    = 1135         // 64 µs por línea
	LinesPerFrame     = 625          // 312 (campo 0) + 313 (campo 1)
	ActiveHeight      = 576          // 288 líneas visibles por campo
	FPS               = 25.0

	HFrontPorch  = 27
	HSyncWidth   = 83
	HBackPorch   = 103
	HBurstStart  = HFrontPorch + HSyncWidth + 16
	HBurstLen    = 40 // 10 ciclos × 4 muestras/ciclo
	HActiveStart = HFrontPorch + HSyncWidth + HBackPorch
	HActiveLen   = SamplesPerLine - HActiveStart // 922 muestras (~52 µs)

	// PAL no usa pedestal de 7.5 IRE: negro = 0 IRE, blanco = +100 IRE, sync ≈ -42.86 IRE (0.3V / 0.7V).
	IRESync  = -42.857
	IREBlank = 0.0
	IREBlack = 0.0
	IREWhite = 100.0
)

// IREToPCM convierte un nivel IRE PAL a int16 con margen hasta +140 IRE.
// -42.86 IRE -> -24857, 0 IRE -> -12000, +100 IRE -> +18000.
func IREToPCM(ire float64) int16 {
	v := math.Round(ire*300.0 - 12000.0)
	if v < -32768 {
		return -32768
	}
	if v > 32767 {
		return 32767
	}
	return int16(v)
}

// PCMToIRE realiza la conversión inversa de int16 a nivel IRE PAL.
func PCMToIRE(pcm int16) float64 {
	return (float64(pcm) + 12000.0) / 300.0
}

func rgbToYUV(r, g, b float64) (y, u, v float64) {
	y = 0.299*r + 0.587*g + 0.114*b
	u = 0.492 * (b - y)
	v = 0.877 * (r - y)
	return
}

// EncodeFrame convierte una imagen RGB/RGBA en un fotograma PAL-B/G entrelazado
// de 625 líneas (709,375 muestras int16 a 17,734,475 Hz) con alternancia de fase ±V.
func EncodeFrame(img image.Image, frameIndex int) []int16 {
	totalSamples := LinesPerFrame * SamplesPerLine
	out := make([]int16, totalSamples)
	bounds := img.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()

	blankPCM := IREToPCM(IREBlank)
	syncPCM := IREToPCM(IRESync)
	for k := range out {
		out[k] = blankPCM
	}

	lineOffset := frameIndex * LinesPerFrame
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
			// Alternancia de fase PAL: +1 en líneas pares, -1 en impares.
			vSign := 1.0
			if absLine%2 == 1 {
				vSign = -1.0
			}
			base := out[samplePtr : samplePtr+SamplesPerLine]

			switch {
			case fline < 3 || (fline >= 8 && fline < 11):
				// Pulsos de pre/post-ecualización (doble frecuencia horizontal)
				for x := 0; x < 41; x++ {
					base[x] = syncPCM
				}
				for x := 567; x < 608; x++ {
					base[x] = syncPCM
				}

			case fline >= 3 && fline < 6:
				// Pulsos de sincronismo vertical (serración V-sync)
				for x := 0; x < 484; x++ {
					base[x] = syncPCM
				}
				for x := 567; x < 1051; x++ {
					base[x] = syncPCM
				}

			default:
				// Pulso de sincronismo horizontal normal (-42.86 IRE)
				for x := HFrontPorch; x < HFrontPorch+HSyncWidth; x++ {
					base[x] = syncPCM
				}

				// Salva de color PAL (swinging burst): 10 ciclos a 4.43361875 MHz, ±135°
				burstPhase := 3.0 * math.Pi / 4.0 * vSign
				for x := HBurstStart; x < HBurstStart+HBurstLen; x++ {
					ang := 0.5*math.Pi*float64(x) + burstPhase
					base[x] = IREToPCM(21.4 * math.Sin(ang))
				}

				if fline < 23 {
					samplePtr += SamplesPerLine
					continue
				}

				// Línea activa entrelazada (576 líneas totales: 288 por campo)
				dstY := (fline-23)*2 + field
				if dstY >= ActiveHeight {
					samplePtr += SamplesPerLine
					continue
				}
				sy := bounds.Min.Y + (dstY*srcH)/ActiveHeight

				for x := 0; x < HActiveLen; x++ {
					sx := bounds.Min.X + (x*srcW)/HActiveLen
					r16, g16, b16, _ := img.At(sx, sy).RGBA()
					r := float64(r16) / 65535.0
					g := float64(g16) / 65535.0
					b := float64(b16) / 65535.0

					y, u, v := rgbToYUV(r, g, b)
					ang := 0.5 * math.Pi * float64(HActiveStart+x)
					lumaIRE := y * IREWhite
					chromaIRE := IREWhite * (u*math.Sin(ang) + vSign*v*math.Cos(ang))
					base[HActiveStart+x] = IREToPCM(lumaIRE + chromaIRE)
				}
			}
			samplePtr += SamplesPerLine
		}
	}
	return out
}
