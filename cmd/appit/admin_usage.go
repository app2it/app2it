package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/appit-platform/appit/pkg/client"
)

func newAdminUsagePricesCmd() *cobra.Command {
	var sets []string
	var reset bool
	cmd := &cobra.Command{
		Use:   "usage-prices",
		Short: "Show or change the prices used for usage cost estimates",
		Long: `Shows the per-unit prices behind each project's estimated cost (D91).
Defaults come from the AWS Lambda pricing page; --set overrides one value,
--reset returns to the defaults.

  appit admin usage-prices
  appit admin usage-prices --set requests_per_million=0.30 --set source="AWS contract" --set as_of=2026-12-01
  appit admin usage-prices --reset

Keys: requests_per_million, cpu_per_vcpu_second, memory_per_gb_second, source, as_of.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return adminCall(func(ctx context.Context, api *client.Client) error {
				var cur *client.UsagePrices
				var err error
				if reset {
					cur, err = api.ResetUsagePrices(ctx)
				} else {
					cur, err = api.UsagePrices(ctx)
				}
				if err != nil {
					return err
				}
				if len(sets) > 0 {
					p := cur.Prices
					for _, s := range sets {
						k, v, ok := strings.Cut(s, "=")
						if !ok {
							return fmt.Errorf("--set %q: want key=value", s)
						}
						num := func() (float64, error) { return strconv.ParseFloat(v, 64) }
						switch k {
						case "requests_per_million":
							p.RequestsPerMillion, err = num()
						case "cpu_per_vcpu_second":
							p.CPUPerVCPUSecond, err = num()
						case "memory_per_gb_second":
							p.MemoryPerGBSecond, err = num()
						case "source":
							p.Source = v
						case "as_of":
							p.AsOf = v
						default:
							return fmt.Errorf("unknown key %q", k)
						}
						if err != nil {
							return fmt.Errorf("--set %s: %w", k, err)
						}
					}
					cur, err = api.SetUsagePrices(ctx, p)
					if err != nil {
						return err
					}
				}
				state := "defaults"
				if cur.Custom {
					state = "custom"
				}
				fmt.Printf("Prices (%s), from %s as of %s:\n", state, cur.Prices.Source, cur.Prices.AsOf)
				fmt.Printf("  requests_per_million  %g\n  cpu_per_vcpu_second   %g\n  memory_per_gb_second  %g\n",
					cur.Prices.RequestsPerMillion, cur.Prices.CPUPerVCPUSecond, cur.Prices.MemoryPerGBSecond)
				return nil
			})
		},
	}
	cmd.Flags().StringArrayVar(&sets, "set", nil, "key=value (repeatable)")
	cmd.Flags().BoolVar(&reset, "reset", false, "return to the default prices")
	cmd.MarkFlagsMutuallyExclusive("set", "reset")
	return cmd
}
