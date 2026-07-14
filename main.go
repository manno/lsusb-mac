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
	"time"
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
	rawTBMode := false
	diagnoseMode := false
	errorsOnly := false
	for _, arg := range os.Args[1:] {
		if arg == "-v" || arg == "--verbose" {
			verbose = true
		}
		if arg == "-t" || arg == "--tail" {
			tailMode = true
		}
		if arg == "-r" || arg == "--raw-tb" {
			rawTBMode = true
		}
		if arg == "-d" || arg == "--diagnose" {
			diagnoseMode = true
		}
		if arg == "-e" || arg == "--errors-only" {
			errorsOnly = true
		}
		if arg == "-h" || arg == "--help" {
			fmt.Println("Usage: lsusb-mac [-v|--verbose] [-t|--tail] [-r|--raw-tb] [-d|--diagnose] [-e|--errors-only]")
			fmt.Println("  -v, --verbose     Show additional device details")
			fmt.Println("  -t, --tail        Stream live USB/Thunderbolt kernel logs")
			fmt.Println("  -e, --errors-only Show only errors/warnings (use with -t)")
			fmt.Println("  -r, --raw-tb      Show raw Thunderbolt IOKit topology")
			fmt.Println("  -d, --diagnose    Collect diagnostic data and create archive")
			os.Exit(0)
		}
	}

	if tailMode {
		if err := tailLogs(verbose, errorsOnly); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if rawTBMode {
		if err := getRawThunderbolt(); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if diagnoseMode {
		if err := collectDiagnostics(); err != nil {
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
// With errorsOnly it filters to show only errors, warnings, and important events.
func tailLogs(verbose bool, errorsOnly bool) error {
	predicate := `senderImagePath CONTAINS "IOThunderbolt"` +
		` OR senderImagePath CONTAINS "XHCI"` +
		` OR senderImagePath CONTAINS "USB"` +
		` OR (process == "kernel" AND (eventMessage CONTAINS "USB" OR eventMessage CONTAINS "Thunderbolt"))`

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
	showCategories = errorsOnly
	if errorsOnly {
		fmt.Fprintln(os.Stderr, "Streaming USB/Thunderbolt logs (errors/warnings only)... (Ctrl+C to stop)")
	} else {
		fmt.Fprintln(os.Stderr, "Streaming USB/Thunderbolt logs... (Ctrl+C to stop)")
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 256*1024), 256*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if errorsOnly && !isInterestingLogLine(line) {
			continue
		}
		formatted := colorizeLogLine(line, useColor)
		if errorsOnly && useColor {
			category := categorizeError(line)
			if category != "GENERAL" && isInterestingLogLine(line) {
				formatted = fmt.Sprintf("[%s] %s", category, formatted)
			}
		}
		fmt.Println(formatted)
	}

	if err := cmd.Wait(); err != nil && !interrupted {
		return err
	}

	if errorsOnly && len(errorCounts) > 0 {
		printErrorSummary()
	}

	return nil
}

type plugEvent struct {
	timestamp string
	isPlug    bool
	port      string
	errors    []string
}

type errorStats struct {
	category string
	count    int
	example  string
}

var (
	lastPlugEvent   *plugEvent
	recentErrors    []string
	maxRecentErrors = 10
	errorCounts     = make(map[string]*errorStats)
	showCategories  bool
)

func colorizeLogLine(line string, useColor bool) string {
	if !useColor {
		return line
	}
	lower := strings.ToLower(line)

	if strings.Contains(lower, "plug = 1") || strings.Contains(lower, "cable is connected") {
		detectPlugEvent(line, true)
	} else if strings.Contains(lower, "plug = 0") || strings.Contains(lower, "cable") && strings.Contains(lower, "disconnect") {
		detectPlugEvent(line, false)
	}

	if strings.Contains(line, " Fault ") || strings.Contains(line, "[Fault]") || strings.Contains(line, " Error ") || strings.Contains(line, "[Error]") {
		trackError(line)
		if showCategories {
			category := categorizeError(line)
			if stats, exists := errorCounts[category]; exists {
				stats.count++
			} else {
				errorCounts[category] = &errorStats{
					category: category,
					count:    1,
					example:  truncate(line, 100),
				}
			}
		}
	}

	switch {
	case strings.Contains(line, " Fault ") || strings.Contains(line, "[Fault]"):
		return colorBold + colorRed + line + colorReset
	case strings.Contains(line, " Error ") || strings.Contains(line, "[Error]"):
		return colorRed + line + colorReset
	case strings.Contains(line, " Debug ") || strings.Contains(line, "[Debug]"):
		return colorDim + line + colorReset
	case strings.Contains(lower, "attach") || strings.Contains(lower, "connect") || strings.Contains(lower, "plug = 1"):
		return colorGreen + line + colorReset
	case strings.Contains(lower, "detach") || strings.Contains(lower, "disconnect") || strings.Contains(lower, "plug = 0"):
		return colorYellow + line + colorReset
	}
	return line
}

func detectPlugEvent(line string, isPlug bool) {
	timestamp := ""
	if len(line) > 19 {
		timestamp = line[:19]
	}

	port := ""
	if idx := strings.Index(line, "port = "); idx >= 0 {
		port = line[idx+7:]
		if spaceIdx := strings.Index(port, " "); spaceIdx > 0 {
			port = port[:spaceIdx]
		}
	}

	if lastPlugEvent != nil && lastPlugEvent.isPlug != isPlug {
		if len(recentErrors) > 0 {
			fmt.Printf("\n%s━━━ %s on port %s - %d error(s) detected ━━━%s\n",
				colorRed, map[bool]string{true: "UNPLUG", false: "PLUG"}[lastPlugEvent.isPlug],
				lastPlugEvent.port, len(recentErrors), colorReset)
			for _, err := range recentErrors {
				fmt.Printf("  %s\n", err)
			}
			fmt.Println()
		}
		recentErrors = nil
	}

	lastPlugEvent = &plugEvent{
		timestamp: timestamp,
		isPlug:    isPlug,
		port:      port,
	}
}

func trackError(line string) {
	recentErrors = append(recentErrors, line)
	if len(recentErrors) > maxRecentErrors {
		recentErrors = recentErrors[1:]
	}
}

func isInterestingLogLine(line string) bool {
	lower := strings.ToLower(line)

	// Always show errors and faults
	if strings.Contains(line, " Fault ") || strings.Contains(line, "[Fault]") ||
		strings.Contains(line, " Error ") || strings.Contains(line, "[Error]") {
		return true
	}

	// Show timeouts and failures
	if strings.Contains(lower, "timeout") || strings.Contains(lower, "timed out") {
		return true
	}
	if strings.Contains(lower, "fail") && !strings.Contains(lower, "failed to get") {
		return true
	}
	if strings.Contains(lower, "unable to") || strings.Contains(lower, "cannot") ||
		strings.Contains(lower, "could not") {
		return true
	}

	// Show important status codes
	if strings.Contains(line, "0xe00002") { // IOReturn errors
		return true
	}

	// Show plug/unplug events
	if strings.Contains(lower, "plug = 1") || strings.Contains(lower, "plug = 0") {
		return true
	}
	if strings.Contains(lower, "cable is connected") || strings.Contains(lower, "cable") && strings.Contains(lower, "disconnect") {
		return true
	}

	// Show enumeration failures
	if strings.Contains(lower, "enumerat") && (strings.Contains(lower, "fail") || strings.Contains(lower, "error")) {
		return true
	}

	// Show power state issues
	if strings.Contains(lower, "power") && (strings.Contains(lower, "fail") || strings.Contains(lower, "timeout")) {
		return true
	}

	// Show bandwidth allocation issues
	if strings.Contains(lower, "bandwidth") && (strings.Contains(lower, "fail") || strings.Contains(lower, "reject")) {
		return true
	}

	// Show device attach/detach
	if strings.Contains(lower, "attach") || strings.Contains(lower, "detach") {
		return true
	}

	// Show tunnel activation/deactivation
	if strings.Contains(lower, "tunnel") && (strings.Contains(lower, "activ") || strings.Contains(lower, "deactiv")) {
		return true
	}

	// Show link training issues
	if strings.Contains(lower, "link") && (strings.Contains(lower, "train") || strings.Contains(lower, "down")) {
		return true
	}

	// Show important state transitions
	if strings.Contains(lower, "status:") || strings.Contains(lower, "state:") {
		if strings.Contains(lower, "error") || strings.Contains(lower, "inactive") ||
			strings.Contains(lower, "disconnect") || strings.Contains(lower, "reject") {
			return true
		}
	}

	return false
}

func categorizeError(line string) string {
	lower := strings.ToLower(line)

	if strings.Contains(lower, "enumerat") {
		return "ENUMERATION"
	}
	if strings.Contains(lower, "bandwidth") || strings.Contains(lower, "allocat") {
		return "BANDWIDTH"
	}
	if strings.Contains(lower, "power") {
		return "POWER"
	}
	if strings.Contains(lower, "timeout") {
		return "TIMEOUT"
	}
	if strings.Contains(lower, "tunnel") {
		return "TUNNEL"
	}
	if strings.Contains(lower, "link") {
		return "LINK"
	}
	if strings.Contains(lower, "pci") {
		return "PCIE"
	}
	if strings.Contains(lower, "usb") {
		return "USB"
	}
	if strings.Contains(lower, "thunderbolt") {
		return "THUNDERBOLT"
	}
	return "GENERAL"
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

func printErrorSummary() {
	fmt.Printf("\n%s━━━ Error Summary ━━━%s\n", colorBold, colorReset)

	type catCount struct {
		category string
		count    int
		example  string
	}

	var sorted []catCount
	for _, stats := range errorCounts {
		sorted = append(sorted, catCount{
			category: stats.category,
			count:    stats.count,
			example:  stats.example,
		})
	}

	// Sort by count descending
	for i := 0; i < len(sorted); i++ {
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j].count > sorted[i].count {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}

	for _, cc := range sorted {
		fmt.Printf("  %s%-12s%s: %d error(s)\n", colorYellow, cc.category, colorReset, cc.count)
		fmt.Printf("    %s%s%s\n", colorDim, cc.example, colorReset)
	}
	fmt.Println()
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

func getRawThunderbolt() error {
	var output []byte
	var err error

	for _, class := range []string{"IOThunderboltSwitchType5", "IOThunderboltSwitchType4"} {
		cmd := exec.Command("ioreg", "-c", class, "-r", "-l", "-w", "0")
		output, err = cmd.Output()
		if err == nil && len(output) > 0 {
			break
		}
	}

	if err != nil || len(output) == 0 {
		return fmt.Errorf("no Thunderbolt switches found")
	}

	return parseRawThunderbolt(output)
}

func parseRawThunderbolt(data []byte) error {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)

	switchRe := regexp.MustCompile(`^[+\-o| ]+IO(Thunderbolt\w+)\s+<class IO(Thunderbolt\w+)`)
	portRe := regexp.MustCompile(`^[+\-o| ]+IOThunderboltPort@(\w+)\s+<class IOThunderboltPort`)
	propRe := regexp.MustCompile(`^\s*[|]?\s*[|]?\s*"([^"]+)"\s+=\s+(.+)$`)
	openBraceRe := regexp.MustCompile(`^\s*[|]?\s*[|]?\s*\{\s*$`)
	closeBraceRe := regexp.MustCompile(`^\s*[|]?\s*[|]?\s*\}\s*$`)

	var currentSwitch map[string]string
	var currentPort map[string]string
	var ports []map[string]string
	inSwitchProps := false
	inPortProps := false
	switchNum := 0

	for scanner.Scan() {
		line := scanner.Text()

		if matches := switchRe.FindStringSubmatch(line); matches != nil {
			if currentSwitch != nil {
				printSwitch(switchNum, currentSwitch, ports)
			}
			switchNum++
			currentSwitch = make(map[string]string)
			currentSwitch["class"] = matches[2]
			ports = nil
			inSwitchProps = false
			inPortProps = false
			continue
		}

		if matches := portRe.FindStringSubmatch(line); matches != nil {
			if currentPort != nil {
				ports = append(ports, currentPort)
			}
			currentPort = make(map[string]string)
			currentPort["number"] = matches[1]
			inSwitchProps = false
			inPortProps = false
			continue
		}

		if openBraceRe.MatchString(line) {
			if currentPort != nil {
				inPortProps = true
				inSwitchProps = false
			} else if currentSwitch != nil {
				inSwitchProps = true
				inPortProps = false
			}
			continue
		}

		if closeBraceRe.MatchString(line) {
			if inPortProps && currentPort != nil {
				ports = append(ports, currentPort)
				currentPort = nil
			}
			inSwitchProps = false
			inPortProps = false
			continue
		}

		if (inSwitchProps || inPortProps) && strings.Contains(line, "=") {
			if matches := propRe.FindStringSubmatch(line); matches != nil {
				key := matches[1]
				value := strings.Trim(matches[2], `"`)

				if inSwitchProps && currentSwitch != nil {
					switch key {
					case "Device Vendor Name", "Device Model Name", "Firmware Version", "UID", "Router ID", "Depth":
						currentSwitch[key] = value
					}
				}

				if inPortProps && currentPort != nil {
					switch key {
					case "Port Number", "Adapter Type", "Current Link Width", "Target Link Width",
						"Supported Link Width", "Lane", "TRM Transport Active 0", "TRM Transport Active 1",
						"Maximum Bandwidth Allocated", "Required Bandwidth Allocated", "Description":
						currentPort[key] = value
					}
				}
			}
		}
	}

	if currentPort != nil {
		ports = append(ports, currentPort)
	}

	if currentSwitch != nil {
		printSwitch(switchNum, currentSwitch, ports)
	}

	return scanner.Err()
}

func printSwitch(num int, sw map[string]string, ports []map[string]string) {
	if num > 0 {
		fmt.Println()
	}
	fmt.Printf("Switch %d (%s):\n", num, sw["class"])
	if vendor := sw["Device Vendor Name"]; vendor != "" {
		fmt.Printf("  Vendor: %s\n", vendor)
	}
	if model := sw["Device Model Name"]; model != "" {
		fmt.Printf("  Model: %s\n", model)
	}
	if fw := sw["Firmware Version"]; fw != "" {
		fmt.Printf("  Firmware: %s\n", fw)
	}
	if uid := sw["UID"]; uid != "" {
		fmt.Printf("  UID: %s\n", uid)
	}
	if router := sw["Router ID"]; router != "" {
		fmt.Printf("  Router ID: %s\n", router)
	}
	if depth := sw["Depth"]; depth != "" {
		fmt.Printf("  Depth: %s\n", depth)
	}

	for _, port := range ports {
		printPort(port)
	}
}

func printPort(port map[string]string) {
	portNum := port["number"]
	fmt.Printf("  Port %s:\n", portNum)

	if desc := port["Description"]; desc != "" {
		fmt.Printf("    Description: %s\n", desc)
	}
	if adapter := port["Adapter Type"]; adapter != "" {
		fmt.Printf("    Adapter Type: %s\n", adapter)
	}

	active := port["TRM Transport Active 0"] == "Yes" || port["TRM Transport Active 1"] == "Yes"
	if port["TRM Transport Active 0"] != "" || port["TRM Transport Active 1"] != "" {
		status := "Inactive"
		if active {
			status = "Active"
		}
		fmt.Printf("    Status: %s", status)
		if port["TRM Transport Active 0"] == "Yes" {
			fmt.Printf(" (Lane 0)")
		}
		if port["TRM Transport Active 1"] == "Yes" {
			fmt.Printf(" (Lane 1)")
		}
		fmt.Println()
	}

	if cur := port["Current Link Width"]; cur != "" {
		fmt.Printf("    Link Width: %s", cur)
		if target := port["Target Link Width"]; target != "" && target != cur {
			fmt.Printf(" (target: %s)", target)
		}
		if supported := port["Supported Link Width"]; supported != "" {
			fmt.Printf(" (max: %s)", supported)
		}
		fmt.Println()
	}

	if lane := port["Lane"]; lane != "" {
		fmt.Printf("    Lane: %s\n", lane)
	}

	if maxBW := port["Maximum Bandwidth Allocated"]; maxBW != "" && maxBW != "0" {
		fmt.Printf("    Max Bandwidth: %s Gb/s\n", maxBW)
	}
	if reqBW := port["Required Bandwidth Allocated"]; reqBW != "" && reqBW != "0" {
		fmt.Printf("    Required Bandwidth: %s Gb/s\n", reqBW)
	}
}

func collectDiagnostics() error {
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("failed to get home directory: %w", err)
	}

	diagDir := homeDir + "/lsusb-mac-diagnostics-" + timestamp
	if err := os.MkdirAll(diagDir, 0755); err != nil {
		return fmt.Errorf("failed to create diagnostics directory: %w", err)
	}

	fmt.Printf("Collecting diagnostics to %s...\n", diagDir)

	tasks := []struct {
		name    string
		command []string
		output  string
	}{
		{"USB/TB device list", []string{"sh", "-c", os.Args[0] + " > " + diagDir + "/devices.txt"}, ""},
		{"USB/TB device list (verbose)", []string{"sh", "-c", os.Args[0] + " -v > " + diagDir + "/devices-verbose.txt"}, ""},
		{"Raw Thunderbolt topology", []string{"sh", "-c", os.Args[0] + " -r > " + diagDir + "/raw-thunderbolt.txt"}, ""},
		{"IOKit registry", []string{"ioreg", "-l", "-w", "0"}, diagDir + "/ioreg.txt"},
		{"Kernel extensions", []string{"sh", "-c", "kextstat | grep -i thunderbolt"}, diagDir + "/kextstat-thunderbolt.txt"},
		{"System log (2h)", []string{"log", "show", "--last", "2h", "--style", "syslog"}, diagDir + "/system-log-2h.txt"},
		{"Sleep/Wake log (7d)", []string{"log", "show", "--predicate", "eventMessage CONTAINS \"Sleep\" OR eventMessage CONTAINS \"Wake\"", "--last", "7d"}, diagDir + "/sleepwake-7d.txt"},
	}

	for i, task := range tasks {
		fmt.Printf("[%d/%d] Collecting %s...\n", i+1, len(tasks), task.name)

		var cmd *exec.Cmd
		if len(task.command) == 1 {
			cmd = exec.Command(task.command[0])
		} else if len(task.command) == 2 {
			cmd = exec.Command(task.command[0], task.command[1])
		} else {
			cmd = exec.Command(task.command[0], task.command[1:]...)
		}

		output, err := cmd.CombinedOutput()
		if err != nil && len(output) == 0 {
			fmt.Printf("  Warning: %s failed: %v\n", task.name, err)
			continue
		}

		outputFile := task.output
		if outputFile == "" {
			continue
		}

		if err := os.WriteFile(outputFile, output, 0644); err != nil {
			fmt.Printf("  Warning: failed to write %s: %v\n", task.name, err)
		}
	}

	archiveName := diagDir + ".tar.gz"
	fmt.Printf("\nCreating archive %s...\n", archiveName)

	cmd := exec.Command("tar", "-czf", archiveName, "-C", homeDir, diagDir[len(homeDir)+1:])
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("failed to create archive: %w", err)
	}

	if err := os.RemoveAll(diagDir); err != nil {
		fmt.Printf("Warning: failed to remove temporary directory: %v\n", err)
	}

	fmt.Printf("\nDiagnostics collected successfully!\n")
	fmt.Printf("Archive: %s\n", archiveName)
	fmt.Printf("\nYou can share this archive for troubleshooting.\n")

	return nil
}
