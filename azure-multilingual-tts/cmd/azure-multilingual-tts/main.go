// Command azure-multilingual-tts is a Wyoming text-to-speech server for Home Assistant that
// speaks Hungarian through an Azure multilingual voice.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/skateman/hh-hassio-repo/azure-multilingual-tts/internal/azure"
	"github.com/skateman/hh-hassio-repo/azure-multilingual-tts/internal/config"
	"github.com/skateman/hh-hassio-repo/azure-multilingual-tts/internal/server"
	"github.com/skateman/hh-hassio-repo/azure-multilingual-tts/internal/supervisor"
)

var version = "dev"

func main() {
	uri := flag.String("uri", "tcp://0.0.0.0:10200", "Wyoming listen address")
	configPath := flag.String("config", "/data/options.json", "Home Assistant add-on options")
	flag.Parse()

	if err := run(*uri, *configPath); err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
}

func run(uri, configPath string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("configuration: %w", err)
	}

	level := slog.LevelInfo
	if cfg.DebugLogging {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)

	addr, err := listenAddr(uri)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	client := azure.New(cfg.AzureKey, cfg.AzureRegion)

	if token := os.Getenv("SUPERVISOR_TOKEN"); token != "" {
		go announce(ctx, log, token, ln.Addr())
	}

	log.Info("listening", "addr", ln.Addr().String(), "voice", cfg.Voice, "language", cfg.Language, "region", cfg.AzureRegion, "version", version)
	srv := &server.Server{
		Synth:   client,
		Voice:   cfg.Voice,
		Content: cfg.Language,
		Rate:    cfg.Rate,
		Version: version,
		Log:     log,
	}
	go func() {
		if locales := checkVoice(ctx, log, client, cfg.Voice, cfg.Language); locales != nil {
			srv.SetVoiceLanguages(locales)
		}
	}()
	return srv.Serve(ctx, ln)
}

func listenAddr(uri string) (string, error) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "tcp" || u.Host == "" {
		return "", fmt.Errorf("uri %q must look like tcp://host:port", uri)
	}
	return u.Host, nil
}

// checkVoice validates the configuration against Azure and returns the
// languages the voice speaks, or nil if they could not be determined.
func checkVoice(ctx context.Context, log *slog.Logger, client *azure.Client, voice, language string) []string {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	locales, err := client.VoiceLocales(ctx, voice)
	switch {
	case err != nil:
		log.Error("cannot reach Azure Speech; check azure_key and azure_region", "error", err)
	case locales == nil:
		log.Error("voice is not available in this region", "voice", voice)
	case !slices.ContainsFunc(locales, func(l string) bool { return strings.EqualFold(l, language) }):
		log.Error("voice does not speak the configured language; choose a Multilingual voice",
			"voice", voice, "language", language, "voice_language", locales[0])
	default:
		log.Info("Azure Speech ready", "voice", voice, "language", language)
	}
	return locales
}

func announce(ctx context.Context, log *slog.Logger, token string, addr net.Addr) {
	host, err := os.Hostname()
	if err != nil {
		log.Error("discovery skipped", "error", err)
		return
	}
	port := addr.(*net.TCPAddr).Port
	uri := fmt.Sprintf("tcp://%s:%d", host, port)
	if err := supervisor.Announce(ctx, token, uri); err != nil {
		log.Error("discovery failed; add the Wyoming integration manually", "uri", uri, "error", err)
		return
	}
	log.Info("announced to Home Assistant", "uri", uri)
}
