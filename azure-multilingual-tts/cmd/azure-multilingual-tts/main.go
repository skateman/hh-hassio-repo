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
		if voices := loadVoices(ctx, log, client, cfg.Voice, cfg.Language); voices != nil {
			srv.SetVoices(voices)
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

// loadVoices validates the configuration against Azure and returns the voices
// to offer: every generally available multilingual voice that speaks the
// language. The configured default is included too, hidden from Home
// Assistant unless it is one of those. It returns nil if Azure could not be
// asked.
func loadVoices(ctx context.Context, log *slog.Logger, client *azure.Client, voice, language string) []server.Voice {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	all, err := client.Voices(ctx)
	if err != nil {
		log.Error("cannot reach Azure Speech; check azure_key and azure_region", "error", err)
		return nil
	}
	offered := offeredVoices(all, voice, language)

	i := slices.IndexFunc(all, func(v azure.Voice) bool { return v.Name == voice })
	switch {
	case i < 0:
		log.Error("voice is not available in this region", "voice", voice)
	case !speaks(all[i], language):
		log.Error("voice does not speak the configured language; choose a Multilingual voice",
			"voice", voice, "language", language, "voice_language", all[i].Locales[0])
	default:
		listed := 0
		for _, v := range offered {
			if !v.Hidden {
				listed++
			}
		}
		log.Info("Azure Speech ready", "voice", voice, "language", language, "voices", listed)
	}
	return offered
}

func offeredVoices(all []azure.Voice, voice, language string) []server.Voice {
	var offered []server.Voice
	for _, v := range all {
		multilingual := strings.HasSuffix(v.Name, "MultilingualNeural")
		listed := multilingual && speaks(v, language) && strings.EqualFold(v.Status, "GA")
		if !listed && v.Name != voice {
			continue
		}
		offered = append(offered, server.Voice{Name: v.Name, Description: describe(v), Locales: v.Locales, Hidden: !listed})
	}
	return offered
}

func speaks(v azure.Voice, language string) bool {
	return slices.ContainsFunc(v.Locales, func(l string) bool { return strings.EqualFold(l, language) })
}

// describe names a voice for Home Assistant's voice picker, e.g.
// "Emma Multilingual (en-US, female)".
func describe(v azure.Voice) string {
	name := v.DisplayName
	if name == "" {
		name = v.Name
	}
	details := []string{v.Locales[0]}
	if v.Gender != "" {
		details = append(details, strings.ToLower(v.Gender))
	}
	return fmt.Sprintf("%s (%s)", name, strings.Join(details, ", "))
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
