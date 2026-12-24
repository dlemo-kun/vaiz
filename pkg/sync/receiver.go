package sync

import (
	"math"
	"sort"
)

// Calibration describe la ganancia y el offset necesarios para convertir
// muestras crudas de cualquier ADC/capturadora a niveles IRE reales.
type Calibration struct {
	SyncTipRaw  float64
	BlankingRaw float64
	SyncIRE     float64 // -40.0 (NTSC) o -42.857 (PAL)
	Scale       float64 // IRE por unidad cruda
}

// RawToIRE convierte una muestra int16 cruda a IRE usando la calibración detectada.
func (c Calibration) RawToIRE(v float64) float64 {
	return (v - c.BlankingRaw) * c.Scale
}

// Calibrate analiza un bloque de muestras crudas de un cable amarillo real
// y estima automáticamente el nivel de sync tip y el nivel de borrado (blanking/porch).
func Calibrate(samples []int16, sampleRate uint32, syncIRE float64) Calibration {
	if len(samples) == 0 {
		return Calibration{SyncIRE: syncIRE, Scale: 1.0 / 300.0, BlankingRaw: -12000}
	}

	// Submuestrear hasta ~200,000 muestras para estimar percentiles rápido
	step := len(samples) / 200000
	if step < 1 {
		step = 1
	}
	sub := make([]float64, 0, len(samples)/step+1)
	for i := 0; i < len(samples); i += step {
		sub = append(sub, float64(samples[i]))
	}
	sort.Float64s(sub)

	// Punta de sync ≈ percentil 1.5 (resiste picos aislados de ruido)
	pSync := sub[int(float64(len(sub)-1)*0.015)]
	// Nivel de negro/borrado aproximado ≈ percentil 12 (si la imagen es mayormente activa)
	pHigh := sub[int(float64(len(sub)-1)*0.95)]
	threshold := pSync + 0.25*(pHigh-pSync)
	if threshold <= pSync {
		threshold = pSync + 1.0
	}

	// Refinar blanking promediando el back porch tras los flancos de subida de sync
	minPulse := int(float64(sampleRate) * 1.5e-6)
	porchOffset := int(float64(sampleRate) * 0.4e-6)
	porchLen := int(float64(sampleRate) * 0.8e-6)
	if porchLen < 4 {
		porchLen = 4
	}

	var porchSum float64
	var porchCount int
	inSync := false
	syncStart := 0
	for i := 0; i < len(samples)-porchOffset-porchLen && porchCount < 20000; i++ {
		v := float64(samples[i])
		if !inSync && v < threshold {
			inSync = true
			syncStart = i
		} else if inSync && v >= threshold {
			if i-syncStart >= minPulse {
				p0 := i + porchOffset
				for j := p0; j < p0+porchLen; j++ {
					porchSum += float64(samples[j])
					porchCount++
				}
			}
			inSync = false
		}
	}

	blanking := sub[int(float64(len(sub)-1)*0.12)]
	if porchCount > 100 {
		blanking = porchSum / float64(porchCount)
	}

	denom := blanking - pSync
	if denom < 10.0 {
		// Fallback a calibración estándar VAIZ
		return Calibration{
			SyncTipRaw:  -24000,
			BlankingRaw: -12000,
			SyncIRE:     syncIRE,
			Scale:       1.0 / 300.0,
		}
	}

	return Calibration{
		SyncTipRaw:  pSync,
		BlankingRaw: blanking,
		SyncIRE:     syncIRE,
		Scale:       math.Abs(syncIRE) / denom,
	}
}

// LineEvent describe una línea de barrido detectada en una señal real.
type LineEvent struct {
	StartSample int     // Índice del flanco de bajada de H-Sync
	SyncWidthUS float64 // Ancho del pulso de sync en microsegundos
	LineLen     int     // Distancia en muestras hasta el siguiente H-Sync
	IsVSync     bool    // Verdadero si es un pulso de sincronismo vertical (serración)
}

