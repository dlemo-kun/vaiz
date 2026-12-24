package ntsc

import (
	"image"
	"math"
)

// Parámetros exactos NTSC-M (RS-170A) muestreados a 4 × f_sc.
const (
	ColorSubcarrierHz = 315_000_000.0 / 88.0 // 3,579,545.4545... Hz
	SampleRateHz      = 14_318_182           // 4 × f_sc
	SamplesPerLine    = 910                  // 227.5 ciclos/línea × 4 muestras/ciclo
	LinesPerFrame     = 525                  // 262 (campo par) + 263 (campo impar)
	ActiveHeight      = 480
	FPS               = 30000.0 / 1001.0 // 29.97 fps

	HFrontPorch  = 21
	HSyncWidth   = 67
	HBackPorch   = 67
	HBurstStart  = HFrontPorch + HSyncWidth + 8
	HBurstLen    = 36 // 9 ciclos × 4 muestras/ciclo
	HActiveStart = HFrontPorch + HSyncWidth + HBackPorch
	HActiveLen   = SamplesPerLine - HActiveStart // 755 muestras

	IRESync  = -40.0
	IREBlank = 0.0
	IREBlack = 7.5
	IREWhite = 100.0

	phaseOffsetRad = 33.0 * math.Pi / 180.0
)

// IREToPCM convierte un nivel IRE NTSC a int16 con margen hasta +140 IRE.
// -40 IRE -> -24000, 0 IRE -> -12000, +100 IRE -> +18000.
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

// PCMToIRE realiza la conversión inversa de int16 a nivel IRE.
func PCMToIRE(pcm int16) float64 {
	return (float64(pcm) + 12000.0) / 300.0
}

func rgbToYIQ(r, g, b float64) (y, i, q float64) {
	y = 0.299*r + 0.587*g + 0.114*b
	i = 0.5959*r - 0.2746*g - 0.3213*b
	q = 0.2115*r - 0.5227*g + 0.3112*b
	return
}

// EncodeFrame convierte una imagen RGB/RGBA cualquiera en un fotograma NTSC-M
// entrelazado de 525 líneas (477,750 muestras int16 a 14,318,182 Hz).
func EncodeFrame(img image.Image, frameIndex int) []int16 {
	totalSamples := LinesPerFrame * SamplesPerLine
	out := make([]int16, totalSamples)
	bounds := img.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()

	// Rellenar con nivel de borrado (0 IRE)
	blankPCM := IREToPCM(IREBlank)
	syncPCM := IREToPCM(IRESync)
	for k := range out {
		out[k] = blankPCM
	}

	lineOffset := frameIndex * LinesPerFrame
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
			linePhase := math.Pi * float64(absLine%2)
			base := out[samplePtr : samplePtr+SamplesPerLine]

			switch {
			case fline < 3 || (fline >= 9 && fline < 12):
				// Pulsos de pre/post-ecualización (doble frecuencia)
				for x := 0; x < 33; x++ {
					base[x] = syncPCM
				}
				for x := 455; x < 488; x++ {
					base[x] = syncPCM
				}

			case fline >= 3 && fline < 6:
				// Pulsos de sincronismo vertical (serración V-sync)
				for x := 0; x < 388; x++ {
					base[x] = syncPCM
				}
				for x := 455; x < 843; x++ {
					base[x] = syncPCM
				}

			default:
				// Pulso de sincronismo horizontal normal (-40 IRE)
				for x := HFrontPorch; x < HFrontPorch+HSyncWidth; x++ {
					base[x] = syncPCM
				}
				// Salva de color (colorburst): 9 ciclos de 3.579545 MHz a ±20 IRE (-180°)
				for x := HBurstStart; x < HBurstStart+HBurstLen; x++ {
					ang := 0.5*math.Pi*float64(x) + linePhase + math.Pi
					base[x] = IREToPCM(20.0 * math.Sin(ang))
				}

				if fline < 21 {
					samplePtr += SamplesPerLine
					continue
				}

				// Línea activa entrelazada
				dstY := (fline-21)*2 + field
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

					y, iCh, qCh := rgbToYIQ(r, g, b)
					tx := float64(HActiveStart + x)
					ang := 0.5*math.Pi*tx + linePhase + phaseOffsetRad

					lumaIRE := IREBlack + y*(IREWhite-IREBlack)
					chromaIRE := (IREWhite - IREBlack) * (iCh*math.Cos(ang) + qCh*math.Sin(ang))
					base[HActiveStart+x] = IREToPCM(lumaIRE + chromaIRE)
				}
			}
			samplePtr += SamplesPerLine
		}
	}
	return out
}
