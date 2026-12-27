# End-to-end tests

Playwright tests that run against the production Docker image and a throwaway Postgres container.

## Setup

You need Docker, and the dev shell from `flake.nix` (Go and gotestsum): run `nix develop`, or put `use flake` in `.envrc`.

Install the Playwright driver and Chromium. Repeat this whenever `playwright-go` is upgraded, because each version
needs a matching driver:

```bash
cd e2e
go run github.com/mxschmitt/playwright-go/cmd/playwright install chromium
```

On Debian or Ubuntu, add `--with-deps` to also install the system libraries Chromium needs.

`SESSION_KEY` and `TMDB_API_KEY` must be set (see `.envrc`). The movie search tests call the real TMDB API.

### NixOS

With `programs.nix-ld` enabled, point it at Chromium's libraries before running the tests:

```bash
export NIX_LD_LIBRARY_PATH="$(nix-build --no-out-link e2e/chromium-libs.nix)/lib:$NIX_LD_LIBRARY_PATH"
```

## Running

From the repository root:

```bash
make e2e                  # all tests
make e2e TEST=Login       # one test
make e2e headless=false   # with a visible browser
```
