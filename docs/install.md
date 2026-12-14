# Install

HumanGPT ships as a single static binary with no runtime dependencies, or as a small Docker container.

## Install script (Linux and macOS)

```sh
curl -fsSL https://raw.githubusercontent.com/raydenhui/HumanGPT/main/install.sh | sh
```

Set these environment variables to customize the install:

- `HUMANGPT_VERSION`: Release tag to install (default `latest`, for example `v2.0.0`).
- `HUMANGPT_INSTALL_DIR`: Target directory (default `/usr/local/bin` as root, `~/.local/bin` otherwise).
- `HUMANGPT_BASE_URL`: Mirror base URL that serves the archive and `checksums.txt`.

The script downloads the matching archive, checks its SHA-256 sum against `checksums.txt`, and installs `humangpt`.

## GitHub Releases (Linux, macOS, Windows)

Download the archive for your OS and CPU architecture from [GitHub Releases](https://github.com/raydenhui/HumanGPT/releases) and extract `humangpt` (or `humangpt.exe` on Windows). Verify the checksum with `checksums.txt`:

```sh
sha256sum -c --ignore-missing checksums.txt
```

## Go toolchain

Install directly with Go 1.24 or newer:

```sh
go install github.com/raydenhui/HumanGPT/cmd/humangpt@latest
```

## Docker and Docker Compose

Build and run the headless server (`humangpt serve`) with persistent SQLite storage in the `humangpt-data` volume:

```sh
docker compose up -d
```

Attach the TUI from your host binary or a second container:

```sh
humangpt attach http://127.0.0.1:8000
# Or inside Docker Compose:
docker compose run --rm tui
```

You can also run the published container image directly:

```sh
docker run --rm -p 8000:8000 -v humangpt-data:/data ghcr.io/raydenhui/humangpt:latest
```

To use a YAML rules file or record/replay fixtures inside Docker, bind-mount them into `/data` (or another path) and set `RULES_FILE`, `RECORD_DIR`, or `REPLAY_DIR`.

## Build from source

```sh
make go-build
./bin/humangpt
```
