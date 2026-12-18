# ADR-0001: Keep llama-server on mmap; no `--load-mode none`

**Date**: 2026-12-18
**Status**: accepted
**Deciders**: Guillermo Siliceo

## Context

The PC's llama.cpp router (`~/.config/llama-server/models.ini`, started by `after-reboot.linux.sh`) serves 35B-A3B MoE models of about 22 GB on a 12 GB RTX 4070 at 128k context. `fit = on` moves some MoE experts to the CPU as tensor overrides, and every load logs:

```
llama_model_loader: tensor overrides to CPU are used with mmap enabled - consider using --load-mode none for better performance
```

With the default `load-mode auto` (mmap), those CPU experts are read from the memory-mapped GGUF in the page cache. With `none`, they are copied once into pinned CUDA host memory at load time, which makes host-to-GPU transfers during prompt batches faster.

The GPU is shared: gpu-gate unloads llama whenever mema (speech-to-text), tts or simple-enhance takes it, and the router keeps one model at a time (`--models-max 1`), so llama reloads on every model switch and every time it gets the GPU back.

## Benchmark (2026-12-18)

PC-linux, llama.cpp b1655 (`5dc06f60`), Huihui-CyberStrike-OffSec-35B-abliterated-i1-Q4_K_M, with the router child's own flags (`--ctx-size 131072 --cache-type-k q8_0 --cache-type-v q8_0 --fit on`, 4 slots). Each request: a 6,764-token prompt with `cache_prompt: false`, then 256 generated tokens (`ignore_eos`). Two server starts per mode, alternated, two requests per start, page cache warm. The GPU was held through gpu-gate's `/gpu-gate/hold` lease.

| Mode | Start | Load to /health | Prompt tok/s (req 1 / 2) | Generation tok/s (req 1 / 2) | Process RSS |
|---|---|---|---|---|---|
| auto (mmap) | 1 | 14.0 s | 398 / 407 | 42.2 / 42.3 | 21.3 GB, file-backed |
| none | 1 | 69.5 s | 565 / 585 | 40.7 / 42.4 | 13.5 GB, pinned |
| auto (mmap) | 2 | 23.8 s | 405 / 406 | 42.2 / 42.2 | 21.3 GB, file-backed |
| none | 2 | 41.2 s | 567 / 584 | 42.2 / 42.4 | 13.5 GB, pinned |

- `none`: prompt processing about **+44%** (≈405 → ≈580 tok/s). Generation is **unchanged** (≈42 tok/s).
- `none`: each load takes about **20–45 s longer** (41–70 s against 14–24 s). Disk isn't the cause, since the page cache was warm; the extra time goes into copying ~11 GB into pinned memory.
- mmap has a slow first request when the file isn't cached: right after the llama.cpp update, Qwen4's first chat ran at 6 tok/s prompt and 17.8 tok/s generation while pages were faulted in from the SATA SSD.

## Decision

Keep the default `load-mode` (mmap). Do not add `load-mode = none` to `models.ini`.

Switching what the VRAM holds quickly (another model, or handing the GPU to mema/tts and back) matters more than faster prompt processing. With `none`, every handoff back to llama would cost an extra 20–45 s, and generation speed would not improve at all.

## Alternatives considered

- **`load-mode = none` for every model**: +44% prompt processing on long contexts, at the cost of slower loads and ~13 GB of pinned RAM the kernel can't reclaim. Rejected for the load time.
- **`none` for only one model**: every load would still pay the extra time, so this was not pursued.

## Consequences

- The warning stays in the llama pane's log on every load. It is expected; this record is the reason.
- Long prompts (big pasted files, long Open WebUI chats, pi agents) are processed at ≈405 tok/s instead of ≈580.
- Revisit this if llama stops sharing the GPU, if loads get rarer, or if a later llama.cpp makes pinned loads faster. To re-measure, run the same A/B: a separate `llama-server --port 41999 … --load-mode auto|none` while holding `127.0.0.1:8792/gpu-gate/hold`.
