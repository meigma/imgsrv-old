package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewLoggerDefaultsToTextInfo(t *testing.T) {
	config := newConfig()
	logs := new(bytes.Buffer)

	logger, err := newLogger(config, logs)
	require.NoError(t, err)

	logger.InfoContext(context.Background(), "configured")

	assert.Contains(t, logs.String(), "level=INFO")
	assert.Contains(t, logs.String(), "msg=configured")
}

func TestNewLoggerSupportsJSONDebug(t *testing.T) {
	config := newConfig()
	config.Set("log-format", "json")
	config.Set("verbosity", "debug")
	logs := new(bytes.Buffer)

	logger, err := newLogger(config, logs)
	require.NoError(t, err)

	logger.DebugContext(context.Background(), "configured")

	var record map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &record))
	assert.Equal(t, "DEBUG", record["level"])
	assert.Equal(t, "configured", record["msg"])
}

func TestNewLoggerRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name      string
		configure func(config *viper.Viper)
		wantError string
	}{
		{
			name: "invalid log format",
			configure: func(config *viper.Viper) {
				config.Set("log-format", "xml")
			},
			wantError: "invalid log-format",
		},
		{
			name: "invalid verbosity",
			configure: func(config *viper.Viper) {
				config.Set("verbosity", "loud")
			},
			wantError: "invalid verbosity",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := newConfig()
			test.configure(config)

			_, err := newLogger(config, new(bytes.Buffer))

			require.Error(t, err)
			assert.Contains(t, err.Error(), test.wantError)
		})
	}
}
