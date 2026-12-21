package main

import (
	"context"
	"fmt"
	"net/http"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/config"
	"github.com/kaiser-data/free-llm-proxy-router/pkg/doctor"
)

func doctorCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check each provider key with one request to its model list",
		Long: `Sends one GET to /models for every enabled provider key and reports
whether it is accepted, rate limited, rejected or unreachable. Only environment
variable names are printed, never key values. Exits 1 if any key is rejected.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgFile)
			if err != nil {
				return fmt.Errorf("loading config: %w", err)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), doctor.Timeout*time.Duration(len(cfg.Providers)+1))
			defer cancel()
			// Never follow redirects: a key sent to a redirect target on another host
			// would leak. A 3xx is reported as its own status instead.
			client := &http.Client{
				Timeout:       doctor.Timeout,
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}
			results := doctor.Check(ctx, client, cfg.Providers)

			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "PROVIDER\tKEY\tSTATUS\tDETAIL")
			rejected := 0
			for _, r := range results {
				if r.Status == "rejected" {
					rejected++
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.Provider, r.Key, r.Status, r.Detail)
			}
			if err := w.Flush(); err != nil {
				return err
			}
			if rejected > 0 {
				return fmt.Errorf("%d key(s) rejected by their provider", rejected)
			}
			return nil
		},
	}
}
