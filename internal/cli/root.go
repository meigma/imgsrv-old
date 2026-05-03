package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// RootOptions configures the root command and its injected build metadata.
type RootOptions struct {
	// Version is the build-time version printed by the version subcommand.
	Version string

	// Stdout receives command output. Nil uses Cobra's default stdout.
	Stdout io.Writer

	// Stderr receives command diagnostics. Nil uses Cobra's default stderr.
	Stderr io.Writer

	openCatalogStore openCatalogStoreFunc
}

// NewRootCommand constructs the imgsrv command tree.
func NewRootCommand(options RootOptions) *cobra.Command {
	config := newConfig()
	version := options.Version
	if version == "" {
		version = "dev"
	}

	rootCommand := &cobra.Command{
		Use:           "imgsrv",
		Short:         "Incus image publishing service",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			return initializeConfig(cmd, config)
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}

	if options.Stdout != nil {
		rootCommand.SetOut(options.Stdout)
	}
	if options.Stderr != nil {
		rootCommand.SetErr(options.Stderr)
	}

	configurePersistentFlags(rootCommand)
	openStore := openCatalogStoreFunc(openCatalogStore)
	if options.openCatalogStore != nil {
		openStore = options.openCatalogStore
	}
	rootCommand.AddCommand(newStartCommand(config, version, openStore), newVersionCommand(version))

	return rootCommand
}

func newConfig() *viper.Viper {
	config := viper.New()
	config.SetDefault("log-format", defaultLogFormat)
	config.SetDefault("verbosity", defaultVerbosity)
	config.SetEnvPrefix("IMGSRV")
	config.SetEnvKeyReplacer(strings.NewReplacer("-", "_", ".", "_"))
	config.AutomaticEnv()

	return config
}

func initializeConfig(cmd *cobra.Command, config *viper.Viper) error {
	if err := config.BindPFlags(cmd.Root().PersistentFlags()); err != nil {
		return fmt.Errorf("bind persistent flags: %w", err)
	}
	if err := config.BindPFlags(cmd.Flags()); err != nil {
		return fmt.Errorf("bind flags: %w", err)
	}

	return nil
}

func configurePersistentFlags(cmd *cobra.Command) {
	cmd.PersistentFlags().String("log-format", defaultLogFormat, "log output format: text or json")
	cmd.PersistentFlags().String("verbosity", defaultVerbosity, "minimum log level: debug, info, warn, or error")
}