// DetectLines detecta pulsos reales de sincronismo horizontal y vertical con histéresis.
func DetectLines(samples []int16, sampleRate uint32, cal Calibration) []LineEvent {
	if len(samples) == 0 || sampleRate == 0 {
		return nil
	}
	sr := float64(sampleRate)
	threshDown := cal.SyncIRE * 0.55 // p. ej. -22 IRE
	threshUp := cal.SyncIRE * 0.35   // histéresis: -14 IRE
	minRefractory := int(sr * 20e-6) // evita disparar doble en una misma línea

	var events []LineEvent
	inSync := false
	syncStart := 0
	lastStart := -minRefractory

	for i := 0; i < len(samples); i++ {
		ire := cal.RawToIRE(float64(samples[i]))
		if !inSync && ire < threshDown {
			if i-lastStart >= minRefractory || i-syncStart > int(sr*2e-6) {
				inSync = true
				syncStart = i
			}
		} else if inSync && ire > threshUp {
			widthUS := float64(i-syncStart) / sr * 1e6
			inSync = false
			if widthUS >= 1.5 {
				isVSync := widthUS >= 12.0
				// Guardar solo pulsos H-sync normales o inicio de V-sync
				if isVSync || (widthUS >= 3.2 && widthUS <= 7.5 && syncStart-lastStart >= int(sr*50e-6)) {
					if len(events) > 0 {
						events[len(events)-1].LineLen = syncStart - events[len(events)-1].StartSample
					}
					events = append(events, LineEvent{
						StartSample: syncStart,
						SyncWidthUS: widthUS,
						IsVSync:     isVSync,
					})
					lastStart = syncStart
				}
			}
		}
	}
	if len(events) > 0 && events[len(events)-1].LineLen == 0 {
		events[len(events)-1].LineLen = len(samples) - events[len(events)-1].StartSample
	}
	return events
}

// FindFieldStarts devuelve los índices en `events` donde comienza cada campo de vídeo
// tras un bloque de pulsos V-sync.
func FindFieldStarts(events []LineEvent) []int {
	var starts []int
	inVSync := false
	for i, ev := range events {
		if ev.IsVSync {
			inVSync = true
		} else if inVSync && !ev.IsVSync {
			starts = append(starts, i)
			inVSync = false
		}
	}
	return starts
}

// SampleResampledLine lee y remuestrea una línea de entrada (desde syncStart)
// a `dstLen` muestras equivalentes a 4 × f_sc usando interpolación lineal.
func SampleResampledLine(samples []int16, syncStart int, lineLen int, dstLen int, cal Calibration, dst []float64) {
	if lineLen <= 0 || len(samples) == 0 {
		for i := range dstLen {
			dst[i] = 0
		}
		return
	}
	scale := float64(lineLen) / float64(dstLen)
	maxIdx := len(samples) - 1
	for i := 0; i < dstLen; i++ {
		pos := float64(syncStart) + float64(i)*scale
		if pos < 0 {
			pos = 0
		}
		i0 := int(pos)
		if i0 >= maxIdx {
			dst[i] = cal.RawToIRE(float64(samples[maxIdx]))
			continue
		}
		frac := pos - float64(i0)
		v0 := cal.RawToIRE(float64(samples[i0]))
		v1 := cal.RawToIRE(float64(samples[i0+1]))
		dst[i] = v0 + (v1-v0)*frac
	}
}

// MeasureBurstPhase estima la fase continua (radianes) y amplitud del colorburst
// usando correlación en cuadratura. Si la amplitud es muy baja (vídeo en B/N),
// ok es false para activar el "color killer" igual que un televisor real.
func MeasureBurstPhase(lineIRE []float64, burstStart, burstLen int) (phase float64, amp float64, ok bool) {
	if burstStart+burstLen > len(lineIRE) || burstLen < 8 {
		return 0, 0, false
	}
	// Quitar posible componente DC residual dentro de la ventana del burst
	var mean float64
	for x := burstStart; x < burstStart+burstLen; x++ {
		mean += lineIRE[x]
	}
	mean /= float64(burstLen)

	var sinAcc, cosAcc float64
	for x := burstStart; x < burstStart+burstLen; x++ {
		v := lineIRE[x] - mean
		ang := 0.5 * math.Pi * float64(x)
		sinAcc += v * math.Sin(ang)
		cosAcc += v * math.Cos(ang)
	}
	norm := 2.0 / float64(burstLen)
	sinAcc *= norm
	cosAcc *= norm
	amp = math.Hypot(sinAcc, cosAcc)
	// Color killer si no hay salva de color suficiente (< 6 IRE)
	if amp < 6.0 {
		return 0, amp, false
	}
	// Para señal A*sin(w*x + phi) = A*(sin(w*x)cos(phi) + cos(w*x)sin(phi))
	phase = math.Atan2(cosAcc, sinAcc)
	return phase, amp, true
}
