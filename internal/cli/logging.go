package cli

import (
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/spf13/viper"
)

const (
	defaultLogFormat = "text"
	defaultVerbosity = "info"
)

func newLogger(config *viper.Viper, writer io.Writer) (*slog.Logger, error) {
	if writer == nil {
		writer = io.Discard
	}

	level, err := parseVerbosity(config.GetString("verbosity"))
	if err != nil {
		return nil, err
	}

	options := &slog.HandlerOptions{Level: level}
	format := strings.ToLower(config.GetString("log-format"))

	switch format {
	case "text", "plaintext":
		return slog.New(slog.NewTextHandler(writer, options)), nil
	case "json":
		return slog.New(slog.NewJSONHandler(writer, options)), nil
	default:
		return nil, fmt.Errorf("invalid log-format %q: expected text or json", format)
	}
}

func parseVerbosity(verbosity string) (slog.Level, error) {
	switch strings.ToLower(verbosity) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid verbosity %q: expected debug, info, warn, or error", verbosity)
	}
}
