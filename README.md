# lsusb-mac

A macOS CLI tool to list USB and Thunderbolt/USB4 devices in a tree structure, similar to `lsusb` on Linux. Includes advanced Thunderbolt diagnostics and intelligent log filtering for troubleshooting connectivity issues.

## Usage

```
lsusb-mac [-v|--verbose] [-t|--tail] [-e|--errors-only] [-r|--raw-tb] [-d|--diagnose]
```

### Flags

- `-v, --verbose` — Show additional device details (location IDs, serial numbers, UIDs, firmware)
- `-t, --tail` — Stream live USB/Thunderbolt kernel logs
- `-e, --errors-only` — Filter logs to show only errors/warnings (use with `-t`)
- `-r, --raw-tb` — Show raw Thunderbolt IOKit topology for diagnostics
- `-d, --diagnose` — Collect comprehensive diagnostic data and create archive

**Normal output** — device names, vendor names, and link speeds:

```
USB:
├── AppleT8132USBXHCI
│   ├── USB2 Hub (Apple, Inc.) 480 Mb/s
│   └── USB3 Gen2 Hub (Apple, Inc.) 10 Gb/s
├── AppleT8132USBXHCI
│   └── 4-Port USB 2.0 Hub (Realtek Semiconductor Corp.) 480 Mb/s
│       ├── HID Keyboard (Cypress Semiconductor Corp.) 1.5 Mb/s
│       ├── 4-Port USB 2.0 Hub 480 Mb/s
│       │   ├── Yubikey 4 OTP+U2F+CCID (Yubico.com) 12 Mb/s
│       │   └── ZOWIE Gaming mouse (Kingsis Technology Corporation) 12 Mb/s
│       └── Steinberg UR22mkII (Yamaha Corp.) 480 Mb/s

Thunderbolt/USB4:
├── Mac mini 40 Gb/s
│   └── TBT3-DP2X-83 (Plugable) 40 Gb/s
└── Mac mini 80 Gb/s
    └── Mate mini (Century Semiconductor USA, Inc.) 80 Gb/s
```

### Verbose output (`-v`)

Shows location IDs, vendor:product IDs, serial numbers, UIDs, and firmware versions.

```bash
./lsusb-mac -v
```

### Log tail mode (`-t`)

Streams live USB/Thunderbolt kernel log messages for troubleshooting connect/disconnect issues, errors, and speed negotiation. Add `-v` to include debug-level entries.

```bash
./lsusb-mac -t
# Streaming USB/Thunderbolt logs... (Ctrl+C to stop)
# 10:23:45.123 kernel: Device attached at 480 Mb/s
# 10:23:45.201 kernel: USB device enumeration complete
# 10:23:52.998 kernel: Thunderbolt device connected on port 1
```

**Color coding:** <span style="color:green">green</span> = attach/connect, <span style="color:yellow">yellow</span> = detach/disconnect, <span style="color:red">red</span> = error/fault, dim = debug.

**Enhanced features:**
- Automatic plug/unplug event detection
- Tracks errors during plug/unplug sequences
- Shows error summary when cable events occur

### Intelligent error filtering (`-t -e`)

Filters overwhelming logs to show only errors, warnings, and important events. Perfect for troubleshooting without drowning in debug messages.

```bash
./lsusb-mac -t -e
# [TIMEOUT] usb-drd0-port-hs: forcePowerGated completed with 0xe00002d6 after 5001ms
# [POWER] IOPort: _removeTransport: Removing USB3 transport
# [ENUMERATION] IOUSBHostDevice: enumeration failed

# Ctrl+C shows summary:
# ━━━ Error Summary ━━━
#   TIMEOUT     : 3 error(s)
#   POWER       : 2 error(s)
#   ENUMERATION : 1 error(s)
```

**Filtered events:**
- Errors & faults
- Timeouts & failures
- Device attach/detach
- Power state issues
- Bandwidth allocation problems
- Tunnel activation/deactivation
- Link training issues

### Raw Thunderbolt topology (`-r`)

Shows detailed IOKit Thunderbolt switch and port information for advanced diagnostics.

