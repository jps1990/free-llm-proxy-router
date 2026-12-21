package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/audit"
	"github.com/kaiser-data/free-llm-proxy-router/pkg/config"
	"github.com/spf13/cobra"
)

func auditCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Local Ollama security-audit router (second port) and repo scanner",
	}
	cmd.AddCommand(auditStartCommand(), auditScanCommand())
	return cmd
}

func auditStartCommand() *cobra.Command {
	var port int
	var cfgPath string
	start := &cobra.Command{
		Use:   "start",
		Short: "Start the audit router on 127.0.0.1 (Ollama-only, default port 8090)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cfgPath == "" {
				cfgPath = config.FindDataFile("config.audit-local.yaml", "")
			}
			argv := []string{"-c", cfgPath}
			if port > 0 {
				argv = append(argv, "-p", fmt.Sprintf("%d", port))
			}
			bin, err := os.Executable()
			if err != nil {
				return err
			}
			c := exec.Command(bin, argv...)
			c.Stdout = os.Stdout
			c.Stderr = os.Stderr
			c.Stdin = os.Stdin
			return c.Run()
		},
	}
	start.Flags().IntVar(&port, "port", 8090, "listen port")
	start.Flags().StringVar(&cfgPath, "config", "", "audit config file (default: configs/config.audit-local.yaml)")
	return start
}

func auditScanCommand() *cobra.Command {
	var root, proxyURL, outDir string
	var maxFiles int
	var roles []string
	scan := &cobra.Command{
		Use:   "scan",
		Short: "Run multi-model security audit on a repo via the audit router",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			res, err := audit.Run(ctx, audit.ScanOptions{
				Root:          root,
				ProxyURL:      proxyURL,
				OutDir:        outDir,
				MaxFiles:      maxFiles,
				Roles:         roles,
				PassiveChecks: true,
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Rapport écrit: %s\n", res.ReportPath)
			return nil
		},
	}
	scan.Flags().StringVar(&root, "root", ".", "repository root to scan")
	scan.Flags().StringVar(&proxyURL, "proxy", "http://127.0.0.1:8090", "audit proxy base URL")
	scan.Flags().StringVar(&outDir, "out", "audit-reports", "output directory for markdown report")
	scan.Flags().IntVar(&maxFiles, "max-files", 35, "max files for deep code review stages")
	scan.Flags().StringSliceVar(&roles, "roles", nil, "subset of roles: triage,sast,crypto,redteam,deep,report")
	return scan
}
