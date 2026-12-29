/*
Copyright © 2022 aetaric <aetaric@gmail.com>
*/
package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/aetaric/checkrr/check"
	"github.com/aetaric/checkrr/events"
	"github.com/aetaric/checkrr/logging"
	"github.com/aetaric/checkrr/progress"
	"github.com/aetaric/checkrr/store"
	"github.com/aetaric/checkrr/webserver"
	"github.com/common-nighthawk/go-figure"
	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/robfig/cron/v3"
	log "github.com/sirupsen/logrus"
	"github.com/spf13/pflag"
	"golang.org/x/text/language"
)

var (
	scheduler *cron.Cron
	flagSet   pflag.FlagSet
	k         = koanf.New(".")

	cfgFile  string
	checkVer bool
	oneShot  bool
	debug    bool

	logger    *logging.Log
	bundle    *i18n.Bundle
	localizer *i18n.Localizer

	//go:embed locale/*.toml
	LocaleFS embed.FS

	// Set at compile time by goreleaser
	version = "development"
	commit  string
	date    string
	builtBy string
)

func main() {
	logger = &logging.Log{LastResort: log.New()}

	ascii := figure.NewColorFigure("checkrr", "block", "green", true)
	ascii.Print()
	printVersion()

	initFlags()

	if checkVer {
		os.Exit(0)
	}

	initConfig()

	bundle = i18n.NewBundle(language.English)
	bundle.RegisterUnmarshalFunc("toml", toml.Unmarshal)
	err := fs.WalkDir(LocaleFS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			_, err = bundle.LoadMessageFileFS(LocaleFS, path)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		logger.LastResort.Fatalf("failed loading locales: %v", err)
	}
	if k.String("lang") == "" {
		localizer = i18n.NewLocalizer(bundle, "en")
	} else {
		localizer = i18n.NewLocalizer(bundle, k.String("lang"))
	}

	// Setup event bus + logger hook so warn/error logs stream to the UI.
	bus := events.NewBus()
	logger.Localizer = localizer
	logger.AddHook(events.NewLogHook(bus))
	logger.FromConfig(k.Cut("logs"), k.Bool("checkrr.debug") || debug)
	if debug {
		logger.SetLevel(log.DebugLevel)
	}

	if !k.Bool("checkrr.ffprobe") && !k.Bool("checkrr.ffmpeg-full") && !k.Bool("checkrr.ffmpeg-quick") {
		logger.Warn(localizer.MustLocalize(&i18n.LocalizeConfig{MessageID: "NoChecks"}))
		_ = k.Set("checkrr.ffprobe", true)
	}

	if k.Bool("checkrr.ffprobe") {
		if _, err := exec.LookPath("ffprobe"); err != nil {
			logger.WithFields(log.Fields{"startup": true}).Fatal(localizer.MustLocalize(&i18n.LocalizeConfig{MessageID: "NoFFProbe"}))
		}
	}
	if k.Bool("checkrr.ffmpeg-quick") || k.Bool("checkrr.ffmpeg-full") {
		if _, err := exec.LookPath("ffmpeg"); err != nil {
			logger.WithFields(log.Fields{"startup": true}).Fatal(localizer.MustLocalize(&i18n.LocalizeConfig{MessageID: "NoFFMpeg"}))
		}
	}
	if k.Bool("checkrr.ffmpeg-quick") && k.Int64("checkrr.ffmpeg-quick-seconds") <= 0 {
		logger.WithFields(log.Fields{"startup": true}).Warn(localizer.MustLocalize(&i18n.LocalizeConfig{MessageID: "NoFFMpegSeconds"}))
		_ = k.Set("checkrr.ffmpeg-quick-seconds", 10)
	}

	dbPath := k.String("checkrr.database")
	if dbPath == "" {
		logger.WithFields(log.Fields{"startup": true}).Fatal(localizer.MustLocalize(&i18n.LocalizeConfig{MessageID: "DBMissing"}))
	}

	st, migrated, err := store.Open(dbPath)
	if err != nil {
		logger.WithFields(log.Fields{"startup": true}).Fatal(localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID:    "DBSetupError",
			TemplateData: map[string]any{"Error": err},
		}))
	}
	defer func() {
		if err := st.Close(); err != nil {
			logger.WithFields(log.Fields{"shutdown": true}).Warn(localizer.MustLocalize(&i18n.LocalizeConfig{
				MessageID:    "DBCloseError",
				TemplateData: map[string]any{"Error": err},
			}))
		}
	}()
	if migrated {
		logger.WithFields(log.Fields{"startup": true, "backup": dbPath + ".bolt.bak"}).Info("Migrated legacy BoltDB database to SQLite")
	}

	readOnly := !k.Exists("checkrr.readonly") || k.Bool("checkrr.readonly")
	arrEnabled := k.Bool("arr.enabled")
	logger.WithFields(log.Fields{"startup": true, "readonly": readOnly, "arr.enabled": arrEnabled}).Info(
		func() string {
			if readOnly {
				return "Mode: read-only (no file modifications or *arr actions)"
			}
			return "Mode: read-write (*arr actions enabled when arr.enabled=true)"
		}(),
	)

	tracker := progress.NewTracker(readOnly)
	rendertime := make(chan []string, 1)

	c := &check.Checkrr{
		Store:      st,
		Progress:   tracker,
		Bus:        bus,
		Chan:       &rendertime,
		Logger:     logger,
		FullConfig: k,
		Localizer:  localizer,
	}
	c.FromConfig(k.Cut("checkrr"))

	var web *webserver.Webserver
	runWeb := len(k.Cut("webserver").Keys()) > 0
	if runWeb {
		web = webserver.New(webserver.Deps{
			Store:      st,
			Checkrr:    c,
			Progress:   tracker,
			Bus:        bus,
			Logger:     logger,
			Localizer:  localizer,
			FullConfig: k,
			WebConfig:  k.Cut("webserver"),
			Version:    version,
			StartedAt:  time.Now().UTC(),
		})
	}

	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGINT, syscall.SIGTERM)
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer func() {
		signal.Stop(term)
		signal.Stop(hup)
	}()

	if oneShot {
		if runWeb {
			go func() {
				if err := web.Run(); err != nil {
					logger.Warn(err.Error())
				}
			}()
		}
		runCtx, cancel := context.WithCancel(context.Background())
		go func() {
			<-term
			logger.Info("Received shutdown signal, cancelling active scan...")
			cancel()
		}()
		_, _ = c.Start(runCtx, check.ScanOptions{Trigger: "oneshot"})
		if runWeb {
			shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = web.Shutdown(shutCtx)
			shutCancel()
		}
		return
	}

	scheduler = cron.New()
	var entryID cron.EntryID
	if cronSpec := k.String("checkrr.cron"); cronSpec != "" {
		entryID, err = scheduler.AddJob(cronSpec, c)
		if err != nil {
			logger.WithFields(log.Fields{"startup": true, "cron": cronSpec}).Fatalf("invalid cron schedule: %v", err)
		}
	}
	if runWeb {
		web.SetScheduler(scheduler, entryID)
		go func() {
			if err := web.Run(); err != nil {
				logger.Warn(err.Error())
			}
		}()
	}
	scheduler.Start()
	if entryID != 0 {
		logger.Info(localizer.MustLocalize(&i18n.LocalizeConfig{
			MessageID:    "ScheduleNextRun",
			TemplateData: map[string]any{"Time": scheduler.Entry(entryID).Next.UTC().Format(time.RFC3339)},
		}))
	}

	for {
		select {
		case <-term:
			logger.Info("Shutting down gracefully...")
			scheduler.Stop()
			if c.IsRunning() {
				_ = c.Cancel()
				waitCtx, waitCancel := context.WithTimeout(context.Background(), 10*time.Second)
				_ = c.Wait(waitCtx)
				waitCancel()
			}
			if runWeb {
				shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = web.Shutdown(shutCtx)
				shutCancel()
			}
			return
		case <-rendertime:
			if entryID != 0 {
				logger.Info(localizer.MustLocalize(&i18n.LocalizeConfig{
					MessageID:    "ScheduleNextRun",
					TemplateData: map[string]any{"Time": scheduler.Entry(entryID).Next.UTC().Format(time.RFC3339)},
				}))
			}
		case <-hup:
			initConfig()
			c.FullConfig = k
			c.FromConfig(k.Cut("checkrr"))
			if entryID != 0 {
				scheduler.Remove(entryID)
			}
			scheduler.Stop()
			if cronSpec := k.String("checkrr.cron"); cronSpec != "" {
				entryID, err = scheduler.AddJob(cronSpec, c)
				if err != nil {
					logger.Warnf("invalid cron schedule after reload: %v", err)
				}
			}
			if runWeb {
				web.SetScheduler(scheduler, entryID)
			}
			scheduler.Start()
			logger.Info(localizer.MustLocalize(&i18n.LocalizeConfig{MessageID: "ConfigReload"}))
			if entryID != 0 {
				logger.Info(localizer.MustLocalize(&i18n.LocalizeConfig{
					MessageID:    "ScheduleNextRun",
					TemplateData: map[string]any{"Time": scheduler.Entry(entryID).Next.UTC().Format(time.RFC3339)},
				}))
			}
		}
	}
}

