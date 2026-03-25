package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

type Device struct {
	Name       string
	Type       string // "usb", "thunderbolt", "controller", "bus"
	VendorID   string
	ProductID  string
	Vendor     string
	Product    string
	Speed      string
	Serial     string
	UID        string
	Firmware   string
	LocationID string
	Children   []*Device
	Depth      int
}

func main() {
	verbose := false
	tailMode := false
	for _, arg := range os.Args[1:] {
		if arg == "-v" || arg == "--verbose" {
			verbose = true
		}
		if arg == "-t" || arg == "--tail" {
			tailMode = true
		}
		if arg == "-h" || arg == "--help" {
			fmt.Println("Usage: lsusb-mac [-v|--verbose] [-t|--tail]")
			fmt.Println("  -v, --verbose  Show additional device details")
			fmt.Println("  -t, --tail     Stream live USB/Thunderbolt kernel logs")
			os.Exit(0)
		}
	}

	if tailMode {
		if err := tailLogs(verbose); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Get USB devices
	usbDevices, err := getUSBDevices()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error getting USB devices: %v\n", err)
	}

	// Get Thunderbolt devices
	tbDevices, err := getThunderboltDevices()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error getting Thunderbolt devices: %v\n", err)
	}

	if len(usbDevices) > 0 {
		fmt.Println("USB:")
		printTree(usbDevices, "", verbose, "")
	}

	if len(tbDevices) > 0 {
		if len(usbDevices) > 0 {
			fmt.Println()
		}
		fmt.Println("Thunderbolt/USB4:")
		printTree(tbDevices, "", verbose, "")
	}
}

func getUSBDevices() ([]*Device, error) {
	cmd := exec.Command("ioreg", "-p", "IOUSB", "-l", "-w", "0")
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("failed to run ioreg: %w", err)
	}

	return parseIOReg(output)
}

func parseIOReg(data []byte) ([]*Device, error) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)

	var root []*Device
	var stack []*Device
	var currentDevice *Device
	inProperties := false

	deviceRe := regexp.MustCompile(`^(\s*[|+\-o\s]+)(\S.+?)\s+<class\s+(\w+),`)
	propRe := regexp.MustCompile(`"([^"]+)"\s+=\s+(.+)$`)

	for scanner.Scan() {
		line := scanner.Text()

		if matches := deviceRe.FindStringSubmatch(line); matches != nil {
			prefix := matches[1]
			name := matches[2]
			class := matches[3]

			depth := countDepth(prefix)

			if name == "Root" {
				continue
			}

			// Extract location ID from name (e.g., "Hub@01140000")
			var locationID string
			if idx := strings.Index(name, "@"); idx > 0 {
				locationID = name[idx+1:]
			}

			device := &Device{
				Name:       name,
				Type:       classifyUSBDevice(class),
				Depth:      depth,
				LocationID: locationID,
			}

			for len(stack) > 0 && stack[len(stack)-1].Depth >= depth {
				stack = stack[:len(stack)-1]
			}

			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.Children = append(parent.Children, device)
			} else {
				root = append(root, device)
			}

			stack = append(stack, device)
			currentDevice = device
			inProperties = true
			continue
		}

		if inProperties && currentDevice != nil {
			if matches := propRe.FindStringSubmatch(line); matches != nil {
				key := matches[1]
				value := strings.Trim(matches[2], `"`)

				switch key {
				case "idVendor":
					currentDevice.VendorID = formatHex(value)
				case "idProduct":
					currentDevice.ProductID = formatHex(value)
				case "USB Vendor Name":
					currentDevice.Vendor = value
				case "USB Product Name":
					currentDevice.Product = value
				case "USB Serial Number":
					currentDevice.Serial = value
				case "kUSBDeviceSpeedValue", "Device Speed":
					currentDevice.Speed = parseUSBSpeed(value)
				}
			}

			if strings.Contains(line, "}") && !strings.Contains(line, "=") {
				inProperties = false
			}
		}
	}

	// Clean up the tree: remove generic IOUSBHostDevice entries
	root = cleanupTree(root)

	return root, scanner.Err()
}

// cleanupTree removes generic "IOUSBHostDevice" entries that are just driver
// artifacts and promotes their children to the parent level
func cleanupTree(devices []*Device) []*Device {
	var result []*Device

	for _, d := range devices {
		// Recursively clean children first
		d.Children = cleanupTree(d.Children)

		// Check if this is a generic IOUSBHostDevice (no real product name)
		if isGenericDevice(d) {
			// Promote children to this level
			for _, child := range d.Children {
				child.Depth = d.Depth
				result = append(result, child)
			}
		} else {
			result = append(result, d)
		}
	}

	return result
}

