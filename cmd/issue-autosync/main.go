package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/worker"
)

const version = "0.1.0"

func main() {
	dryRun := flag.Bool("dry-run", false, "print pending work without changing labels or branches")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		log.Printf("issue-autosync %s", version)
		return
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	if *dryRun {
		cfg.DryRun = true
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	workerClient, err := worker.New(cfg)
	if err != nil {
		log.Fatalf("create worker: %v", err)
	}
	if err := workerClient.Run(ctx); err != nil {
		log.Fatalf("issue-autosync: %v", err)
	}
}