```bash
./lsusb-mac -r
# Switch 1 (ThunderboltSwitchType5):
#   Vendor: Apple Inc.
#   Model: iOS
#   Firmware: AppleCIOFirmware-470~17840
#   Port 1:
#     Description: Thunderbolt Port
#     Status: Active (Lane 0) (Lane 1)
#     Link Width: 2 (target: 3) (max: 2)
#     Max Bandwidth: 201 Gb/s
```

Useful for diagnosing:
- Port bandwidth allocation issues
- Link width/bonding problems
- Active vs inactive ports
- USB/PCIe adapter presence

### Diagnostic collection (`-d`)

Collects comprehensive diagnostic data and creates a timestamped archive in your home directory.

```bash
./lsusb-mac -d
# Collecting diagnostics to ~/lsusb-mac-diagnostics-1234567890...
# [1/7] Collecting USB/TB device list...
# [2/7] Collecting USB/TB device list (verbose)...
# ...
# Archive: ~/lsusb-mac-diagnostics-1234567890.tar.gz
```

**Archive contains:**
- Device listings (normal, verbose, raw TB)
- Full IOKit registry dump
- Thunderbolt kernel extensions status
- System logs (2 hours)
- Sleep/wake logs (7 days)

## Features

### Device Listing
- USB device tree parsed from `ioreg -p IOUSB`
- Thunderbolt/USB4 device tree parsed from `system_profiler SPThunderboltDataType`
- Vendor names resolved from the bundled USB ID database (3,427 vendors from [linux-usb.org](http://www.linux-usb.org/usb.ids))
- Vendor name suppressed when identical to parent device (reduces noise from chained hubs)
- Generic driver artifacts (`IOUSBHostDevice`) collapsed automatically

### Advanced Diagnostics
- Raw Thunderbolt IOKit topology inspection
- Switch and port-level bandwidth allocation visibility
- Link width and bonding status
- Active/inactive port detection
- Comprehensive diagnostic data collection

### Log Analysis
- Live log tailing via `log stream` filtered to USB/Thunderbolt subsystems
- Intelligent error filtering with categorization
- Plug/unplug event detection
- Error tracking during connection events
- Color-coded output for quick visual scanning
- Error summary with counts by category

### Troubleshooting Support
- Detect "worked yesterday, broken today" issues after sleep/wake
- Identify bandwidth allocation failures
- Monitor USB/Ethernet dropout through Thunderbolt docks
- Compare working vs broken states
- One-command diagnostic archive creation

## Install

```
go install lsusb-mac@latest
```

Or build from source:

```
git clone ...
cd lsusb-mac
go build -o lsusb-mac .
```

## Common Use Cases

### Troubleshoot Thunderbolt dock USB/Ethernet dropout after sleep/wake

```bash
# When peripherals stop working:
./lsusb-mac -d              # Collect diagnostics
./lsusb-mac -r              # Check TB port status

# Monitor replug behavior:
./lsusb-mac -t -e           # Unplug/replug cable, watch for errors
```

### Find specific USB device details

```bash
./lsusb-mac | grep YubiKey
./lsusb-mac -v | grep -A 5 YubiKey  # More details
```

### Check Thunderbolt link is properly bonded

```bash
./lsusb-mac -r | grep "Link Width"
# Should show "Link Width: 2" for full bandwidth
```

### Monitor for errors during device connection

```bash
./lsusb-mac -t -e           # Only shows problems
# Connect device
# Ctrl+C to see error summary
```

## Data sources

| Data | Source |
|------|--------|
| USB topology | `ioreg -p IOUSB -l` |
| Thunderbolt/USB4 topology | `system_profiler SPThunderboltDataType` |
| Raw Thunderbolt | `ioreg -c IOThunderboltSwitchType5/Type4 -r -l` |
| Vendor names | [linux-usb.org/usb.ids](http://www.linux-usb.org/usb.ids) (bundled) |
| Live logs | `log stream --predicate '...'` (USB/Thunderbolt subsystems) |
| Diagnostics | IOKit registry, kernel extensions, system logs |

See [AGENTS.md](AGENTS.md) for implementation notes and vendor database regeneration instructions.
