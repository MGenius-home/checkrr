package check

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"gopkg.in/vansante/go-ffprobe.v2"
)

// ffmpegWindow is the part of a file we want ffmpeg to decode. 0 seconds means all of it.
type ffmpegWindow struct {
	start   float64
	seconds int64
	measure bool // keep track of how much ffmpeg decoded
}

type quickResult struct {
	reason  string
	start   float64
	suspect bool // we had to seek to find this, so we can't be sure the file is bad
	whole   bool // we ended up decoding the entire file
}

// quickWindows spreads the windows out evenly from the start of the file to the end.
func quickWindows(duration int64, seconds int64, count int64) []ffmpegWindow {
	// Without a duration we have no idea where to seek to, so just check the start.
	if count <= 1 || duration <= 0 || seconds <= 0 {
		return []ffmpegWindow{{seconds: seconds}}
	}
	// Short file. The windows would overlap, so we might as well decode the whole thing.
	if count >= (duration+seconds-1)/seconds {
		return []ffmpegWindow{{}}
	}

	windows := make([]ffmpegWindow, 0, count)
	for i := int64(0); i < count; i++ {
		start := float64(i*(duration-seconds)) / float64(count-1)
		windows = append(windows, ffmpegWindow{start: start, seconds: seconds, measure: start > 0})
	}
	return windows
}

// quickCheck runs the ffmpeg quick checks and stops at the first problem it finds.
// knownDuration avoids running ffprobe a second time when duration was already probed.
func (c *Checkrr) quickCheck(
	ctx context.Context,
	path string,
	knownDuration int64,
	onWindow func(index, total int, start float64, whole bool),
	onDecode func(decoded float64, speed string, windowIndex, windowTotal int, window ffmpegWindow),
) (quickResult, error) {
	duration := knownDuration
	if c.ffMpegQuickWindows > 1 && duration <= 0 {
		duration = probeRuntime(ctx, path)
	}

	windows := quickWindows(duration, c.ffMpegQuickSeconds, c.ffMpegQuickWindows)
	whole := windows[0].seconds == 0
	for i, window := range windows {
		if ctx.Err() != nil {
			return quickResult{}, ctx.Err()
		}
		if onWindow != nil {
			onWindow(i+1, len(windows), window.start, whole)
		}
		var progressCb func(decoded float64, speed string)
		if onDecode != nil {
			idx := i + 1
			win := window
			progressCb = func(decoded float64, speed string) {
				onDecode(decoded, speed, idx, len(windows), win)
			}
		}
		reason, _, err := c.ffmpegCheck(ctx, path, window, "ffmpeg-quick", progressCb)
		if err != nil {
			return quickResult{}, err
		}
		if reason != "" {
			return quickResult{reason: reason, start: window.start, suspect: window.start > 0, whole: whole}, nil
		}
	}
	return quickResult{whole: whole}, nil
}

// decodedSeconds reads how far ffmpeg got from the output of -progress.
func decodedSeconds(progress string) float64 {
	var decoded float64
	for _, line := range strings.Split(progress, "\n") {
		value, found := parseOutTimeMicros(line)
		if !found {
			continue
		}
		decoded = math.Max(decoded, value)
	}
	return decoded
}

func parseOutTimeMicros(line string) (float64, bool) {
	// Yes, out_time_ms is really microseconds. out_time_us doesn't exist in older versions.
	value, found := strings.CutPrefix(strings.TrimSpace(line), "out_time_ms=")
	if !found {
		return 0, false
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return float64(n) / 1e6, true
}

func parseSpeed(line string) (string, bool) {
	value, found := strings.CutPrefix(strings.TrimSpace(line), "speed=")
	if !found {
		return "", false
	}
	v := strings.TrimSpace(value)
	if v == "" || v == "N/A" {
		return "", false
	}
	return v, true
}

// decodedShort compares how much of the file we decoded to how long it says it is. ffmpeg
// doesn't always consider a cut off file to be an error, but the time won't add up.
func (c *Checkrr) decodedShort(ctx context.Context, path string, decoded float64, knownStated float64) string {
	stated := knownStated
	if stated <= 0 {
		stated = statedRuntime(ctx, path)
	}
	if stated <= 0 || decoded >= stated*0.95 {
		return ""
	}
	return c.localize("CheckFFmpegDecodedShort", map[string]any{
		"Decoded": formatTimecode(decoded),
		"Stated":  formatTimecode(stated),
	}, fmt.Sprintf("only %s of %s could be decoded", formatTimecode(decoded), formatTimecode(stated)))
}

// statedRuntime is how long the audio and video claim to be, or 0 if we can't tell. The
// runtime of the file itself includes subtitles, and those can run longer than the video.
func statedRuntime(ctx context.Context, path string) float64 {
	probeCtx, cancel := context.WithTimeout(ctx, ffprobeTimeout)
	defer cancel()
	data, err := ffprobe.ProbeURL(probeCtx, path)
	if err != nil || data == nil || data.Format == nil {
		return 0
	}
	return statedRuntimeFromData(data)
}

func statedRuntimeFromData(data *ffprobe.ProbeData) float64 {
	if data == nil || data.Format == nil {
		return 0
	}
	var longest float64
	for _, stream := range data.Streams {
		if stream == nil {
			continue
		}
		// Cover art counts as a video stream.
		if stream.Disposition.AttachedPic == 1 {
			continue
		}
		if stream.CodecType == "video" || stream.CodecType == "audio" {
			longest = math.Max(longest, streamRuntime(stream))
		}
	}
	if longest == 0 {
		return data.Format.DurationSeconds
	}
	if data.Format.DurationSeconds > 0 {
		return math.Min(longest, data.Format.DurationSeconds)
	}
	return longest
}

func streamRuntime(stream *ffprobe.Stream) float64 {
	if seconds, err := strconv.ParseFloat(stream.Duration, 64); err == nil {
		return seconds
	}
	// mkv keeps it in a tag instead, and some versions of mkvmerge add the language to the name.
	for name, value := range stream.TagList {
		if !strings.HasPrefix(strings.ToUpper(name), "DURATION") {
			continue
		}
		var hours, minutes, seconds float64
		if n, _ := fmt.Sscanf(fmt.Sprint(value), "%f:%f:%f", &hours, &minutes, &seconds); n == 3 {
			return hours*3600 + minutes*60 + seconds
		}
	}
	return 0
}

func formatTimecode(seconds float64) string {
	if seconds < 0 {
		seconds = 0
	}
	s := int64(seconds)
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}
