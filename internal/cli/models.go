package cli

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/providers"
	"github.com/spf13/cobra"
)

var modelsCmd = &cobra.Command{
	Use:   "models",
	Short: "Provider and model management",
}

var modelsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List known providers and models",
	Run: func(cmd *cobra.Command, args []string) {
		for _, info := range providers.KnownModels() {
			_, _ = fmt.Fprintf(os.Stdout, "%s:\n", info.Provider)
			for _, m := range info.Models {
				_, _ = fmt.Fprintf(os.Stdout, "  - %s\n", m)
			}
			_, _ = fmt.Fprintln(os.Stdout)
		}
	},
}

var modelsDoctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Validate provider credentials",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := config.Load(buildOverrides())
		if err != nil {
			return err
		}

		providerName, model := cfg.Provider, doctorModel(cfg)

		_, _ = fmt.Fprintf(os.Stdout, "Checking %s (%s)...\n", providerName, model)

		p, err := providers.New(providerName, model)
		if err != nil {
			fmt.Fprintf(os.Stderr, "FAIL: %v\n", err)
			exitCode = ExitAuthError
			return nil
		}

		ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
		defer cancel()

		_, err = p.Review(ctx, providers.ReviewRequest{
			SystemPrompt: "Respond with exactly: ok",
			UserPrompt:   "ping",
			MaxTokens:    10,
			Effort:       "minimal",
		})
		// A reasoning model spends the few tokens allowed thinking and is
		// cut off before it says ok; it still answered, so it is configured
		// and responding.
		if providers.IsTruncated(err) {
			err = nil
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "FAIL: %v\n", err)
			if providers.IsAuthError(err) {
				exitCode = ExitAuthError
			} else {
				exitCode = ExitRuntimeError
			}
			return nil
		}

		_, _ = fmt.Fprintf(os.Stdout, "OK: %s is configured and responding\n", providerName)
		return nil
	},
}

// doctorModel is the model to check --provider with. The configured one is
// another provider's when only the provider was named, so a known model of
// its own is asked instead.
func doctorModel(cfg config.Config) string {
	if flagProvider == "" || os.Getenv("PRISM_MODEL") != "" {
		return cfg.Model
	}
	own := cfg // the configuration without the flag
	if c, err := config.Load(nil); err == nil {
		own = c
	}
	if own.Provider == flagProvider {
		return cfg.Model
	}
	for _, info := range providers.KnownModels() {
		if info.Provider == flagProvider {
			return info.Models[0]
		}
	}
	return cfg.Model
}

func init() {
	modelsCmd.AddCommand(modelsListCmd)
	modelsCmd.AddCommand(modelsDoctorCmd)
	modelsDoctorCmd.Flags().StringVar(&flagProvider, "provider", "", "Provider to check")
}
