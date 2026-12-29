# Third-Party Notices

`threads-instagram-mcp` incorporates or links the following third-party open-source components:

## Go Modules

- **`github.com/go-pdf/fpdf`** — MIT License
  Pure-Go PDF document generator used by `internal/analytics/pdf` for branded creator Media Kit exports.
  Source: https://github.com/go-pdf/fpdf

- **`golang.org/x/image`** — BSD-3-Clause License
  Pure-Go WebP image decoder (`golang.org/x/image/webp`) used by `internal/media/convert` and `internal/analytics/pdf`.
  Source: https://pkg.go.dev/golang.org/x/image

## Embedded Fonts

- **Istok Web (`IstokWeb-Regular.ttf`, `IstokWeb-Bold.ttf`)** — SIL Open Font License 1.1 (OFL-1.1)
  Copyright (c) 2008–2011, Andrey V. Panov (`panov@canopus.iacp.dvo.ru`).
  Embedded in gzip-compressed form under `internal/analytics/pdf/fonts/` to provide built-in Basic Latin, Latin-Extended, Cyrillic (`U+0400–U+04FF`), punctuation, and currency (`$ € £ ¥ ₽`) support in pure-Go PDF Media Kits without external font dependencies.
  Source: https://github.com/google/fonts/tree/main/ofl/istokweb
