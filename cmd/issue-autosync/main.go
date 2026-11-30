package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/paipaipai666/issue-autosync/internal/config"
	"github.com/paipaipai666/issue-autosync/internal/doctor"
	"github.com/paipaipai666/issue-autosync/internal/panel"
	"github.com/paipaipai666/issue-autosync/internal/server"
	"github.com/paipaipai666/issue-autosync/internal/tasklog"
	"github.com/paipaipai666/issue-autosync/internal/worker"
)

const version = "0.5.10"

func main() {
	args := os.Args[1:]
	subcommand := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		subcommand = strings.TrimSpace(args[0])
		args = args[1:]
	}

	fs := flag.NewFlagSet("issue-autosync", flag.ExitOnError)
	configPath := fs.String("config", "", "path to JSON/JSONC multi-repo configuration file (overrides AUTOSYNC_CONFIG)")
	repoFlag := fs.String("repo", "", "target repository (<owner>/<repo>) for single-issue execution")
	issueNum := fs.Int("issue", 0, "process a single GitHub issue number and exit")
	serveFlag := fs.Bool("serve", false, "run as a webhook + periodic sweep daemon")
	listenAddr := fs.String("listen", "", "HTTP listen address override in serve mode (e.g. 127.0.0.1:8080)")
	dryRun := fs.Bool("dry-run", false, "print pending work without changing labels or branches")
	notifyTest := fs.Bool("notify-test", false, "send a test notification during doctor preflight check")
	showVersion := fs.Bool("version", false, "print the version and exit")
	logDir := fs.String("log-dir", "", "task-log directory override for task-log-report")
	logLimit := fs.Int("limit", 20, "maximum number of recent task logs to aggregate")
	_ = fs.Parse(args)

	if subcommand == "" && fs.NArg() > 0 {
		subcommand = strings.TrimSpace(fs.Arg(0))
	}

	if *showVersion {
		log.Printf("issue-autosync %s", version)
		return
	}

	switch subcommand {
	case "", "run", "serve", "doctor", "task-log-report", "panel-passwd":
	default:
		log.Fatalf("unknown command %q (supported: run, serve, doctor, task-log-report, panel-passwd)", subcommand)
	}

	if subcommand == "panel-passwd" {
		fmt.Fprint(os.Stderr, "panel password: ")
		line, readErr := bufio.NewReader(os.Stdin).ReadString('\n')
		password := strings.TrimSpace(line)
		if password == "" {
			if readErr != nil {
				log.Fatalf("read password: %v", readErr)
			}
			log.Fatal("empty password")
		}
		fmt.Printf("AUTOSYNC_PANEL_PASSWORD_HASH=%s\n", panel.HashPassword(password, 0))
		return
	}

	cfg, err := config.LoadWithPath(*configPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	if *dryRun {
		cfg.DryRun = true
	}
	if strings.TrimSpace(*listenAddr) != "" {
		cfg.Server.Listen = strings.TrimSpace(*listenAddr)
	}

	if subcommand == "task-log-report" {
		dir := cfg.LogDir
		if strings.TrimSpace(*logDir) != "" {
			dir = strings.TrimSpace(*logDir)
		}
		report, err := tasklog.Aggregate(filepath.Join(dir, "task-logs"), *logLimit)
		if err != nil {
			log.Fatalf("task-log-report: %v", err)
		}
		fmt.Println(report.Render())
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if subcommand == "doctor" {
		report := doctor.Run(ctx, cfg, doctor.Options{TestNotify: *notifyTest})
		fmt.Print(doctor.FormatReport(report))
		if report.HasFailures() {
			os.Exit(1)
		}
		return
	}

	workerClient, err := worker.New(cfg)
	if err != nil {
		log.Fatalf("create worker: %v", err)
	}

	if subcommand == "serve" || *serveFlag {
		if err := cfg.Panel.Validate(); err != nil {
			log.Fatalf("panel: %v", err)
		}
		srv := server.New(cfg, workerClient, log.Default())
		if err := srv.Run(ctx); err != nil {
			log.Fatalf("issue-autosync serve: %v", err)
		}
		return
	}

	if *issueNum > 0 {
		if err := workerClient.RunSingleIssue(ctx, *repoFlag, *issueNum); err != nil {
			log.Fatalf("issue-autosync: %v", err)
		}
		return
	}
	if err := workerClient.Run(ctx); err != nil {
		log.Fatalf("issue-autosync: %v", err)
	}
}
