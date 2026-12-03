package cli

import (
	"strings"
	"testing"

	"github.com/dshills/prism/internal/config"
)

func TestEvalSpecs(t *testing.T) {
	cfg := config.Default()
	cfg.Provider, cfg.Model, cfg.ReasoningEffort = "wafer", "GLM-5.3", "low"
	str := func(models, efforts string) string {
		specs, err := evalSpecs(cfg, models, efforts)
		if err != nil {
			return "error: " + err.Error()
		}
		var out []string
		for _, s := range specs {
			out = append(out, s.String())
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct{ models, efforts, want string }{
		// No --models: the configured model, at its effort.
		{"", "", "wafer:GLM-5.3@low"},
		// Whitespace is no efforts: the configured one stands.
		{"", "  ", "wafer:GLM-5.3@low"},
		// --efforts replaces the configured effort.
		{"", "none,high", "wafer:GLM-5.3@none wafer:GLM-5.3@high"},
		// Specs with an @effort keep it; the others take each listed one.
		{"wafer:GLM-5.3@max, openrouter:amazon/ergo-1.0", "low,default",
			"wafer:GLM-5.3@max openrouter:amazon/ergo-1.0@low openrouter:amazon/ergo-1.0"},
		{"openrouter:amazon/ergo-1.0", "", "openrouter:amazon/ergo-1.0"},
		// Repeats are reviewed once.
		{"wafer:GLM-5.3@low,wafer:GLM-5.3@low,wafer:GLM-5.3", "low", "wafer:GLM-5.3@low"},
	} {
		if got := str(c.models, c.efforts); got != c.want {
			t.Errorf("models %q efforts %q = %q, want %q", c.models, c.efforts, got, c.want)
		}
	}
	for _, bad := range [][2]string{{"GLM-5.3", ""}, {"wafer:GLM-5.3", "extreme"}} {
		if got := str(bad[0], bad[1]); !strings.HasPrefix(got, "error:") {
			t.Errorf("models %q efforts %q = %q, want an error", bad[0], bad[1], got)
		}
	}
}
