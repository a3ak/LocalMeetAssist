package modelmanager

import (
	"path/filepath"
	"runtime"
	"testing"

	"localmeetassist/internal/config"
)

// Run the path-selection regression on every platform, including macOS where
// the Vulkan download card is absent. Otherwise this failure is only visible
// in Linux/Windows CI after a user has applied the GPU runtime.
func TestLlamaRuntimeSelectionKeepsStableCardPaths(t *testing.T) {
	for _, name := range []string{"llama.cpp", "custom-llama", "project-vulkan-support"} {
		t.Run(name, func(t *testing.T) {
			cfg := config.Defaults()
			cpuRoot := filepath.Join(t.TempDir(), "runtime", name)
			gpuRoot := cpuRoot + "-vulkan"
			cfg.Inference.LlamaRuntimePath = cpuRoot
			cpuBefore := llamaRuntimeSpec(cfg)
			gpuBefore, hasVulkan := llamaVulkanRuntimeSpec(cfg)
			if !cpuBefore.Selected || cpuBefore.SettingValue != cpuRoot || cpuBefore.Path != filepath.Join(cpuRoot, runtime.GOOS+"-"+runtime.GOARCH) {
				t.Fatalf("CPU selection is incorrect: %+v", cpuBefore)
			}
			if got := LlamaVulkanRuntimeBase(cfg); got != gpuRoot {
				t.Fatalf("Vulkan install root=%q, want %q", got, gpuRoot)
			}
			if hasVulkan && (gpuBefore.Selected || gpuBefore.SettingValue != gpuRoot) {
				t.Fatalf("CPU selection also selected/moved the GPU card: %+v", gpuBefore)
			}

			// Simulate applying the Vulkan card, then rebuilding the model list.
			cfg.Inference.LlamaRuntimePath = filepath.Join(gpuRoot, ".")
			cpuAfter := llamaRuntimeSpec(cfg)
			if cpuAfter.Selected {
				t.Fatal("Vulkan configuration must not select the CPU card")
			}
			if cpuAfter.SettingValue != cpuBefore.SettingValue || cpuAfter.Path != cpuBefore.Path {
				t.Fatalf("CPU install path followed the GPU selection: before=%+v after=%+v", cpuBefore, cpuAfter)
			}
			if got := LlamaVulkanRuntimeBase(cfg); got != gpuRoot {
				t.Fatalf("Vulkan root drifted after selecting it: got=%q want=%q", got, gpuRoot)
			}
			if got := LlamaRuntimeBase(cfg); got != gpuRoot {
				t.Fatalf("effective runtime base no longer follows the configured GPU: got=%q want=%q", got, gpuRoot)
			}
			if got, want := LlamaRuntimePath(cfg), LlamaRuntimeLibraryPath(gpuRoot); got != want {
				t.Fatalf("summarizer would load CPU instead of the selected GPU library: got=%q want=%q", got, want)
			}
			if hasVulkan {
				gpuAfter, ok := llamaVulkanRuntimeSpec(cfg)
				if !ok || !gpuAfter.Selected || gpuAfter.SettingValue != gpuBefore.SettingValue || gpuAfter.Path != gpuBefore.Path || gpuAfter.URL != gpuBefore.URL {
					t.Fatalf("GPU selection changed its card/install target: before=%+v after=%+v", gpuBefore, gpuAfter)
				}
			}

			// Applying the unchanged CPU card must select CPU and leave the GPU
			// install target intact, not create another sibling directory.
			cfg.Inference.LlamaRuntimePath = cpuAfter.SettingValue
			if !llamaRuntimeSpec(cfg).Selected || LlamaRuntimePath(cfg) != LlamaRuntimeLibraryPath(cpuRoot) || LlamaVulkanRuntimeBase(cfg) != gpuRoot {
				t.Fatal("switching back to CPU changed either installation root")
			}
			if hasVulkan {
				gpuAgain, _ := llamaVulkanRuntimeSpec(cfg)
				if gpuAgain.Selected {
					t.Fatal("switching back to CPU left the GPU card selected")
				}
			}
		})
	}
}

func TestLlamaRuntimeInstallBaseRetainsWhisperDerivedDefault(t *testing.T) {
	cfg := config.Defaults()
	cfg.Inference.LlamaRuntimePath = ""
	cfg.Inference.WhisperRuntimePath = filepath.Join(t.TempDir(), "runtime", "whisper.cpp")
	want := filepath.Join(filepath.Dir(cfg.Inference.WhisperRuntimePath), "llama.cpp")
	if got := llamaRuntimeSpec(cfg).SettingValue; got != want {
		t.Fatalf("default CPU root=%q, want %q", got, want)
	}
	if got := LlamaVulkanRuntimeBase(cfg); got != want+"-vulkan" {
		t.Fatalf("default GPU root=%q, want %q", got, want+"-vulkan")
	}
	if got := LlamaRuntimePath(cfg); got != LlamaRuntimeLibraryPath(want) {
		t.Fatalf("default library path changed: %q", got)
	}
}
