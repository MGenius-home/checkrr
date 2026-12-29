package webserver

import (
	"net/http"
	"time"

	"github.com/aetaric/checkrr/check"
	"github.com/aetaric/checkrr/progress"
	"github.com/aetaric/checkrr/store"
	"github.com/gin-gonic/gin"
)

type legacyStats struct {
	SonarrSubmissions uint64        `json:"sonarrSubmissions"`
	RadarrSubmissions uint64        `json:"radarrSubmissions"`
	LidarrSubmissions uint64        `json:"lidarrSubmissions"`
	FilesChecked      uint64        `json:"filesChecked"`
	HashMatches       uint64        `json:"hashMatches"`
	HashMismatches    uint64        `json:"hashMismatches"`
	VideoFiles        uint64        `json:"videoFiles"`
	AudioFiles        uint64        `json:"audioFiles"`
	UnknownFileCount  uint64        `json:"unknownFileCount"`
	NonVideo          uint64        `json:"nonVideo"`
	Running           bool          `json:"running"`
	Diff              time.Duration `json:"timeDiff"`
}

func (w *Webserver) registerLegacyRoutes(g *gin.RouterGroup) {
	g.GET("/stats/current", w.legacyCurrentStats)
	g.GET("/stats/historical", w.legacyHistoricalStats)
	g.GET("/files/bad", w.legacyBadFiles)
	g.GET("/schedule", w.legacySchedule)

	// Unsafe/legacy mutation endpoints retired in favor of /api/v1.
	g.POST("/files/bad", func(c *gin.Context) {
		writeErr(c, http.StatusGone, "endpoint_deprecated", "use PATCH or DELETE /api/v1/findings/{id}")
	})
	g.POST("/run", func(c *gin.Context) {
		writeErr(c, http.StatusGone, "endpoint_deprecated", "use POST /api/v1/scans")
	})
}

func (w *Webserver) legacyCurrentStats(c *gin.Context) {
	st := legacyStats{}
	if w.progress != nil {
		snap := w.progress.Snapshot()
		st = countersToLegacy(snap.Counters, snap.State != progress.StateIdle, time.Duration(snap.ElapsedMs)*time.Millisecond)
		if !st.Running && w.store != nil {
			if lr, err := w.store.GetLastCompletedRun(); err == nil && lr != nil {
				st = countersToLegacy(lr.Counters, false, time.Duration(lr.DurationMs)*time.Millisecond)
			}
		}
	}
	c.JSON(http.StatusOK, st)
}

func (w *Webserver) legacyHistoricalStats(c *gin.Context) {
	if w.store == nil {
		c.JSON(http.StatusOK, []any{})
		return
	}
	runs, err := w.store.ListRuns(30, "")
	if err != nil {
		writeErr(c, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	type entry struct {
		Timestamp string      `json:"Timestamp"`
		Data      legacyStats `json:"Data"`
	}
	out := make([]entry, 0, len(runs))
	for i := len(runs) - 1; i >= 0; i-- {
		r := runs[i]
		ts := r.StartedAt
		if r.FinishedAt != nil {
			ts = *r.FinishedAt
		}
		out = append(out, entry{
			Timestamp: ts.UTC().Format(time.RFC3339),
			Data:      countersToLegacy(r.Counters, r.Status == store.RunStatusRunning, time.Duration(r.DurationMs)*time.Millisecond),
		})
	}
	c.JSON(http.StatusOK, out)
}

func (w *Webserver) legacyBadFiles(c *gin.Context) {
	if w.store == nil {
		c.JSON(http.StatusOK, []any{})
		return
	}
	page, err := w.store.ListFindings(store.FindingFilter{
		Status: store.FindingStatusOpen,
		Limit:  500,
	})
	if err != nil {
		writeErr(c, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	type badEntry struct {
		Path string        `json:"Path"`
		Data check.BadFile `json:"Data"`
	}
	out := make([]badEntry, 0, len(page.Items))
	for _, f := range page.Items {
		out = append(out, badEntry{
			Path: f.Path,
			Data: check.BadFile{
				FileExt:   f.FileExt,
				Reacquire: false,
				Service:   f.Category,
				Date:      f.LastSeenAt.Unix(),
				Reason:    f.Details,
				Size:      f.SizeBytes,
				Runtime:   f.DurationSec,
			},
		})
	}
	c.JSON(http.StatusOK, out)
}

func (w *Webserver) legacySchedule(c *gin.Context) {
	next := w.nextRunAt()
	if next == nil {
		c.JSON(http.StatusOK, nil)
		return
	}
	c.JSON(http.StatusOK, next.UTC().Format(time.RFC3339))
}

func countersToLegacy(cnt store.RunCounters, running bool, diff time.Duration) legacyStats {
	return legacyStats{
		SonarrSubmissions: cnt.SonarrSubmissions,
		RadarrSubmissions: cnt.RadarrSubmissions,
		LidarrSubmissions: cnt.LidarrSubmissions,
		FilesChecked:      cnt.FilesChecked,
		HashMatches:       cnt.HashMatches,
		HashMismatches:    cnt.HashMismatches,
		VideoFiles:        cnt.VideoFiles,
		AudioFiles:        cnt.AudioFiles,
		UnknownFileCount:  cnt.UnknownFileCount,
		NonVideo:          cnt.NonVideo,
		Running:           running,
		Diff:              diff,
	}
}
