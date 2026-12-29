package events

import (
	"fmt"
	"time"

	log "github.com/sirupsen/logrus"
)

type LogHook struct {
	bus *Bus
}

func NewLogHook(bus *Bus) *LogHook {
	return &LogHook{bus: bus}
}

func (h *LogHook) Levels() []log.Level {
	return []log.Level{
		log.WarnLevel,
		log.ErrorLevel,
		log.FatalLevel,
		log.PanicLevel,
	}
}

func (h *LogHook) Fire(entry *log.Entry) error {
	if h.bus == nil {
		return nil
	}
	var fields map[string]any
	if len(entry.Data) > 0 {
		fields = make(map[string]any, len(entry.Data))
		for k, v := range entry.Data {
			switch val := v.(type) {
			case error:
				fields[k] = val.Error()
			case string, bool, int, int64, uint64, float64:
				fields[k] = val
			default:
				fields[k] = fmt.Sprint(val)
			}
		}
	}
	h.bus.PushLog(LogEntry{
		Timestamp: entry.Time.UTC().Format(time.RFC3339Nano),
		Level:     entry.Level.String(),
		Message:   entry.Message,
		Fields:    fields,
	})
	return nil
}
