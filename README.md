# lsusb-mac

A macOS CLI tool to list USB and Thunderbolt/USB4 devices in a tree structure, similar to `lsblk` on Linux.

## Usage

```
lsusb-mac [-v|--verbose] [-t|--tail]
```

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

**Verbose output** (`-v`) — also shows location IDs, vendor:product IDs, serial numbers, UIDs, and firmware versions.

**Log tail mode** (`-t`) — streams live USB/Thunderbolt kernel log messages for troubleshooting connect/disconnect issues, errors, and speed negotiation. Add `-v` to include debug-level entries.

```
$ lsusb-mac -t
Streaming USB/Thunderbolt logs... (Ctrl+C to stop)
10:23:45.123456 Default     kernel[0] (IOUSBHost): Device attached at 480 Mb/s
10:23:45.201234 Default     kernel[0] (IOUSBHost): USB device enumeration complete
10:23:52.998123 Default     kernel[0] (AppleThunderboltNHI): Device connected on port 1
```

Color coding: <span style="color:green">green</span> = attach/connect, <span style="color:yellow">yellow</span> = detach/disconnect, <span style="color:red">red</span> = error/fault, dim = debug.

## Features

- USB device tree parsed from `ioreg -p IOUSB`
- Thunderbolt/USB4 device tree parsed from `system_profiler SPThunderboltDataType`
- Vendor names resolved from the bundled USB ID database (3,427 vendors from [linux-usb.org](http://www.linux-usb.org/usb.ids))
- Vendor name suppressed when identical to parent device (reduces noise from chained hubs)
- Generic driver artifacts (`IOUSBHostDevice`) collapsed automatically
- Live log tailing via `log stream` filtered to USB/Thunderbolt subsystems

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

## Data sources

| Data | Source |
|------|--------|
| USB topology | `ioreg -p IOUSB -l` |
| Thunderbolt/USB4 topology | `system_profiler SPThunderboltDataType` |
| Vendor names | [linux-usb.org/usb.ids](http://www.linux-usb.org/usb.ids) (bundled) |
| Live logs | `log stream --predicate '...'` (USB/Thunderbolt subsystems) |