func isGenericDevice(d *Device) bool {
	name := d.Name
	if idx := strings.Index(name, "@"); idx > 0 {
		name = name[:idx]
	}
	// Generic if it's just "IOUSBHostDevice" with no product name
	return name == "IOUSBHostDevice" && d.Product == ""
}

func isGenericVendor(vendor string) bool {
	generic := []string{
		"Generic",
		"Apple Inc.",
		"HID Keyboard",
		"USB",
		"Unknown",
	}
	for _, g := range generic {
		if strings.EqualFold(vendor, g) {
			return true
		}
	}
	return false
}

func lookupVendor(vendorID string) string {
	// Parse hex vendor ID
	id := vendorID
	if strings.HasPrefix(id, "0x") {
		id = id[2:]
	}
	if n, err := strconv.ParseUint(id, 16, 16); err == nil {
		if name, ok := usbVendors[uint16(n)]; ok {
			return name
		}
	}
	return ""
}

func classifyUSBDevice(class string) string {
	if strings.Contains(class, "XHCI") || strings.Contains(class, "Controller") {
		return "controller"
	}
	return "usb"
}

func getThunderboltDevices() ([]*Device, error) {
	cmd := exec.Command("system_profiler", "SPThunderboltDataType")
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("failed to run system_profiler: %w", err)
	}

	return parseThunderbolt(output)
}

func parseThunderbolt(data []byte) ([]*Device, error) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	var root []*Device
	var stack []*Device
	var currentDevice *Device

	// Track indentation to determine hierarchy
	busRe := regexp.MustCompile(`^(\s*)Thunderbolt/USB4 Bus (\d+):`)
	deviceRe := regexp.MustCompile(`^(\s{8,})([A-Za-z][\w\s\-\.]+):$`)

	for scanner.Scan() {
		line := scanner.Text()

		// Match bus entries
		if matches := busRe.FindStringSubmatch(line); matches != nil {
			busNum := matches[2]
			device := &Device{
				Name:  fmt.Sprintf("Thunderbolt/USB4 Bus %s", busNum),
				Type:  "bus",
				Depth: 0,
			}
			root = append(root, device)
			stack = []*Device{device}
			currentDevice = device
			continue
		}

		// Match device entries (indented names ending with colon)
		if matches := deviceRe.FindStringSubmatch(line); matches != nil {
			indent := len(matches[1])
			name := strings.TrimSpace(matches[2])

			// Skip Port entries and other metadata
			if name == "Port" || name == "Port (Upstream)" || strings.HasPrefix(name, "Port (") {
				continue
			}

			depth := indent / 4
			device := &Device{
				Name:  name,
				Type:  "thunderbolt",
				Depth: depth,
			}

			// Find parent
			for len(stack) > 0 && stack[len(stack)-1].Depth >= depth {
				stack = stack[:len(stack)-1]
			}

			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.Children = append(parent.Children, device)
			}

			stack = append(stack, device)
			currentDevice = device
			continue
		}

		// Parse properties
		if currentDevice != nil && strings.Contains(line, ":") {
			parts := strings.SplitN(strings.TrimSpace(line), ":", 2)
			if len(parts) == 2 {
				key := strings.TrimSpace(parts[0])
				value := strings.TrimSpace(parts[1])

				switch key {
				case "Vendor Name":
					currentDevice.Vendor = value
				case "Device Name":
					if currentDevice.Product == "" {
						currentDevice.Product = value
					}
				case "Vendor ID":
					currentDevice.VendorID = value
				case "Device ID":
					currentDevice.ProductID = value
				case "Speed":
					currentDevice.Speed = value
				case "UID":
					currentDevice.UID = value
				case "Firmware Version":
					currentDevice.Firmware = value
				}
			}
		}
	}

	return root, scanner.Err()
}

func countDepth(prefix string) int {
	idx := strings.Index(prefix, "+-o")
	if idx < 0 {
		return 0
	}
	return idx / 2
}

