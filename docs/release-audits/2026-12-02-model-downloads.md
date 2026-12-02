# Model/runtime download link audit — 2026-12-02

## Result

- Unique asset URLs checked: **30**.
- Verdict counts: `{"available": 30}`.
- Every URL is a complete shipped asset path, not a repository/home page.
- Supported runtime bindings: macOS, Linux, Windows × amd64/arm64; Vulkan is absent on macOS by design.
- ONNX uses one shared NuGet archive with six exact platform entries; macOS Whisper uses one universal archive.
- No mirror URLs are shipped in the inspected catalog. User-supplied overrides and local model files are out of scope.
- Includes the legacy configurable unquantized Whisper small URL even though it has no current card.

## Method and limitations

Each URL received HEAD and GET `Range: bytes=0-0`, following redirects. GET bodies are capped at 64 KiB even if Range is ignored (normally one byte is received). Transient DNS/network/429/5xx failures receive bounded retries. TLS verification stays enabled. Only final/redirect **hosts** are retained, never signed URLs or query strings. This proves HTTP availability only, not the checksum or the complete archive contents.

A local DNS/TLS/network/policy failure is **inconclusive**, not proof of an upstream broken URL. HTTP 404/410 is reported separately from HTTP 401/403/451 and transient 5xx.

## Reproduce

```sh
python3 scripts/audit-model-downloads.py --date 2026-12-02 --direct --stdout
```

Sources are hashed in the JSON report; the script re-extracts all platform maps from the working tree.

## Complete URL matrix

