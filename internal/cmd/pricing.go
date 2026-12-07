package cmd

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/ahmedelgabri/ccpeek/internal/ingest"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
)

// fetchTimeout bounds one download of LiteLLM's price list (about 5 MB).
const fetchTimeout = time.Minute

var pricingCmd = &cobra.Command{
	Use:   "pricing",
	Short: "Update or reset the prices used for estimated cost",
	Long: `ccpeek estimates cost from LiteLLM's price list. Every release has a copy
built in. "ccpeek pricing update" downloads the current list into the
archive, and every running ccpeek process switches to it.

The process that indexes (serve --watch, mcp, tui) also checks once a day.
Turn that off with --no-pricing-refresh or CCPEEK_NO_PRICING_REFRESH=1.

Show the prices in use with "ccpeek query pricing".`,
}

var pricingUpdateCmd = &cobra.Command{
	Use:   "update",
	Short: "Download LiteLLM's current prices into the archive",
	Long: `Download LiteLLM's current price list and store it in the archive when any
price changed. Models LiteLLM no longer lists keep their last price, so
older sessions stay priced. The automatic daily check runs this too.

Examples:
  ccpeek pricing update
  ccpeek pricing update --from model_prices_and_context_window.json`,
	Args: cobra.NoArgs,
	RunE: runPricingUpdate,
}

var pricingResetCmd = &cobra.Command{
	Use:   "reset",
	Short: "Drop the downloaded prices and use the built-in ones",
	Args:  cobra.NoArgs,
	RunE:  runPricingReset,
}

func init() {
	pricingUpdateCmd.Flags().String("from", "", "read LiteLLM's price list from this file instead of downloading it")
	pricingCmd.AddCommand(pricingUpdateCmd, pricingResetCmd)
	rootCmd.AddCommand(pricingCmd)
}

func runPricingUpdate(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	from, _ := cmd.Flags().GetString("from")
	var upstream []byte
	var err error
	if from != "" {
		upstream, err = os.ReadFile(from)
	} else {
		upstream, err = fetchPrices(ctx)
	}
	if err != nil {
		return err
	}
	eng, err := openEngine(ctx, cmd, neverIndex(), os.Stderr)
	if err != nil {
		return err
	}
	defer eng.Close()
	res, err := eng.runner.UpdatePricing(ctx, upstream, time.Now())
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if !res.Stored {
		fmt.Fprintf(out, "Prices unchanged: %d models, as fetched %s.\n", res.Models, res.FetchedAt)
		return nil
	}
	fmt.Fprintf(out, "Prices updated: %d models (%d added, %d changed). Running ccpeek processes switch to them.\n",
		res.Models, res.Added, res.Changed)
	return nil
}

func runPricingReset(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	eng, err := openEngine(ctx, cmd, neverIndex(), os.Stderr)
	if err != nil {
		return err
	}
	defer eng.Close()
	dropped, err := eng.runner.ResetPricing(ctx)
	if err != nil {
		return err
	}
	_, fetchedAt, _ := eng.pricing.Provenance()
	if !dropped {
		fmt.Fprintf(cmd.OutOrStdout(), "No downloaded prices to drop: using the built-in ones, fetched %s.\n", fetchedAt)
		return nil
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Dropped the downloaded prices: using the built-in ones, fetched %s.\n", fetchedAt)
	return nil
}

// fetchPrices downloads LiteLLM's price list, for the command and for the
// daily check.
func fetchPrices(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	return pricing.Fetch(ctx, http.DefaultClient)
}

// pricingRefreshOff reads CCPEEK_NO_PRICING_REFRESH: any value but "",
// "0" or "false" turns the daily check off.
func pricingRefreshOff(v string) bool {
	return v != "" && v != "0" && v != "false"
}

// pricingLogger reports the daily price check. A failure is logged once
// per streak, so an offline machine does not log every hour.
func pricingLogger(logf func(string, ...any)) func(ingest.PricingUpdate, error) {
	failing := false
	return func(res ingest.PricingUpdate, err error) {
		switch {
		case err != nil:
			if !failing {
				logf("WARNING: checking prices failed, keeping the prices in use (retrying hourly): %v\n", err)
			}
			failing = true
		case res.Stored:
			failing = false
			logf("Prices updated: %d models (%d added, %d changed)\n", res.Models, res.Added, res.Changed)
		default:
			failing = false
		}
	}
}
