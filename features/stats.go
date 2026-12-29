package features

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/aetaric/checkrr/logging"
	"github.com/aetaric/checkrr/store"
	influxdb2 "github.com/influxdata/influxdb-client-go/v2"
	"github.com/influxdata/influxdb-client-go/v2/api"
	"github.com/jedib0t/go-pretty/v6/table"
	"github.com/knadh/koanf/v2"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	log "github.com/sirupsen/logrus"
)

// Stats handles optional external telemetry sinks (InfluxDB, Splunk) and the
// end-of-run summary table. Primary persistence lives in the SQLite store.
type Stats struct {
	influxdb1         influxdb2.Client `json:"-"`
	writeAPI1         api.WriteAPI     `json:"-"`
	influxdb2         influxdb2.Client `json:"-"`
	writeAPI2         api.WriteAPI     `json:"-"`
	config            *koanf.Koanf     `json:"-"`
	Log               logging.Log      `json:"-"`
	splunk            Splunk           `json:"-"`
	splunkConfigured  bool             `json:"-"`
	pending           sync.WaitGroup   `json:"-"`
	SonarrSubmissions uint64           `json:"sonarrSubmissions"`
	RadarrSubmissions uint64           `json:"radarrSubmissions"`
	LidarrSubmissions uint64           `json:"lidarrSubmissions"`
	FilesChecked      uint64           `json:"filesChecked"`
	HashMatches       uint64           `json:"hashMatches"`
	HashMismatches    uint64           `json:"hashMismatches"`
	VideoFiles        uint64           `json:"videoFiles"`
	AudioFiles        uint64           `json:"audioFiles"`
	UnknownFileCount  uint64           `json:"unknownFileCount"`
	NonVideo          uint64           `json:"nonVideo"`
	Corrupt           uint64           `json:"corrupt"`
	Suspect           uint64           `json:"suspect"`
	Policy            uint64           `json:"policy"`
	Permission        uint64           `json:"permission"`
	Vanished          uint64           `json:"vanished"`
	Running           bool             `json:"running"`
	startTime         time.Time        `json:"-"`
	endTime           time.Time        `json:"-"`
	Diff              time.Duration    `json:"timeDiff"`
	Localizer         *i18n.Localizer  `json:"-"`
}

type SplunkStats struct {
	Fields *SplunkFields `json:"fields"`
	Time   int64         `json:"time"`
	Event  string        `json:"event"`
}

type SplunkFields struct {
	SonarrSubmissions uint64 `json:"metric_name:checkrr.sonarrSubmissions"`
	RadarrSubmissions uint64 `json:"metric_name:checkrr.radarrSubmissions"`
	LidarrSubmissions uint64 `json:"metric_name:checkrr.lidarrSubmissions"`
	FilesChecked      uint64 `json:"metric_name:checkrr.filesChecked"`
	HashMatches       uint64 `json:"metric_name:checkrr.hashMatches"`
	HashMismatches    uint64 `json:"metric_name:checkrr.hashMismatches"`
	VideoFiles        uint64 `json:"metric_name:checkrr.videoFiles"`
	AudioFiles        uint64 `json:"metric_name:checkrr.audioFiles"`
	UnknownFileCount  uint64 `json:"metric_name:checkrr.unknownFileCount"`
	NonVideo          uint64 `json:"metric_name:checkrr.nonVideo"`
}

type Splunk struct {
	address string
	token   string
}

func (s *Stats) FromConfig(config *koanf.Koanf) {
	if config == nil {
		return
	}
	s.config = config
	if len(config.Cut("influxdb1").Keys()) != 0 {
		influx := config.Cut("influxdb1")
		token := ""
		if influx.String("user") != "" {
			token = fmt.Sprintf("%s:%s", influx.String("user"), influx.String("pass"))
		}
		s.influxdb1 = influxdb2.NewClient(influx.String("url"), token)
		s.writeAPI1 = s.influxdb1.WriteAPI("", influx.String("bucket"))
		s.Log.WithFields(log.Fields{"startup": true, "influxdb": "enabled"}).Info(s.loc("StatsEnabled", "InfluxDB 1.x"))
	}
	if len(config.Cut("influxdb2").Keys()) != 0 {
		influx := config.Cut("influxdb2")
		s.influxdb2 = influxdb2.NewClient(influx.String("url"), influx.String("token"))
		s.writeAPI2 = s.influxdb2.WriteAPI(influx.String("org"), influx.String("bucket"))
		s.Log.WithFields(log.Fields{"startup": true, "influxdb": "enabled"}).Info(s.loc("StatsEnabled", "InfluxDB 2.x"))
	}
	if len(config.Cut("splunk").Keys()) != 0 {
		splunk := config.Cut("splunk")
		s.splunk = Splunk{address: splunk.String("address"), token: splunk.String("token")}
		s.splunkConfigured = true
		s.Log.WithFields(log.Fields{"startup": true, "splunk stats": "enabled"}).Info(s.loc("StatsEnabled", "Splunk"))
	}
}

