package redact

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// benchText is about 500 KB of real source, the default maxDiffBytes.
func benchText(b *testing.B) string {
	b.Helper()
	var sb strings.Builder
	files, _ := filepath.Glob("../*/*.go")
	for sb.Len() < 500_000 {
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				b.Fatal(err)
			}
			sb.Write(data)
		}
	}
	return sb.String()[:500_000]
}

func BenchmarkSecrets(b *testing.B) {
	text := benchText(b)
	b.SetBytes(int64(len(text)))
	b.ReportAllocs()
	for b.Loop() {
		Secrets(text)
	}
}