func printVersion() {
	fmt.Printf("Checkrr version %s\n Commit: %s\n Built On: %s\n Built By: %s\n", version, commit, date, builtBy)
}

func initFlags() {
	flagSet = *pflag.NewFlagSet("checkrr", pflag.ExitOnError)
	flagSet.BoolVarP(&checkVer, "version", "v", false, "Prints version info")
	flagSet.BoolVarP(&oneShot, "run-once", "o", false, "Runs Checkrr once and then exits; Default is running as a daemon")
	flagSet.BoolVarP(&debug, "debug", "d", false, "Enables debug logging")
	flagSet.StringVarP(&cfgFile, "config-file", "c", "", "Specify a config file to use")

	if err := flagSet.Parse(os.Args[1:]); err != nil {
		logger.LastResort.WithFields(log.Fields{"startup": true}).Warnf("unable to parse commandline flags: %s", err)
	}
}

func initConfig() {
	if cfgFile != "" {
		if err := k.Load(file.Provider(cfgFile), yaml.Parser()); err != nil {
			logger.LastResort.Fatalf("Error loading config file: %s\n %s", cfgFile, err)
		}
		return
	}

	logger.LastResort.Warn("No Config file specified, trying to load a default...")
	home, _ := os.UserHomeDir()
	paths := []string{"."}
	if runtime.GOOS == "windows" {
		paths = append(paths, "C:/")
	} else {
		paths = append(paths, "/etc", "/etc/checkrr")
	}
	paths = append(paths, home)

	for _, path := range paths {
		if err := k.Load(file.Provider(fmt.Sprintf("%s/checkrr.yaml", path)), yaml.Parser()); err == nil {
			logger.LastResort.Infof("Found config at: %s/checkrr.yaml", path)
			return
		}
		logger.LastResort.Infof("Couldn't load config at: %s/checkrr.yaml", path)
	}

	logger.LastResort.Fatal("Couldn't find a default config! Please specify a config file with -c")
}
