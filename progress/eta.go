package progress

import (
	"math"
	"time"
)

const (
	ewmaAlpha      = 0.2
	minKnownSample = 5
	minDeepSample  = 2
)

// Estimator tracks separate EWMA throughput rates for known (hash-compare)
// files and deep-checked (ffprobe/ffmpeg) files so ETAs remain accurate even
// when a library mixes fast cache hits with slow decodes.
type Estimator struct {
	knownSamples  int
	knownFilesSec float64

	deepSamples  int
	deepBytesSec float64
	deepFilesSec float64
}

func (e *Estimator) RecordKnown(d time.Duration) {
	sec := d.Seconds()
	if sec < 0.0005 {
		sec = 0.0005
	}
	rate := 1.0 / sec
	if e.knownSamples == 0 {
		e.knownFilesSec = rate
	} else {
		e.knownFilesSec = ewmaAlpha*rate + (1-ewmaAlpha)*e.knownFilesSec
	}
	e.knownSamples++
}

func (e *Estimator) RecordDeep(bytes int64, d time.Duration) {
	sec := d.Seconds()
	if sec < 0.001 {
		sec = 0.001
	}
	fileRate := 1.0 / sec
	if e.deepSamples == 0 {
		e.deepFilesSec = fileRate
		if bytes > 0 {
			e.deepBytesSec = float64(bytes) / sec
		}
	} else {
		e.deepFilesSec = ewmaAlpha*fileRate + (1-ewmaAlpha)*e.deepFilesSec
		if bytes > 0 {
			byteRate := float64(bytes) / sec
			if e.deepBytesSec == 0 {
				e.deepBytesSec = byteRate
			} else {
				e.deepBytesSec = ewmaAlpha*byteRate + (1-ewmaAlpha)*e.deepBytesSec
			}
		}
	}
	e.deepSamples++
}

// EstimateSeconds returns the estimated remaining time in seconds, or nil if
// insufficient samples exist for the remaining work classes.
func (e *Estimator) EstimateSeconds(remKnown int64, remDeepFiles int64, remDeepBytes int64) *int64 {
	if remKnown <= 0 && remDeepFiles <= 0 {
		zero := int64(0)
		return &zero
	}

	var total float64
	if remKnown > 0 {
		if e.knownSamples < minKnownSample || e.knownFilesSec <= 0 {
			return nil
		}
		total += float64(remKnown) / e.knownFilesSec
	}

	if remDeepFiles > 0 {
		if e.deepSamples < minDeepSample {
			return nil
		}
		if remDeepBytes > 0 && e.deepBytesSec > 0 {
			total += float64(remDeepBytes) / e.deepBytesSec
		} else if e.deepFilesSec > 0 {
			total += float64(remDeepFiles) / e.deepFilesSec
		} else {
			return nil
		}
	}

	if math.IsNaN(total) || math.IsInf(total, 0) || total < 0 {
		return nil
	}
	sec := int64(math.Round(total))
	return &sec
}
