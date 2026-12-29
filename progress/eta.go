package progress

import (
	"math"
	"time"
)

const (
	ewmaAlpha      = 0.2
	minKnownSample = 5
	minDeepSample  = 5
)

// Estimator tracks separate EWMA seconds-per-unit metrics for known
// (hash-compare) files and deep-checked (ffprobe/ffmpeg) files. Storing
// seconds-per-unit instead of units-per-second keeps averages linear and avoids
// tiny-file spikes skewing the ETA.
type Estimator struct {
	knownSamples    int
	knownSecPerFile float64

	deepSamples     int
	deepSecPerFile  float64
	deepByteSamples int
	deepSecPerByte  float64
}

func (e *Estimator) RecordKnown(d time.Duration) {
	sec := d.Seconds()
	if sec < 0.0005 {
		sec = 0.0005
	}
	if e.knownSamples == 0 {
		e.knownSecPerFile = sec
	} else {
		e.knownSecPerFile = ewmaAlpha*sec + (1-ewmaAlpha)*e.knownSecPerFile
	}
	e.knownSamples++
}

func (e *Estimator) RecordDeep(bytes int64, d time.Duration) {
	sec := d.Seconds()
	if sec < 0.001 {
		sec = 0.001
	}
	if e.deepSamples == 0 {
		e.deepSecPerFile = sec
	} else {
		e.deepSecPerFile = ewmaAlpha*sec + (1-ewmaAlpha)*e.deepSecPerFile
	}
	e.deepSamples++

	if bytes > 0 {
		spb := sec / float64(bytes)
		if e.deepByteSamples == 0 {
			e.deepSecPerByte = spb
		} else {
			e.deepSecPerByte = ewmaAlpha*spb + (1-ewmaAlpha)*e.deepSecPerByte
		}
		e.deepByteSamples++
	}
}

// EstimateSeconds returns the estimated remaining wall-clock time in seconds,
// or nil if insufficient samples exist for the remaining work classes.
// useByteRate should be true only when decode time scales with file size
// (i.e. ffmpeg-full); for ffprobe and ffmpeg-quick it uses per-file duration.
func (e *Estimator) EstimateSeconds(remKnown int64, remDeepFiles int64, remDeepBytes int64, workers int, useByteRate bool) *int64 {
	if remKnown <= 0 && remDeepFiles <= 0 {
		zero := int64(0)
		return &zero
	}
	if workers < 1 {
		workers = 1
	}

	var total float64
	if remKnown > 0 {
		if e.knownSamples < minKnownSample || e.knownSecPerFile <= 0 {
			return nil
		}
		total += float64(remKnown) * e.knownSecPerFile
	}

	if remDeepFiles > 0 {
		if e.deepSamples < minDeepSample {
			return nil
		}
		if useByteRate && remDeepBytes > 0 && e.deepByteSamples >= minDeepSample && e.deepSecPerByte > 0 {
			total += float64(remDeepBytes) * e.deepSecPerByte
		} else if e.deepSecPerFile > 0 {
			total += float64(remDeepFiles) * e.deepSecPerFile
		} else {
			return nil
		}
	}

	total /= float64(workers)
	if math.IsNaN(total) || math.IsInf(total, 0) || total < 0 {
		return nil
	}
	sec := int64(math.Round(total))
	return &sec
}
