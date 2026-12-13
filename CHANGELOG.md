# Changelog

Notable changes are recorded here. Go module releases use `v`-prefixed
semantic version tags. Before v1.0.0, the public API may change.

## [0.2.4] - 2026-12-14

CI toolchain security update. No public API changes.

### Fixed

- Updated the Go 1.27 CI jobs to Go 1.27.5, resolving the standard-library
  vulnerability reported by `govulncheck` for Go 1.27.3.

## [0.2.3] - 2026-12-14

Stack-backed MakerNote tag parsing and reference-tool archive extraction
hardening. No public API changes.

### Changed

- Updated internal MakerNote numeric array decoding (`numbers`) to populate
  caller-owned stack arrays and `cameraSettingsDriveMode` to format with
  `strings.Builder` + `strconv.AppendUint`, further reducing `Open` heap
  allocations to 144–197 allocs/op on reference fixtures.

### Fixed

- Bounded `tools/reference` tar extraction with `io.LimitReader` and exact
  entry-size verification, tightened extracted directory/file permissions to
  `0750`/`0600`, removed deprecated `tar.TypeRegA`, and cleaned up test switch
  control flow.

## [0.2.2] - 2026-12-13

Parser allocation reduction, named TIFF/Olympus constants, checked conversion
helpers, tool error/TOCTOU hardening, and CI static-analysis gating. No public
API changes.

### Added

- Checked integer conversion helpers (`bounded.Uint64`, `bounded.Int64`) with
  unit tests and non-negative `uint64` accessors on `Limits`.
- Named classic TIFF, EXIF, and Olympus MakerNote tag constants and conservative
  accounting allowance constants in `constants.go`.
- CI `lint` job in `.github/workflows/ci.yml` running `golangci-lint` (default
  and `integration` tags, plus `fmt --diff`) and `govulncheck ./...`.

### Changed

- Cut `Open` heap allocations by 62%–71% (530–575 → 153–208 allocs/op on
  reference fixtures) via a per-IFD 64-byte chunked arena for inline TIFF values
  and stack-local error-path offset copies in `directory` / `ReadDirectory`.
- Reduced production `//nolint:gosec` directives from 68 to 31 via checked
  conversions and unified `fileExtent.overlaps`.
- Shared raw-decode reservation/ownership lifecycle via `decodeWithReservation`,
  hoisted the static `approvedProfiles` table, and switched `fault.Error.Error`
  to `strings.Builder`.

### Fixed

- Closed the remaining `os.OpenRoot` TOCTOU window in `tools/em5check` by
  passing `*os.Root` and relative paths into `check`.
- Fixed unchecked `Close`/`os.Remove`/`os.RemoveAll` errors in
  `tools/reference/main.go` and `tools/reference/main_test.go`, and aligned
  `cmd/orfinfo` on `errors.Join` for close errors.

## [0.2.1] - 2026-12-13

Static analysis configuration, maintainability refactoring, error-handling
hardening, and tool filesystem security improvements. No public API changes.

### Added

- Project-tailored `golangci-lint` v2 configurations: `.golangci.yml` for
  stock-binary correctness, security, formatting and standard-library-only
  dependency checks, plus `.golangci-report.yml` and `.custom-gcl.yml` for
  advisory complexity, style, modernization and NilAway audits.
- Static analysis usage and interpretation notes in `README.md`.
- Shared internal layout, operation, camera, and diagnostic constants in
  `constants.go`.

### Changed

- Decomposed high-complexity parser, planner, profile-lookup, MakerNote,
  preview, decoder, renderer, and tool functions into smaller focused helpers.
- Renamed internal `internal/fault` sentinel errors to `Err*` (`ErrNotORF`,
  `ErrUnsupported`, `ErrCorrupt`, `ErrTruncated`, `ErrLimit`, `ErrCalibration`,
  `ErrOptions`, `ErrNoPreview`) and simplified infallible `bounded.Account.Close`.
- Modernized unit and integration tests (`WaitGroup.Go`, integer `range`,
  `errors.AsType`, `slices.Contains`), checked close/constructor errors across
  examples and tests, and formatted the codebase with `gofumpt`/`goimports`.

### Fixed

- Scoped private E-M5 corpus traversal in `tools/em5check` with `os.OpenRoot`
  to avoid symlink TOCTOU traversal during directory walks, and tightened
  generated directory/file permissions in `tools/rendergolden` (`0750`/`0600`).
- Preserved wrapped error matching (`errors.Is` / `errors.AsType`) for preview
  EOF detection and legacy decoder error locations, checked `NewBudget` errors
  in `operationAccount`, joined close errors in CLI/tools, and replaced
  `fmt.Sprint` with `strconv.FormatUint` in MakerNote drive-mode formatting.

## [0.2.0] - 2026-11-12

Cooperative cancellation and enforced shared memory budgets for in-process
RAW pipelines. This minor release includes breaking pre-1.0 API changes.

### Changed

- Require `context.Context` in `Open`; extend cooperative cancellation through
  bounded reads, metadata parsing, descriptor sorting and inner pixel loops.