| IDs | Platforms | Verdict | GET HTTP | Final host | Total bytes | Source URL | Source locations |
|---|---|---|---:|---|---:|---|---|
| config:WhisperURL | all | available | 206 | us.aws.cdn.hf.co | 487601967 | [https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-small.bin](https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-small.bin) | [config.go:502](<../../internal/config/config.go#L502>) |
| diarization-embedding-campplus | all | available | 206 | us.aws.cdn.hf.co | 29292449 | [https://huggingface.co/Wespeaker/wespeaker-voxceleb-campplus/resolve/main/voxceleb_CAM%2B%2B.onnx](https://huggingface.co/Wespeaker/wespeaker-voxceleb-campplus/resolve/main/voxceleb_CAM%2B%2B.onnx) | [manager.go:413](<../../internal/modelmanager/manager.go#L413>) |
| diarization-embedding-wespeaker | all | available | 206 | us.aws.cdn.hf.co | 26530309 | [https://huggingface.co/Wespeaker/wespeaker-voxceleb-resnet34-LM/resolve/main/voxceleb_resnet34_LM.onnx](https://huggingface.co/Wespeaker/wespeaker-voxceleb-resnet34-LM/resolve/main/voxceleb_resnet34_LM.onnx) | [config.go:514](<../../internal/config/config.go#L514>), [manager.go:410](<../../internal/modelmanager/manager.go#L410>), [config.example.toml:136](<../../config.example.toml#L136>) |
| whisper-large-v3-turbo-q5 | all | available | 206 | us.aws.cdn.hf.co | 574041195 | [https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-large-v3-turbo-q5_0.bin](https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-large-v3-turbo-q5_0.bin) | [config.go:508](<../../internal/config/config.go#L508>), [manager.go:399](<../../internal/modelmanager/manager.go#L399>), [config.example.toml:142](<../../config.example.toml#L142>) |
| whisper-medium-q5 | all | available | 206 | us.aws.cdn.hf.co | 539212467 | [https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-medium-q5_0.bin](https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-medium-q5_0.bin) | [config.go:506](<../../internal/config/config.go#L506>), [manager.go:398](<../../internal/modelmanager/manager.go#L398>), [config.example.toml:140](<../../config.example.toml#L140>) |
| whisper-small-q5 | all | available | 206 | us.aws.cdn.hf.co | 190085487 | [https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-small-q5_1.bin](https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-small-q5_1.bin) | [config.go:504](<../../internal/config/config.go#L504>), [manager.go:397](<../../internal/modelmanager/manager.go#L397>), [config.example.toml:138](<../../config.example.toml#L138>) |
| gigaam-v3-e2e-rnnt-int8:decoder | all | available | 206 | us.aws.cdn.hf.co | 1159170 | [https://huggingface.co/istupakov/gigaam-v3-onnx/resolve/main/v3_e2e_rnnt_decoder.int8.onnx](https://huggingface.co/istupakov/gigaam-v3-onnx/resolve/main/v3_e2e_rnnt_decoder.int8.onnx) | [config.go:497](<../../internal/config/config.go#L497>), [manager.go:393](<../../internal/modelmanager/manager.go#L393>), [config.example.toml:126](<../../config.example.toml#L126>) |
| gigaam-v3-e2e-rnnt-int8:encoder | all | available | 206 | us.aws.cdn.hf.co | 224570477 | [https://huggingface.co/istupakov/gigaam-v3-onnx/resolve/main/v3_e2e_rnnt_encoder.int8.onnx](https://huggingface.co/istupakov/gigaam-v3-onnx/resolve/main/v3_e2e_rnnt_encoder.int8.onnx) | [config.go:495](<../../internal/config/config.go#L495>), [manager.go:392](<../../internal/modelmanager/manager.go#L392>), [config.example.toml:124](<../../config.example.toml#L124>) |
| gigaam-v3-e2e-rnnt-int8:joint | all | available | 206 | us.aws.cdn.hf.co | 687791 | [https://huggingface.co/istupakov/gigaam-v3-onnx/resolve/main/v3_e2e_rnnt_joint.int8.onnx](https://huggingface.co/istupakov/gigaam-v3-onnx/resolve/main/v3_e2e_rnnt_joint.int8.onnx) | [config.go:499](<../../internal/config/config.go#L499>), [manager.go:394](<../../internal/modelmanager/manager.go#L394>), [config.example.toml:128](<../../config.example.toml#L128>) |
| gigaam-v3-e2e-rnnt-int8:vocabulary | all | available | 206 | huggingface.co | 13354 | [https://huggingface.co/istupakov/gigaam-v3-onnx/resolve/main/v3_e2e_rnnt_vocab.txt](https://huggingface.co/istupakov/gigaam-v3-onnx/resolve/main/v3_e2e_rnnt_vocab.txt) | [config.go:501](<../../internal/config/config.go#L501>), [manager.go:395](<../../internal/modelmanager/manager.go#L395>), [config.example.toml:130](<../../config.example.toml#L130>) |
| silero-vad | all | available | 206 | us.aws.cdn.hf.co | 2327524 | [https://huggingface.co/istupakov/silero-vad-onnx/resolve/main/silero_vad.onnx](https://huggingface.co/istupakov/silero-vad-onnx/resolve/main/silero_vad.onnx) | [config.go:510](<../../internal/config/config.go#L510>), [manager.go:405](<../../internal/modelmanager/manager.go#L405>), [config.example.toml:132](<../../config.example.toml#L132>) |
| diarization-segmentation | all | available | 206 | us.aws.cdn.hf.co | 5986908 | [https://huggingface.co/onnx-community/pyannote-segmentation-3.0/resolve/main/onnx/model.onnx](https://huggingface.co/onnx-community/pyannote-segmentation-3.0/resolve/main/onnx/model.onnx) | [config.go:512](<../../internal/config/config.go#L512>), [manager.go:406](<../../internal/modelmanager/manager.go#L406>), [config.example.toml:134](<../../config.example.toml#L134>) |
| qwen3-5-4b-q4 | all | available | 206 | us.aws.cdn.hf.co | 2740937888 | [https://huggingface.co/unsloth/Qwen3.5-4B-GGUF/resolve/main/Qwen3.5-4B-Q4_K_M.gguf](https://huggingface.co/unsloth/Qwen3.5-4B-GGUF/resolve/main/Qwen3.5-4B-Q4_K_M.gguf) | [manager.go:404](<../../internal/modelmanager/manager.go#L404>) |
| qwen3-5-9b-q4 | all | available | 206 | us.aws.cdn.hf.co | 5680522464 | [https://huggingface.co/unsloth/Qwen3.5-9B-GGUF/resolve/main/Qwen3.5-9B-Q4_K_M.gguf](https://huggingface.co/unsloth/Qwen3.5-9B-GGUF/resolve/main/Qwen3.5-9B-Q4_K_M.gguf) | [manager.go:403](<../../internal/modelmanager/manager.go#L403>) |
| onnx-runtime | linux/amd64, linux/arm64, darwin/arm64, darwin/amd64, windows/amd64, windows/arm64 | available | 206 | api.nuget.org | 123371574 | [https://api.nuget.org/v3-flatcontainer/microsoft.ml.onnxruntime/1.23.2/microsoft.ml.onnxruntime.1.23.2.nupkg](https://api.nuget.org/v3-flatcontainer/microsoft.ml.onnxruntime/1.23.2/microsoft.ml.onnxruntime.1.23.2.nupkg) | [manager.go:191](<../../internal/modelmanager/manager.go#L191>), [manager.go:192](<../../internal/modelmanager/manager.go#L192>), [manager.go:193](<../../internal/modelmanager/manager.go#L193>), [manager.go:194](<../../internal/modelmanager/manager.go#L194>), [manager.go:195](<../../internal/modelmanager/manager.go#L195>), [manager.go:196](<../../internal/modelmanager/manager.go#L196>) |
| llama-runtime | darwin/arm64 | available | 206 | release-assets.githubusercontent.com | 12222784 | [https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-macos-arm64.tar.gz](https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-macos-arm64.tar.gz) | [manager.go:279](<../../internal/modelmanager/manager.go#L279>) |
| llama-runtime | darwin/amd64 | available | 206 | release-assets.githubusercontent.com | 11704689 | [https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-macos-x64.tar.gz](https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-macos-x64.tar.gz) | [manager.go:278](<../../internal/modelmanager/manager.go#L278>) |
| llama-runtime | linux/arm64 | available | 206 | release-assets.githubusercontent.com | 13935439 | [https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-ubuntu-arm64.tar.gz](https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-ubuntu-arm64.tar.gz) | [manager.go:281](<../../internal/modelmanager/manager.go#L281>) |
| llama-vulkan-runtime | linux/arm64 | available | 206 | release-assets.githubusercontent.com | 24223177 | [https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-ubuntu-vulkan-arm64.tar.gz](https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-ubuntu-vulkan-arm64.tar.gz) | [manager.go:312](<../../internal/modelmanager/manager.go#L312>) |
| llama-vulkan-runtime | linux/amd64 | available | 206 | release-assets.githubusercontent.com | 30528842 | [https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-ubuntu-vulkan-x64.tar.gz](https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-ubuntu-vulkan-x64.tar.gz) | [manager.go:311](<../../internal/modelmanager/manager.go#L311>) |
| llama-runtime | linux/amd64 | available | 206 | release-assets.githubusercontent.com | 17883307 | [https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-ubuntu-x64.tar.gz](https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-ubuntu-x64.tar.gz) | [manager.go:280](<../../internal/modelmanager/manager.go#L280>) |
| llama-runtime | windows/arm64 | available | 206 | release-assets.githubusercontent.com | 12469399 | [https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-win-cpu-arm64.zip](https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-win-cpu-arm64.zip) | [manager.go:284](<../../internal/modelmanager/manager.go#L284>) |
| llama-runtime | windows/amd64 | available | 206 | release-assets.githubusercontent.com | 19575690 | [https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-win-cpu-x64.zip](https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-win-cpu-x64.zip) | [manager.go:283](<../../internal/modelmanager/manager.go#L283>) |
| llama-vulkan-runtime | windows/arm64 | available | 206 | release-assets.githubusercontent.com | 24847712 | [https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-win-vulkan-arm64.zip](https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-win-vulkan-arm64.zip) | [manager.go:314](<../../internal/modelmanager/manager.go#L314>) |
| llama-vulkan-runtime | windows/amd64 | available | 206 | release-assets.githubusercontent.com | 32220792 | [https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-win-vulkan-x64.zip](https://github.com/ggml-org/llama.cpp/releases/download/b11696/llama-b11696-bin-win-vulkan-x64.zip) | [manager.go:313](<../../internal/modelmanager/manager.go#L313>) |
| whisper-runtime | darwin/amd64, darwin/arm64 | available | 206 | release-assets.githubusercontent.com | 57180543 | [https://github.com/ggml-org/whisper.cpp/releases/download/b5130/whisper-b5130-xcframework.zip](https://github.com/ggml-org/whisper.cpp/releases/download/b5130/whisper-b5130-xcframework.zip) | [manager.go:337](<../../internal/modelmanager/manager.go#L337>), [manager.go:338](<../../internal/modelmanager/manager.go#L338>) |
| whisper-runtime | linux/arm64 | available | 206 | release-assets.githubusercontent.com | 4605905 | [https://github.com/ggml-org/whisper.cpp/releases/download/b5130/whisper-bin-ubuntu-arm64.tar.gz](https://github.com/ggml-org/whisper.cpp/releases/download/b5130/whisper-bin-ubuntu-arm64.tar.gz) | [manager.go:340](<../../internal/modelmanager/manager.go#L340>) |
| whisper-runtime | linux/amd64 | available | 206 | release-assets.githubusercontent.com | 9793438 | [https://github.com/ggml-org/whisper.cpp/releases/download/b5130/whisper-bin-ubuntu-x64.tar.gz](https://github.com/ggml-org/whisper.cpp/releases/download/b5130/whisper-bin-ubuntu-x64.tar.gz) | [manager.go:339](<../../internal/modelmanager/manager.go#L339>) |
| whisper-runtime | windows/arm64 | available | 206 | release-assets.githubusercontent.com | 4361895 | [https://github.com/ggml-org/whisper.cpp/releases/download/b5130/whisper-bin-win-cpu-arm64.zip](https://github.com/ggml-org/whisper.cpp/releases/download/b5130/whisper-bin-win-cpu-arm64.zip) | [manager.go:342](<../../internal/modelmanager/manager.go#L342>) |
| whisper-runtime | windows/amd64 | available | 206 | release-assets.githubusercontent.com | 8573270 | [https://github.com/ggml-org/whisper.cpp/releases/download/b5130/whisper-bin-x64.zip](https://github.com/ggml-org/whisper.cpp/releases/download/b5130/whisper-bin-x64.zip) | [manager.go:341](<../../internal/modelmanager/manager.go#L341>) |

## Local network environment

Transport: system curl with OS certificate trust; TLS and hostname verification are enabled. This audit used direct HTTPS for each request (`--noproxy '*'`), without changing environment or persistent proxy settings.

Default-proxy control probes (HEAD only; these do not override the direct asset results):

- `api.nuget.org`: HTTP `None`, curl exit `60`, `tls_error`.
- `github.com`: HTTP `None`, curl exit `60`, `tls_error`.
- `huggingface.co`: HTTP `None`, curl exit `60`, `tls_error`.

## Relevant existing tests

- [manager_test.go](<../../internal/modelmanager/manager_test.go>): download/hash/config behavior and ONNX NuGet source.
- [archive_integration_test.go](<../../internal/modelmanager/archive_integration_test.go>), [archive_symlink_test.go](<../../internal/modelmanager/archive_symlink_test.go>), [archive_test.go](<../../internal/modelmanager/archive_test.go>): native runtime extraction.
- [local_summary_test.go](<../../internal/modelmanager/local_summary_test.go>): llama runtime and Vulkan cards, diarization embedding cards.
- [models_recommended_test.go](<../../internal/server/models_recommended_test.go>): exact recommended model set.
- [models_local_test.go](<../../internal/server/models_local_test.go>): local model activation, preserves configured remote endpoint.
- [models_resources_test.go](<../../internal/server/models_resources_test.go>): model resource requirements.

The HTTP audit does not replace these local correctness tests.