func formatHex(value string) string {
	if strings.HasPrefix(value, "0x") {
		return value
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil {
		return fmt.Sprintf("0x%04x", n)
	}
	return value
}

func parseUSBSpeed(value string) string {
	speeds := map[string]string{
		"0": "1.5 Mb/s",
		"1": "12 Mb/s",
		"2": "480 Mb/s",
		"3": "5 Gb/s",
		"4": "10 Gb/s",
		"5": "20 Gb/s",
	}

	v := strings.TrimSpace(value)
	if speed, ok := speeds[v]; ok {
		return speed
	}
	return value
}

func printTree(devices []*Device, prefix string, verbose bool, parentVendor string) {
	for i, device := range devices {
		isLast := i == len(devices)-1
		connector := "├── "
		if isLast {
			connector = "└── "
		}

		line := formatDevice(device, verbose, parentVendor)
		fmt.Printf("%s%s%s\n", prefix, connector, line)

		childPrefix := prefix
		if isLast {
			childPrefix += "    "
		} else {
			childPrefix += "│   "
		}

		// Pass this device's vendor to children
		deviceVendor := getVendorName(device)
		printTree(device.Children, childPrefix, verbose, deviceVendor)
	}
}

func getVendorName(d *Device) string {
	if d.VendorID != "" {
		if v := lookupVendor(d.VendorID); v != "" {
			return v
		}
	}
	return d.Vendor
}

const (
	colorReset  = "\033[0m"
	colorRed    = "\033[31m"
	colorGreen  = "\033[32m"
	colorYellow = "\033[33m"
	colorDim    = "\033[2m"
	colorBold   = "\033[1m"
)

func isTerminal() bool {
	fi, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// tailLogs streams live USB and Thunderbolt kernel log messages.
// With -v it also includes debug-level entries.
func tailLogs(verbose bool) error {
	predicate := `subsystem BEGINSWITH "com.apple.iokit.IOUSB"` +
		` OR subsystem BEGINSWITH "com.apple.driver.usb"` +
		` OR subsystem CONTAINS[c] "thunderbolt"` +
		` OR category CONTAINS[c] "thunderbolt"` +
		` OR category CONTAINS[c] "usb"`

	args := []string{"stream", "--predicate", predicate, "--info", "--style", "compact"}
	if verbose {
		args = append(args, "--debug")
	}

	cmd := exec.Command("log", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("failed to create pipe: %w", err)
	}
	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start log stream: %w", err)
	}

	var interrupted bool
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		interrupted = true
		if cmd.Process != nil {
			cmd.Process.Kill()
		}
	}()

	useColor := isTerminal()
	fmt.Fprintln(os.Stderr, "Streaming USB/Thunderbolt logs... (Ctrl+C to stop)")

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 256*1024), 256*1024)
	for scanner.Scan() {
		fmt.Println(colorizeLogLine(scanner.Text(), useColor))
	}

	if err := cmd.Wait(); err != nil && !interrupted {
		return err
	}
	return nil
}

func colorizeLogLine(line string, useColor bool) string {
	if !useColor {
		return line
	}
	lower := strings.ToLower(line)
	switch {
	case strings.Contains(line, " Fault ") || strings.Contains(line, "[Fault]"):
		return colorBold + colorRed + line + colorReset
	case strings.Contains(line, " Error ") || strings.Contains(line, "[Error]"):
		return colorRed + line + colorReset
	case strings.Contains(line, " Debug ") || strings.Contains(line, "[Debug]"):
		return colorDim + line + colorReset
	case strings.Contains(lower, "attach") || strings.Contains(lower, "connect"):
		return colorGreen + line + colorReset
	case strings.Contains(lower, "detach") || strings.Contains(lower, "disconnect"):
		return colorYellow + line + colorReset
	}
	return line
}

func formatDevice(d *Device, verbose bool, parentVendor string) string {
	name := d.Name
	if d.Product != "" && d.Product != d.Name && !strings.Contains(d.Name, d.Product) {
		name = d.Product
	}

	// Clean up the name (remove @location suffix for USB)
	if idx := strings.Index(name, "@"); idx > 0 {
		name = name[:idx]
	}

	var parts []string
	parts = append(parts, name)

	// Add location ID for USB devices (verbose only)
	if verbose && d.LocationID != "" {
		parts = append(parts, fmt.Sprintf("@%s", d.LocationID))
	}

	// Look up vendor name from database
	vendor := ""
	if d.VendorID != "" {
		vendor = lookupVendor(d.VendorID)
	}
	if vendor == "" {
		vendor = d.Vendor
	}

	// Show vendor:product IDs only in verbose mode, or if no vendor name found
	if d.VendorID != "" && d.ProductID != "" {
		if verbose || vendor == "" || isGenericVendor(vendor) {
			parts = append(parts, fmt.Sprintf("[%s:%s]", d.VendorID, d.ProductID))
		}
	}

	// Add vendor name if meaningful and different from parent
	showVendor := vendor != "" && !isGenericVendor(vendor) && !strings.Contains(name, vendor)
	if showVendor && !verbose && vendor == parentVendor {
		showVendor = false
	}
	if showVendor {
		parts = append(parts, fmt.Sprintf("(%s)", vendor))
	}

	// Add speed
	if d.Speed != "" {
		parts = append(parts, d.Speed)
	}

	// Verbose: add serial/UID and firmware
	if verbose {
		if d.Serial != "" {
			parts = append(parts, fmt.Sprintf("S/N:%s", d.Serial))
		}
		if d.UID != "" {
			parts = append(parts, fmt.Sprintf("UID:%s", d.UID))
		}
		if d.Firmware != "" {
			parts = append(parts, fmt.Sprintf("FW:%s", d.Firmware))
		}
	}

	return strings.Join(parts, " ")
}