func (s *Stats) SyncFromCounters(c store.RunCounters) {
	s.FilesChecked = c.FilesChecked
	s.HashMatches = c.HashMatches
	s.HashMismatches = c.HashMismatches
	s.SonarrSubmissions = c.SonarrSubmissions
	s.RadarrSubmissions = c.RadarrSubmissions
	s.LidarrSubmissions = c.LidarrSubmissions
	s.VideoFiles = c.VideoFiles
	s.AudioFiles = c.AudioFiles
	s.NonVideo = c.NonVideo
	s.UnknownFileCount = c.UnknownFileCount
	s.Corrupt = c.Corrupt
	s.Suspect = c.Suspect
	s.Policy = c.Policy
	s.Permission = c.Permission
	s.Vanished = c.Vanished
}

func (s *Stats) Start() {
	s.startTime = time.Now()
	s.Running = true
}

func (s *Stats) Stop() {
	s.endTime = time.Now()
	s.Diff = s.endTime.Sub(s.startTime)
	s.Running = false
	s.flushExternal()
}

func (s *Stats) flushExternal() {
	now := time.Now()
	fields := map[string]any{
		"FilesChecked":      float64(s.FilesChecked),
		"HashMatches":       float64(s.HashMatches),
		"HashMismatches":    float64(s.HashMismatches),
		"SonarrSubmissions": float64(s.SonarrSubmissions),
		"RadarrSubmissions": float64(s.RadarrSubmissions),
		"LidarrSubmissions": float64(s.LidarrSubmissions),
		"VideoFiles":        float64(s.VideoFiles),
		"AudioFiles":        float64(s.AudioFiles),
		"NonVideo":          float64(s.NonVideo),
		"UnknownFiles":      float64(s.UnknownFileCount),
		"Corrupt":           float64(s.Corrupt),
		"Suspect":           float64(s.Suspect),
		"Policy":            float64(s.Policy),
		"Permission":        float64(s.Permission),
		"Vanished":          float64(s.Vanished),
	}
	if s.writeAPI1 != nil {
		s.writeAPI1.WritePoint(influxdb2.NewPoint("checkrr", nil, fields, now))
		s.writeAPI1.Flush()
	}
	if s.writeAPI2 != nil {
		s.writeAPI2.WritePoint(influxdb2.NewPoint("checkrr", nil, fields, now))
		s.writeAPI2.Flush()
	}
	if s.splunkConfigured {
		splunkstats := SplunkStats{
			Event: "metric",
			Time:  now.Unix(),
			Fields: &SplunkFields{
				FilesChecked:      s.FilesChecked,
				HashMatches:       s.HashMatches,
				HashMismatches:    s.HashMismatches,
				SonarrSubmissions: s.SonarrSubmissions,
				RadarrSubmissions: s.RadarrSubmissions,
				LidarrSubmissions: s.LidarrSubmissions,
				VideoFiles:        s.VideoFiles,
				NonVideo:          s.NonVideo,
				AudioFiles:        s.AudioFiles,
				UnknownFileCount:  s.UnknownFileCount,
			},
		}
		s.pending.Add(1)
		go func(payload SplunkStats) {
			defer s.pending.Done()
			client := &http.Client{Timeout: 10 * time.Second}
			j, err := json.Marshal(payload)
			if err != nil {
				return
			}
			req, err := http.NewRequest("POST", s.splunk.address, bytes.NewReader(j))
			if err != nil {
				s.Log.Warn(err)
				return
			}
			req.Header.Set("Authorization", fmt.Sprintf("Splunk %s", s.splunk.token))
			resp, err := client.Do(req)
			if err != nil {
				s.Log.Warn(err)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				s.Log.Warnf("Received %d status code from Splunk", resp.StatusCode)
			}
		}(splunkstats)
	}
}

func (s *Stats) Wait() {
	s.pending.Wait()
	if s.influxdb1 != nil {
		s.influxdb1.Close()
	}
	if s.influxdb2 != nil {
		s.influxdb2.Close()
	}
}

func (s *Stats) Render() {
	t := table.NewWriter()
	t.SetOutputMirror(os.Stdout)
	t.AppendRows([]table.Row{
		{s.label("StatsFilesChecked", "Files Checked"), s.FilesChecked},
		{s.label("StatsHashMatches", "Hash Matches"), s.HashMatches},
		{s.label("StatsHashMismatches", "Hashes Mismatched"), s.HashMismatches},
		{s.label("StatsVideoFiles", "Video Files"), s.VideoFiles},
		{s.label("StatsAudioFiles", "Audio Files"), s.AudioFiles},
		{s.label("StatsOtherFiles", "Text or Other Files"), s.NonVideo},
		{s.label("StatsUnknownFiles", "Unknown Files"), s.UnknownFileCount},
		{"Corrupt Findings", s.Corrupt},
		{"Suspect Findings", s.Suspect},
		{"Policy Findings", s.Policy},
		{"Permission Errors", s.Permission},
		{"Vanished Files", s.Vanished},
		{s.label("StatsTimeDiff", "Elapsed Time"), s.Diff.Round(time.Millisecond)},
	})
	t.Render()
}

func (s *Stats) loc(id, system string) string {
	if s.Localizer == nil {
		return "Sending stats data to " + system
	}
	msg, err := s.Localizer.Localize(&i18n.LocalizeConfig{
		MessageID:    id,
		TemplateData: map[string]any{"System": system},
	})
	if err != nil {
		return "Sending stats data to " + system
	}
	return msg
}

func (s *Stats) label(id, fallback string) string {
	if s.Localizer == nil {
		return fallback
	}
	msg, err := s.Localizer.Localize(&i18n.LocalizeConfig{MessageID: id})
	if err != nil || msg == "" {
		return fallback
	}
	return msg
}
