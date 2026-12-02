//go:build cgo && (darwin || linux)

package nativeaudio

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Compile the same C filter that the CoreAudio callback uses, without opening
// audio devices or requesting microphone/system-audio permissions.
func TestTapResampler(t *testing.T) {
	compiler := strings.Fields(os.Getenv("CC"))
	if len(compiler) == 0 {
		compiler = []string{"cc"}
	}
	binary := filepath.Join(t.TempDir(), "tap-resampler-test")
	args := append(append([]string{}, compiler[1:]...),
		"-std=c11", "-Wall", "-Wextra", "-Werror", "-I.",
		"testdata/tap_resampler_test.c", "-lm", "-o", binary)
	if output, err := exec.Command(compiler[0], args...).CombinedOutput(); err != nil {
		t.Fatalf("compile native resampler tests: %v\n%s", err, output)
	}
	for _, scenario := range []string{"constant", "passband", "stopband"} {
		t.Run(scenario, func(t *testing.T) {
			if output, err := exec.Command(binary, scenario).CombinedOutput(); err != nil {
				t.Fatalf("native resampler regression: %v\n%s", err, output)
			}
		})
	}
}
