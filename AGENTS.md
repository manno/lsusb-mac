# Agent instructions

## Build

```
go build -o lsusb-mac .
```

Run `goimports` on all `.go` files before committing.

## Project structure

- `main.go` — all logic: argument parsing, ioreg/system_profiler invocation, parsing, tree printing
- `vendors.go` — generated map of USB vendor IDs to names (`usbVendors map[uint16]string`)
- `go.mod` — no external dependencies, stdlib only

## Regenerating vendors.go

The vendor database is generated from the Linux USB ID list:

```bash
curl -s http://www.linux-usb.org/usb.ids | grep -E "^[0-9a-f]{4}  " | awk '{
    id = $1
    name = substr($0, 7)
    gsub(/"/, "\\\"", name)
    printf "\t0x%s: \"%s\",\n", id, name
}' > /tmp/vendors_body.txt

{
  echo 'package main'
  echo ''
  echo '// USB vendor names from http://www.linux-usb.org/usb.ids'
  echo 'var usbVendors = map[uint16]string{'
  cat /tmp/vendors_body.txt
  echo '}'
} > vendors.go
```

## Key design decisions

- **No external dependencies** — stdlib only, single binary output.
- **Two data sources** — USB topology comes from `ioreg`, Thunderbolt from `system_profiler`. They use separate planes in the IO Registry and cannot be merged into a single query.
- **IOUSBHostDevice cleanup** — macOS creates intermediate `IOUSBHostDevice` nodes for composite USB devices. These are driver artifacts with no real product name and are removed, with their children promoted to the parent level.
- **Vendor deduplication** — in normal mode, vendor names are suppressed when identical to the parent's vendor, reducing noise from chained hubs of the same chip.
- **Depth tracking** — USB tree depth is derived from the position of `+-o` in the `ioreg` prefix string (2 chars per level). Thunderbolt depth is derived from indentation in `system_profiler` output (4 spaces per level).
