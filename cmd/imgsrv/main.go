package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/meigma/imgsrv/internal/cli"
)

// version is set by release builds with:
//
//	go build -ldflags "-X main.version=<version>" ./cmd/imgsrv
var version = "dev"

func main() {
	os.Exit(run())
}

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	rootCommand := cli.NewRootCommand(cli.RootOptions{
		Version: version,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
	})

	if err := rootCommand.ExecuteContext(ctx); err != nil {
		_, _ = fmt.Fprintln(rootCommand.ErrOrStderr(), err)
		return 1
	}

	return 0
}
