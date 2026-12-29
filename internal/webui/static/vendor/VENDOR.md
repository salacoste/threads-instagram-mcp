# Vendored Frontend ESM Dependencies (`internal/webui/static/vendor/`)

Zero-build, zero-CDN ES modules bundled into the `threads-instagram-mcp` binary via `//go:embed`.
All sourceMappingURL comments were stripped and `preact-hooks.mjs` was patched to use a relative `./preact.mjs` specifier for native browser ES module loading without a bundler.

| File | Upstream Package & Version | SPDX License | SHA-256 |
|---|---|---|---|
| `preact.mjs` | `preact@10.25.4` (`dist/preact.module.js`) | `MIT` | `96435aa9839eca0e259241b76d78e17308eb7d7efd84348e8761bbb22a8dabcd` |
| `preact-hooks.mjs` | `preact@10.25.4` (`hooks/dist/hooks.module.js`, relative `./preact.mjs` import) | `MIT` | `84ed1a8786e3ff8168d18cd47b6c807d2ff149504037412172859add0e84369d` |
| `htm.mjs` | `htm@3.1.1` (`dist/htm.module.js`) | `Apache-2.0` | `ab33dd3f38059b9be4d5f5350128eefb2356639c4e0bbe9d9e8b3ba75847e9e4` |
| `signals.mjs` | `@preact/signals-core@1.8.0` (`dist/signals-core.module.js`) | `MIT` | `af71ff10fda5bb55ebf24755b0d4d949985f6ba6afef63ad2c72854f2d46c4f2` |
| `sortable.mjs` | `sortablejs@1.15.6` (`modular/sortable.esm.js`) | `MIT` | `6c9b20f666b97a0d3577088eed380b9d2a522c61daac2be464c8c13672a7b2f2` |
