# BACKUPER

A retro, neon-colored terminal backup tool for Linux and WSL. It is a single
static binary. The only runtime dependency is `rsync`.

```
██████╗  █████╗  ██████╗██╗  ██╗██╗   ██╗██████╗ ███████╗██████╗
██╔══██╗██╔══██╗██╔════╝██║ ██╔╝██║   ██║██╔══██╗██╔════╝██╔══██╗
██████╔╝███████║██║     █████╔╝ ██║   ██║██████╔╝█████╗  ██████╔╝
```

## What it does

- **Jobs**: each job backs up one folder to one prepared target.
- **Interactive first run**: before the first backup, it scans the source.
  It flags big files (default ≥ 500 MiB) and regenerable folders, such as
  `node_modules`, `.venv`, `__pycache__`, caches, conda `pkgs` and Nextflow
  `work/` dirs. You mark each one KEEP or SKIP, or press `N` to skip everything
  like it (`node_modules/`, `*.iso`) in that job.
- **Remembered choices**: once the first run succeeds, the job is *ready* and
  can run unattended. If a scheduled run finds new big files, it backs them up
  anyway (the safe default) and queues them as **TO REVIEW** for the next time
  you open the TUI.
- **Two modes**, chosen per job:
  - `mirror`: `backuper/<job>/current/` is kept identical to the source.
    Files deleted or overwritten at the source move to `trash/<date>/`. The
    newest N trash generations are kept.
  - `snapshot`: `backuper/<job>/snapshots/<date>/` holds a full browsable copy
    for each run. Unchanged files are hard links, so a run only costs the space
    of what changed. Interrupted snapshots resume. The newest N are kept.
    This mode needs hard links, which ext4 and NTFS support but exFAT/FAT do not.
- **Drive preparation**:
  - Mark any mounted drive or folder as a target. This writes a small
    `.backuper/` marker with a stable ID, so the drive is still recognized if
    it comes back as a different letter or path.
  - Optionally format a disk as ext4 (Linux, supports snapshots) or exFAT
    (Windows/Mac readable). The app shows the exact root script first, and you
    must type the device name to confirm. System, virtual, swap and mounted
    disks are never offered.
  - On WSL it can mount a Windows drive letter (`W`).
- **Schedule**: one key installs a systemd user timer that runs
  `backuper run --auto` hourly, daily or weekly. The timer catches up on runs
  missed while the machine was off. If systemd isn't available, it falls back
  to cron. Jobs whose drive isn't plugged in are skipped.

## Install

```bash
sudo apt install rsync          # if missing
make install                    # builds and copies to ~/.local/bin/backuper
backuper
```

Building needs Go ≥ 1.22. Run `make dist` to produce static binaries for amd64
and arm64 that you can copy to any Linux machine.

## Command line

```
backuper                          the TUI
backuper run --auto               run every ready + auto job (what the timer does)
backuper run <job>                run one job now, no UI (once its first run was done interactively)
backuper list
backuper schedule daily|hourly|weekly|off|status
```

Config lives in `~/.config/backuper/config.json`. Logs go to
`~/.local/state/backuper/logs/`; the newest 50 are kept.

## WSL notes

- USB drives normally appear as `/mnt/<letter>` (Windows filesystem). If one
  doesn't, press `W` on the Drives screen to mount its letter.
- Snapshot mode works on NTFS drives through WSL (hard links are supported).
- To format a disk as ext4, first attach it raw from an **admin** PowerShell:
  `wsl --mount \\.\PHYSICALDRIVE<n> --bare`. Then press `R` on the Drives
  screen.
- Scheduled runs only happen while WSL is running. Missed runs are caught up
  the next time WSL starts.

## Layout

```
main.go                   CLI entry
internal/config           jobs + settings (JSON, file-locked updates)
internal/scan             source walk, big-file / junk detection, exclude matcher
internal/engine           rsync runner (mirror / snapshot), run lock, auto runs
internal/target           target markers, mount discovery, disk listing, format script
internal/schedule         systemd timer / cron install
internal/tui              Bubble Tea screens and the neon theme
```