- Enforce race-safe shared live-buffer budgets across File, RAW, preview and
  rendering lifetimes, in addition to existing per-operation limits.
- Require explicit `Close` on File and returned RAW/preview/render handles.
  Render returns `*RenderedImage` exposing its standard `*image.NRGBA64`.
- Metadata diagnostics are borrowed read-only; use `Clone` for an explicitly
  caller-owned snapshot. See the [migration and safety contract](docs/in-process-safety.md).

### Added

- Caller-owned `Budget` with atomic limit/current/peak reservation statistics,
  inherited across Open, decoding and rendering or shared across worker pools.
- Pre-allocation reservations for combined output/scratch buffers and
  conservative parser storage, with retained-output and shared-metadata lifetimes.
- Deterministic cancellation/deadline, allocation-rejection, overflow,
  concurrent-budget and ownership-cleanup tests, plus full-resolution fixture
  cancellation checks and before/after benchmarks.
- A compilable timeout/budget pipeline example and documentation of ownership,
  concurrency, cancellation latency and memory-accounting coverage.

### Limitations

- Cancellation cannot interrupt an already blocked arbitrary `ReaderAt`,
  allocation/GC pauses or downstream encoders. Reservations remain live while
  a read is blocked; no read-abandoning helper goroutines are introduced.
- Budgets bound accounted buffers, not exact Go heap/RSS, caller-owned copies
  or all dependency allocations. They do not replace subprocess isolation
  against fatal runtime failures or all memory exhaustion.
- Close invalidates result data and aliases and must not overlap their use.
  Camera/layout scope and the unmet historical certification gate are unchanged.

## [0.1.0] - 2026-11-12

Initial evidence-scoped release of the pure-Go Olympus ORF library and tools.

### Added

- Bounded ORF/TIFF and Olympus MakerNote parsing, metadata snapshots,
  per-operation capabilities and original embedded JPEG extraction.
- Exact 12-bit sensor decoding for evidenced `olympus-word16le-high12`
  and `olympus-legacy-predictive12` layouts, returning caller-owned,
  unprocessed full-sensor samples.
- Olympus OM-D E-M5 / S0036 support for the observed 4640x3472 RGGB legacy
  predictive layout and 26 normal, sequence and bracket mode tuples,
  including four-value white-balance metadata and scoped calibration.
- Independent calibrated Bayer rendering to opaque 16-bit sRGB NRGBA64,
  with black/white normalization, white balance, bilinear demosaicing,
  color conversion, exposure, active crop and EXIF orientation.
- `orfinfo` for deterministic metadata/capabilities JSON and `orfexport`
  for original previews, headerless u16le RAW and 16-bit PNG output.
  Exports publish complete new files without overwriting existing outputs.
- Explicit resource limits, typed errors, cancellation checks, independent
  result ownership and concurrent operations on immutable, safe inputs.
- Synthetic unit and fuzz tests, licensed public RAW reference fixtures,
  frozen rendering regressions, integration/race checks and portable CI.
- Development-only pinned reference tooling and an explicit private E-M5
  corpus validation workflow; private photographs are not distributed.
- API examples, rendering and layout contracts, provenance and third-party
  licensing documentation.

### Fixed

- Cross-architecture rendered-regression checks honor the documented
  calibration profile-stage tolerance.

### Requirements and limitations

- Requires Go 1.26 or newer. The production module uses only the standard
  library and works with `CGO_ENABLED=0`; native reference tools are
  development-only.
- Licensed LGPL-2.1-only, with attributed LibRaw-derived implementation;
  this is not represented as a clean-room implementation.
- Active development targets only the evidenced E-M5/S0036 files.
  Existing E-1, E-400, E-410 and E-510 paths remain historical compatibility
  behavior, not camera-wide support or certification.
- Unknown identities, modes, geometries and codecs remain unsupported.
  Newer 12/14-bit codecs, ORI, high-resolution/stacked images, non-Bayer
  sensors and non-ORF formats are outside this release's scope.
- Rendering requires evidenced calibration/crop or explicit overrides.
  E-1/E-400 profile white levels are estimates and require explicit consent.
  Rendered PNGs are not claimed to match camera JPEGs or LibRaw postprocessing.
- No camera-wide certification is claimed. Historical four-camera M1+M2
  certification requirements remain unmet; this initial release does not
  waive them or turn duplicate private files into independent captures.

See the [E-M5 contract](docs/em5.md), [rendering contract](docs/rendering.md)
and [historical readiness report](docs/release-readiness.md) for exact scope,
recorded validation and remaining limitations.

[0.2.4]: https://github.com/otuschhoff/libraw-go/compare/v0.2.3...v0.2.4
[0.2.3]: https://github.com/otuschhoff/libraw-go/compare/v0.2.2...v0.2.3
[0.2.2]: https://github.com/otuschhoff/libraw-go/compare/v0.2.1...v0.2.2
[0.2.1]: https://github.com/otuschhoff/libraw-go/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/otuschhoff/libraw-go/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/otuschhoff/libraw-go/releases/tag/v0.1.0
