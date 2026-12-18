# lazyadb

A lazydocker-style terminal UI for a **fleet** of Android devices — every
attached phone, tablet, emulator, and wireless target in one keyboard-driven
panel, with their logcat streams merged into a single tagged view.

## Why another adb TUI

There are already several good single-device adb TUIs. Every one of them
rebuilds the same dashboard: pick a device, then look at its logcat, its
shell, its files. Above them sits a cliff — self-hosted device-farm web apps
(STF/Device Farmer) and paid SaaS device clouds.

The gap is in between: *"I have six devices on a USB hub and over wireless
debugging, and I want one panel."* lazyadb is fleet-first. The device set is
the primary object, not a dropdown you choose from before the real UI starts.

## Status

Early. What works today:

- **Fleet discovery** — continuous `adb devices -l` polling; devices appearing
  and disappearing are picked up without a restart. USB and wireless
  (`host:port`) targets are treated identically.
- **Merged logcat** — one tail per online device, interleaved into a single
  stream with a per-device color-coded column, so you can watch the whole
  fleet react to the same action at once. A device's first tail replays the
  last 200 lines it holds; when it drops and comes back, the new tail starts
  at the newest line, so a reconnect doesn't flood the view with its backlog.
- **Stack traces survive merging** — a Java trace is many consecutive lines,
  and interleaving two devices' output shreds both of them. Frames are folded
  back onto the line that threw, per process on each device, so a trace stays
  one collapsible entry no matter what else was arriving at the time, from
  another device or from another app on the same one. `enter` expands it.
- **Scrollback** — `tab` moves the keyboard into the log: `j`/`k` to move,
  `^u`/`^d` to page, `g`/`G` for top and bottom. Reaching the bottom resumes
  following the tail, so you never get stranded in the past. With `-mouse`,
  the wheel scrolls the log (or the device list, over that panel).
- **Level filter** — `e` cycles all → warnings → errors.
- **Scope** — `a` cycles the log between the whole fleet, just the selected
  device, and each [device group](#device-groups), without dropping the
  other tails. Installs (`i`) go to the same scope.
- **Filter, pause, clear** — substring filter across message and tag, pause to
  read, clear to reset.
- **Follow one app across the fleet** — add `pkg:com.example.app` to the
  filter to keep that app's lines from every device at once. A PID can't do
  this: it is a different number on each phone and changes when the app
  restarts. lazyadb names each line's process as it arrives (from
  ActivityManager's "Start proc" lines, and `ps` for anything already
  running), so the filter follows a crash and relaunch with no gap and still
  shows the lines of the process that died. It matches the app's own process
  and its `:name` processes; end with `*` for a prefix
  (`pkg:com.example.app*` also takes `com.example.app.debug`), and repeat the
  token for several apps. Lines other processes log *about* the app, such as
  ActivityManager's, are not the app's own; find those by text.
- **Filter by PID** — `pid:3121` keeps one process's lines (repeat it for
  several); each line's tag shows its PID, as logcat does. PIDs are per
  device, so pair it with `a` to scope to one device. With `pkg:` tokens it
  adds to them.
- **Per-device mute** — `p` on a device in the device panel mutes it: its tail
  keeps running but its lines are dropped (not held back for later) until you
  press `p` again, and the panel marks it `[muted]`. For when one device is
  drowning out the rest.
- **Wireless pairing** — `w` opens a pairing panel that discovers devices over
  mDNS, takes the pairing code, and then *finds the connect port itself*. The
  port a device shows you for pairing is not the port you connect on, so by
  hand this means pairing and then digging the other port out of `adb mdns
  services`. Manual address entry is there too, because mDNS does not survive
  most corporate wifi.
- **QR-code pairing** — `p` in the pairing panel shows a QR code to scan from
  the phone's *Wireless debugging → Pair device with QR code* (Android 11+).
  The code carries a one-off service name and password; lazyadb waits up to
  two minutes for the phone to advertise that name over mDNS, then runs
  `adb pair` with the password and attaches as above. It needs nothing beyond
  the `adb` binary, but the host must receive mDNS (UDP 5353) from the phone:
  on Fedora, allow it with `sudo firewall-cmd --permanent --add-service=mdns
  && sudo firewall-cmd --reload`. lazyadb checks `adb mdns check` first and
  says so when discovery is down or sees nothing at all.
- **Reattaching to known devices** — paired devices are remembered and
  reconnected at startup. Pairing survives a reboot but the *connection* does
  not, and the connect port is dynamic, so reattaching follows the device's
  mDNS identity to wherever it is now rather than retrying a saved address
  that has usually gone stale. The saved address is kept as the fallback for
  when mDNS is unavailable, and is rewritten whenever a device turns up
  somewhere new.
- **Known devices stay visible** — the pairing panel lists remembered devices
  that are not advertising (asleep, on another network, or behind wifi that
  drops mDNS) under "Known, not advertising", with when each was last seen.
  `enter` tries the saved address directly and `d` forgets the device. A
  device that *is* advertising is listed once, under its live address.
- **Parallel install** — `i` installs an APK to every online device at once,
  with per-device results. One device failing never aborts the others.
- **Screenshots** — `s` saves a screenshot of every online device in the
  current scope at once, into a directory you name, with each device's
  result on its row. See [Screenshots](#screenshots).
- **getprop diff** — `lazyadb props` reads `getprop` from every device at
  once and lists only the properties that differ between them, after a
  curated set that is always shown: manufacturer, model, Android release, API
  level, security patch, ABIs, build fingerprint, and build type. A device
  that is unauthorized, offline, or drops part-way through is reported as not
  read and the rest still are. `-prefix ro.build.` narrows it, `-all` adds the
  properties every device agrees on, and `-json` is for scripts.
- **Fan-out shell** — `lazyadb shell CMD` runs one command on every device at
  once and reports per device: its exit status and how long it took, then
  the output, with devices that printed the same thing (and exited the same
  way) shown once under the list of those devices, then a count of ok,
  failed, and unreachable devices. The exit status is the command's own on
  every device, including ones too old for adb to pass it on. `-json` is for
  scripts.
- **Device groups** — name a set of devices once and use it with `-g NAME`
  on `props` and `shell`. A group lists serials, rules that pick devices by
  what they are (`manufacturer=samsung transport=usb`), or both.
  `lazyadb groups` shows what each group comes to on the devices attached
  now, members that are not attached included, and `lazyadb groups save
  NAME SERIAL...` saves a selection. A device on wifi is saved by its
  `ro.serialno`, so the group still finds it after the port changes. See
  [Device groups](#device-groups).
- **MCP server** — `lazyadb mcp` serves the fleet to an agent (Claude Code,
  Claude Desktop, or any [Model Context
  Protocol](https://modelcontextprotocol.io) client) over stdio: device and
  group listings, getprop, the props diff, and a logcat snapshot, with the
  same `serials`/`groups` selection and per-device reporting as the CLI.
  Running commands on devices is off unless the server is started with
  `-allow-shell`, and even then the agent has to name the devices. See
  [MCP server](#mcp-server).

Devices that are `offline` or `unauthorized` are listed with their state but
not tailed.

## Install

lazyadb needs `adb` (Android platform-tools) on your `PATH`.

### Prebuilt release

[GitHub Releases](https://github.com/KevinTCoughlin/lazyadb/releases) carry
archives for Linux, macOS, and Windows, each on amd64 and arm64, starting
with v0.1.0. Download the archive for your machine and `checksums.txt` from
the same release. Run the check in the download directory and substitute
the exact name of your archive. Only unpack it if the check prints
`OK` for that file.

Linux:

```bash
archive=lazyadb_0.4.0_linux_amd64.tar.gz
awk -v file="$archive" '$2 == file' checksums.txt | sha256sum -c -
```

macOS (Apple Silicon):

```bash
archive=lazyadb_0.4.0_darwin_arm64.tar.gz
awk -v file="$archive" '$2 == file' checksums.txt | shasum -a 256 -c -
```

Windows (PowerShell):

```powershell
$archive = 'lazyadb_0.4.0_windows_arm64.zip'
$hash = (Get-FileHash -LiteralPath $archive -Algorithm SHA256 -ErrorAction Stop).Hash
if ((Get-Content -LiteralPath checksums.txt) -notcontains "$hash  $archive") {
    throw "Missing or mismatched checksum for $archive"
}
"$archive OK"
```

Windows archives are `.zip`; the others are `.tar.gz`. Put the `lazyadb`
binary on your `PATH`. `lazyadb --version` prints the release version,
commit, and build date.

### From source

```bash
go install github.com/kevintcoughlin/lazyadb/cmd/lazyadb@latest
```

`go install` requires Go 1.28rc1+; the module and CI use Go 1.28rc1.
A source build that is not a module version reports `dev` until release
`-ldflags` fill it in.

Built on [Bubble Tea](https://github.com/charmbracelet/bubbletea) with
[Bubbles](https://github.com/charmbracelet/bubbles) for the scrolling viewport
and text inputs. The logcat parsing and stack-trace folding are ours: there is
no importable Go logcat parser, and the Go stack-trace libraries parse
goroutine dumps, which are a different format entirely.

## Usage

```bash
lazyadb                      # tail every attached device
lazyadb --version            # print version, commit, and build date
lazyadb -adb /opt/adb        # use a specific adb binary
lazyadb -poll 5s             # re-scan for devices less aggressively
lazyadb -mouse               # scroll with the mouse wheel
lazyadb props                # getprop diff across every attached device
lazyadb props SERIAL SERIAL  # ... across just these devices
lazyadb props -prefix ro.build.,ro.product. -all   # every build/product property
lazyadb props -json          # the same report as JSON
lazyadb shell getprop ro.build.version.sdk          # run on every device
lazyadb shell 'dumpsys battery | grep level'        # pipes run on the device
lazyadb shell -s SERIAL,SERIAL -timeout 2m CMD      # just these devices
lazyadb shell -json CMD                             # the report as JSON
lazyadb groups                                      # list groups and their devices
lazyadb groups save lab SERIAL SERIAL               # save a selection as a group
lazyadb shell -g lab -g emus CMD                    # run on groups (with -s too)
lazyadb props -g lab                                # getprop diff across a group
lazyadb mcp                                         # MCP server on stdio, read-only tools
lazyadb mcp -allow-shell                            # ... plus run_shell on named devices
```

`lazyadb props` on a fleet where one phone is not yet authorized and another
dropped off wireless debugging part-way through:

```
2 of 4 devices read
  192.168.1.40:37155  not read: adb -s 192.168.1.40:37155 shell getprop: exit status 1: error: closed
  R5CT30XXXXX         SM_A166U1
  ZY22XXXXXX          not read: unauthorized
  emulator-5554       sdk_gphone64_arm64

KEY PROPERTIES
* ro.product.manufacturer
    R5CT30XXXXX         samsung
    emulator-5554       Google
* ro.product.model
    R5CT30XXXXX         SM-A166U1
    emulator-5554       sdk_gphone64_arm64
* ro.build.version.release
    R5CT30XXXXX         16
    emulator-5554       15
* ro.build.version.sdk
    R5CT30XXXXX         36
    emulator-5554       35
  ro.product.cpu.abi  arm64-v8a  (all)
...

OTHER DIFFERENCES (4)
* persist.sys.boot.reason.history
    R5CT30XXXXX         reboot,device_locked_3days,1796922313
                        reboot,device_locked_3days,1796574980
    emulator-5554       (unset)
* ro.debuggable
    R5CT30XXXXX         0
    emulator-5554       1
...
```

A property one device lacks shows as `(unset)`, which is not the same as an
empty value (`""`); in the JSON, an unset property has no entry in that
property's `values`. `props` exits non-zero only when no device could be
read.

`lazyadb shell getprop ro.build.version.sdk` on the same fleet. The device
lines come first, then the output once per distinct result, then the
summary:

```
  192.168.1.40:37155  unreachable   0.30s  adb -s 192.168.1.40:37155 shell: exit status 1: error: closed
  R5CT30XXXXX         exit 0        0.06s
  ZY22XXXXXX          unreachable          unauthorized
  emulator-5554       exit 0        0.00s
  emulator-5556       exit 0        0.00s

==> emulator-5554, emulator-5556 (exit 0) <==
35

==> R5CT30XXXXX (exit 0) <==
36

3 ok, 0 failed, 2 unreachable (5 devices, 0.30s)
```

How `shell` behaves at the edges:

- **The command** is one string for the device's `sh`, as with `adb shell`:
  the words are joined with spaces, so quote pipes, redirections, and `$`
  to keep them from your own shell. Flags end at the first word of the
  command, so `lazyadb shell ls -l` passes `-l` to `ls`.
- **Exit status** comes from the command itself. lazyadb runs it in a child
  `sh -c` and has the outer shell print `$?` behind a one-off marker, so it
  is right on devices before Android 7.0 too, where `adb shell` always exits
  0. A device whose connection drops before the status arrives is
  *unreachable*, and keeps whatever output it had sent.
- **stdin** is not forwarded: the command reads end-of-file.
- **Output** is capped per device at `-max-output` bytes (64 KiB) of stdout,
  and the same of stderr; the rest is counted, and a marker says how much
  was left out. stderr is shown under `[stderr]`; a device without the
  shell protocol merges it into stdout. CRLF line endings from older
  devices become LF, and control characters are shown, not obeyed. Output
  that is not text (a NUL byte, or not UTF-8) is reported by size and
  SHA-256; fetch the bytes themselves with `adb exec-out`.
- **Timeouts** are per device (`-timeout`, 30s; `0` for none). On a device
  without the shell protocol the command may keep running after lazyadb
  gives up on it.
- **Exit status of lazyadb**: 0 when the command exited 0 on every device
  that could be reached, 1 when it failed or timed out on any of them or
  when no device could be reached. As with `props`, an unreachable device is
  reported but does not on its own fail the run.

In the JSON, each device has its `outcome` (`ok`, `failed`, `unreachable`,
`timeout`, `canceled`), `exit_code` (`null` when unknown), `duration_ms`,
and `stdout`/`stderr` with their text, byte count, and whether they were
truncated; `groups` lists the devices with identical results.

### Device groups

Groups live in `groups.toml` in the lazyadb config directory, next to the
remembered wireless devices: `$XDG_CONFIG_HOME/lazyadb/` (or
`~/.config/lazyadb/`) on Linux, `~/Library/Application Support/lazyadb/`
on macOS, `%AppData%\lazyadb\` on Windows. `-groups-file PATH` points
elsewhere.

```toml
[groups.desk]
description = "the USB hub"
# 3A2B1CXXXXXX was attached as 192.168.1.40:41234
serials = ["R5CT30XXXXX", "3A2B1CXXXXXX", "ZY22XXXXXX", "OLD9XXXXXX"]

# Anything Google, plus every emulator.
[groups.google]
match = ["manufacturer=google", "transport=emulator"]

[groups.debug]
match = ["ro.build.type=userdebug"]

[groups.a16s]
match = ["model='SM-A16*' transport=usb"]
```

A device is in a group if its serial is listed or it matches **any one**
of the `match` rules. Within a rule, every `KEY=VALUE` term must hold.

- **Keys**: `transport` (`usb`, `wifi`, or `emulator`, read from the adb
  serial), `model`, `manufacturer`, `serialno` (short for
  `ro.product.model`, `ro.product.manufacturer`, `ro.serialno`), or any
  property name with a dot in it.
- **Values** ignore case. A trailing `*` matches any rest, so
  `ro.debuggable=*` means "set at all". Quote a value with spaces in `'`
  or `"`: `model='Pixel 8 Pro'`.
- **Serials** match a device's adb serial, or failing that its
  `ro.serialno`. A wifi device's adb serial is `host:port` (or an mDNS
  name), and the port changes on every reconnect, so `groups save` stores
  a wifi device's `ro.serialno` instead when it is attached, with a
  comment saying which address it was. A wifi address saved while the
  device is away is kept as given, with a warning. Rules and serials that
  are not attached USB serials need each online device's properties, so
  only then does lazyadb read `getprop` from them first.

`lazyadb groups`:

```
groups in /home/me/.config/lazyadb/groups.toml

a16s  1 device
  match model=SM-A16* transport=usb
  R5CT30XXXXX         device        SM_A166U1             by model=SM-A16* transport=usb

debug  1 device
  match ro.build.type=userdebug
  emulator-5554       device        sdk_gphone64_arm64    by ro.build.type=userdebug

desk  3 of 4 attached  (the USB hub)
  R5CT30XXXXX         device        SM_A166U1
  ZY22XXXXXX          unauthorized
  192.168.1.40:41234  device        Pixel_8_Pro           via ro.serialno 3A2B1CXXXXXX
  OLD9XXXXXX          not attached

google  2 devices
  match manufacturer=google
  match transport=emulator
  emulator-5554       device        sdk_gphone64_arm64    by manufacturer=google
  192.168.1.40:41234  device        Pixel_8_Pro           by manufacturer=google
```

`lazyadb shell -g a16s,google getprop ro.build.version.sdk` then runs on
the three devices those two groups come to:

```
  192.168.1.40:41234  exit 0   0.04s
  R5CT30XXXXX         exit 0   0.07s
  emulator-5554       exit 0   0.02s

==> 192.168.1.40:41234, R5CT30XXXXX (exit 0) <==
36

==> emulator-5554 (exit 0) <==
35

3 ok, 0 failed, 0 unreachable (3 devices, 0.07s)
```

How groups behave at the edges:

- `-g` is repeatable and takes commas; groups and `-s` serials add up, and
  a device in several of them runs once. A listed serial that is not
  attached is reported as `not attached`, as with `-s`.
- An unknown group name fails before anything runs, listing the groups
  there are. A group with no members, or one that matches nothing attached,
  is noted on stderr; the run fails only if nothing at all is selected.
- A malformed file is an error with its `file:line`, for TOML mistakes and
  for unknown keys or bad rules alike, so a typo never quietly selects the
  wrong devices. lazyadb never rewrites a file it cannot parse.
- `groups save` appends a new `[groups.NAME]` table and never re-encodes
  the file, so comments and layout stay. An existing group needs
  `-replace`, which rewrites only that group's `serials` line. Every edit
  is parsed back and compared before it is written; one that would change
  anything else is refused with a request to edit by hand. The write goes
  through a temporary file and a rename, keeps the file's permissions
  (a new file is `0600`), follows a symlink to the real file (creating it
  if the link points nowhere yet), and gives up if the file changed while
  saving. Saves take turns through a `groups.toml.lock` file beside it,
  there only while one is saving, so parallel saves all land.
- **In the TUI**, `a` cycles the log's scope from the whole fleet to the
  selected device, then through each group in name order, and back to the
  fleet. Scoped to a group, the log shows its members' lines, `i` installs
  to its online members, and the device panel marks members with `●` and
  dims the rest. The log header says how many members are attached
  (`group desk · 3 of 4 attached`). A group with rules, or with serials
  that are not attached adb serials, reads `getprop` from each online
  device once, when you first scope to it: the header says `matching…`
  until the reads are back, and `i` waits for them. A device that leaves
  is read again when it returns, a device whose read failed is counted as
  `not read` and tried again on `r`, and a member that drops off (a phone
  that crashed and rebooted) keeps its lines in the group's log.
- The TUI reads `groups.toml` at startup and again on `r`, so a group
  saved with `lazyadb groups save` in another terminal shows up without a
  restart. A file that does not parse is reported in the status bar
  (`esc` dismisses it), and the groups that last parsed are kept; a scoped
  group that is gone from the file goes back to the whole fleet.

On a terminal narrower than 74 columns the device panel gives up columns
to the log, down to 14, and long names and serials end in `…`. Errors in
the status bar that do not fit keep their end, where adb puts the reason.

`-mouse` is off by default because once a program takes the mouse, most
terminals need a modifier (often `shift`) held to drag-select and copy text.

| Key | Action |
| --- | --- |
| `j` / `k` | move through the device list |
| `a` | cycle the scope: the whole fleet → the selected device → each device group → the fleet |
| `tab` | move the keyboard between the device list and the log |
| `j`/`k`, `^u`/`^d`, `g`/`G` | scroll the log (when focused) |
| mouse wheel | scroll the log or device list (with `-mouse`) |
| `enter` | expand or fold the selected stack trace |
| `e` | cycle minimum level: all → warnings → errors |
| `w` | open the wireless pairing panel (`enter` pairs/connects, `p` pairs with a QR code, `d` disconnects or forgets) |
| `i` | install an APK across the current scope |
| `s` | save a screenshot of each device in the current scope to a directory |
| `/` | filter by substring (message or tag), plus `pkg:NAME` and `pid:N` tokens; `enter` applies, `esc` clears |
| `p` | mute/unmute the selected device (device panel); pause the log (log panel) |
| `space` | pause the log |
| `c` | clear the buffer |
| `r` | rescan for devices now, and re-read `groups.toml` |
| `q` | quit |

### Screenshots

`s` asks for a directory, then captures the screen of every online device
in the scope (`a`: the fleet, the selected device, or a group) at once,
with `adb exec-out screencap -p`. The directory is created if it is not
there, and `~` is your home directory (`~` alone, or `~/` ahead of a path). The prompt starts from the last
directory you entered, so the next capture is `s`, `enter`.

- **Files** are named `MODEL_SERIAL_YYYYMMDD-HHMMSS.png`, for example
  `Pixel_10_FAKE10SERIAL01_20261216-031500.png`, with one timestamp for
  the whole capture. Each part keeps only letters, digits, `.`, and `-`, so
  a wifi device's `host:port` becomes `host_port`.
- **Never overwritten.** A name already taken gets `_001`, `_002`, and so
  on. Names are claimed atomically, so devices saving into one directory
  at once never collide.
- **Whole images only.** lazyadb checks that what the device sent is one
  complete PNG (every chunk present with a valid CRC, nothing after the
  end) before writing it. A capture that is cut short, or a device that
  prints an error instead (`screencap: not found`), fails with that reason
  and leaves no file. Each device has 30 seconds.
- **Per-device results.** The device panel shows `SCREENSHOT 2/3` and each
  row's `saved 1.2 MiB` or reason. The status bar shows the selected
  device's file name and pixel size, or its whole error. `esc` cancels
  captures still running, and dismisses the results once they are done.
- **Busy devices are skipped.** Pressing `s` again while some devices are
  still capturing takes the rest, and the prompt says how many are busy.
- **One fan-out at a time.** `s` waits for a running install and `i`
  waits for running captures. A finished install's results make way for
  the screenshots, and the other way round.

Screenshots show whatever is on the screen, including notifications and
personal data. Apps that block capture (`FLAG_SECURE`) come out black.

### MCP server

`lazyadb mcp` is a [Model Context Protocol](https://modelcontextprotocol.io)
server on stdin and stdout, built on the official
[`modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk).
The client starts it as a subprocess; you do not run it yourself. Global
flags go before `mcp`, as with the other commands.

Claude Code, for every project (drop `--scope user` for just this one):

```bash
claude mcp add --scope user lazyadb -- lazyadb mcp
```

Or check it into a project as `.mcp.json`:

```json
{
  "mcpServers": {
    "lazyadb": {
      "command": "lazyadb",
      "args": ["mcp"]
    }
  }
}
```

Claude Desktop uses the same `mcpServers` shape in
`claude_desktop_config.json`: in `~/.config/Claude/` on Linux,
`~/Library/Application Support/Claude/` on macOS, and `%APPDATA%\Claude\`
on Windows. It does not start from your shell, so it may not have your
`PATH`: give absolute paths to both lazyadb and adb, then quit and relaunch
it.

```json
{
  "mcpServers": {
    "lazyadb": {
      "command": "/absolute/path/to/lazyadb",
      "args": ["-adb", "/absolute/path/to/platform-tools/adb", "mcp"]
    }
  }
}
```

To let the agent run commands on devices, add `-allow-shell` after `mcp`
(`"args": ["mcp", "-allow-shell"]`, or `-- lazyadb mcp -allow-shell` for
`claude mcp add`).

| Tool | What it does | Arguments |
| --- | --- | --- |
| `list_devices` | every device adb knows: serial, state, transport (`usb`, `wifi`, `emulator`), model | none |
| `list_groups` | the groups in `groups.toml` and what each comes to now: members, why each is in, serials not attached | `groups` |
| `get_props` | getprop from each device | selection, `names`, `prefixes`, `timeout_seconds` |
| `diff_props` | the `lazyadb props -json` report | selection, `prefixes`, `all`, `timeout_seconds` |
| `read_logcat` | the newest log entries of each device, once (`logcat -d`), with traces folded and processes named | selection, `lines`, `filter`, `min_level`, `timeout_seconds` |
| `run_shell` | the `lazyadb shell -json` report; **only with `-allow-shell`** | selection (required), `command`, `timeout_seconds`, `max_output_bytes` |

The selection is `serials` and `groups`, lists that add up as `-s` and `-g`
do; an item may hold commas. Naming neither selects every attached device,
except for `run_shell`. `read_logcat`'s `filter` is the TUI's: text,
`pkg:NAME`, and `pid:N`. Its `lines` is passed to `logcat -t` (200 by
default, at most 2000), and `min_level` is `V`, `D`, `I`, `W`, `E`, or `F`.

Every answer is JSON, in the shapes of the `-json` output where there is
one, plus `notes` for what the CLI would print on stderr (an empty group, a
device that could not be matched against a rule). As on the command line,
one device that is unauthorized, offline, not attached, or failing does not
fail the call: its entry says why, and the rest still answer. A call fails
as a whole, with the reason as text, only when it cannot run at all: adb
missing, an unknown group, a bad argument, or nothing selected.

Safety:

- **Read-only by default.** Without `-allow-shell` the server cannot change
  anything on a device: there is no shell, install, reboot, or write tool.
- **`-allow-shell` is the whole gate.** `run_shell` runs any command the
  agent writes, which includes `reboot`, `pm uninstall`, and `rm`. Its
  description says so, and it is marked destructive for clients that ask
  before such calls. It needs `serials` or `groups` and never runs on every
  device by default, but an agent that lists the serials can name them all.
- **Bounded.** Every fan-out has a per-device timeout (`get_props`,
  `diff_props`, and `read_logcat` 15 seconds, `run_shell` 30, as on the
  command line; at most 10 minutes, and never unbounded). `run_shell` keeps
  64 KiB of stdout and of stderr per device unless asked for more, up
  to 1 MiB, and sends nothing on stdin.
- **What the tools return goes to the agent's model.** Logs and properties
  can hold account names, locations, and other personal data.
- stdout carries only the protocol; lazyadb's own messages go to stderr,
  which MCP clients keep in their logs.

## Architecture

```
cmd/lazyadb         entrypoint and flags
internal/adb        thin wrapper around the adb binary; no fleet state
internal/fleet      device set + one logcat tail per device, merged into one channel
internal/known      remembered wireless devices, persisted as JSON
internal/propdiff   getprop comparison across devices, as text or JSON
internal/collate    per-device report of one shell command, as text or JSON
internal/groups     device groups: the groups.toml file, match rules, saving
internal/selection  the devices a command runs on, from serials and groups
internal/mcp        MCP server: the fan-outs as tools for an agent
internal/logbuf     merged log buffer: trace folding, filtering, level
internal/ui         Bubble Tea front end
```

`internal/adb` deliberately knows nothing about the fleet, so it stays easy to
test and to swap for a pure-Go adb client later. `internal/fleet` owns all the
lifecycle: starting a tail when a device appears, cancelling it when the device
goes away, and dropping lines rather than blocking when a busy fleet
out-produces the UI (the drop count is shown in the status bar).

## Roadmap

Honest framing: merged logcat and wireless pairing are the parts that earn
their keep, because they are genuinely awkward to do in a shell loop. Fan-out
writes are convenient, but `for s in $(adb devices ...)` is a real competitor
there, so the per-device *reporting* is what matters, not the fan-out itself.

## License

MIT — see [LICENSE](LICENSE).
