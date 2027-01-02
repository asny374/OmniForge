package devicelog

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/executil"
)

const (
	BackendTCP = "adb_server_tcp" // Pure-Go ADB server smart-socket protocol (gadb-compatible mainline)
	BackendCLI = "adb_cli"        // Official adb.exe CLI subprocess fallback
	DefaultADBServerAddr = "127.0.0.1:5037"
)

// DeviceSummary describes one connected ADB device from `devices -l`.
type DeviceSummary struct {
	Serial  string `json:"serial"`
	State   string `json:"state"` // device | unauthorized | offline
	Product string `json:"product,omitempty"`
	Model   string `json:"model,omitempty"`
	Device  string `json:"device,omitempty"`
}

// DeviceInfo holds strictly read-only properties and runtime telemetry retrieved from an ADB device.
// Any property that cannot be read is honestly reported as "未读到" (Spec Global Hard Constraint #5 & Section 7).
type DeviceInfo struct {
	Serial            string `json:"serial"`
	BackendUsed       string `json:"backendUsed"`
	Model             string `json:"model"`
	Brand             string `json:"brand"`
	DeviceCode        string `json:"deviceCode"`
	AndroidVersion    string `json:"androidVersion"`
	SDKVersion        string `json:"sdkVersion"`
	BuildFingerprint  string `json:"buildFingerprint"`
	SecurityPatch     string `json:"securityPatch"`
	BootloaderState   string `json:"bootloaderState"`
	VerifiedBootState string `json:"verifiedBootState"`
	KernelVersion     string `json:"kernelVersion"`
	DmesgAvailable    bool   `json:"dmesgAvailable"`
	DmesgStatus       string `json:"dmesgStatus"`

	// Extended Identity & OS
	Manufacturer   string `json:"manufacturer"`
	MarketName     string `json:"marketName"`
	ProductName    string `json:"productName"`
	Board          string `json:"board"`
	OSDisplayName  string `json:"osDisplayName"`
	IncrementalVer string `json:"incrementalVer"`
	BuildType      string `json:"buildType"`
	BuildTags      string `json:"buildTags"`
	BuildDate      string `json:"buildDate"`
	Locale         string `json:"locale"`
	Region         string `json:"region"`
	TimeZone       string `json:"timeZone"`

	// Security, Boot & Partition Architecture
	SELinuxMode       string `json:"selinuxMode"`
	VBMetaDigest      string `json:"vbmetaDigest"`
	VBMetaDeviceState string `json:"vbmetaDeviceState"`
	ABUpdate          string `json:"abUpdate"`
	CurrentSlot       string `json:"currentSlot"`
	DynamicPartitions string `json:"dynamicPartitions"`
	SuperPartition    string `json:"superPartition"`
	TrebleEnabled     string `json:"trebleEnabled"`
	VNDKVersion       string `json:"vndkVersion"`
	CryptoState       string `json:"cryptoState"`
	CryptoType        string `json:"cryptoType"`
	WarrantyBit       string `json:"warrantyBit"`
	RootStatus        string `json:"rootStatus"`
	ShellUser         string `json:"shellUser"`

	// Hardware, SoC, Kernel & Uptime
	CPUABI          string `json:"cpuAbi"`
	CPUABIList      string `json:"cpuAbiList"`
	SoCPlatform     string `json:"socPlatform"`
	SoCModel        string `json:"socModel"`
	Hardware        string `json:"hardware"`
	CPUCores        int    `json:"cpuCores"`
	CPUHardwareInfo string `json:"cpuHardwareInfo"`
	KernelFull      string `json:"kernelFull"`
	Uptime          string `json:"uptime"`

	// Memory & Storage
	MemTotal     string               `json:"memTotal"`
	MemAvailable string               `json:"memAvailable"`
	SwapTotal    string               `json:"swapTotal"`
	DataStorage  string               `json:"dataStorage"`
	Partitions   []PartitionMountInfo `json:"partitions"`

	// Display, Battery, Network & Packages
	ScreenResolution string `json:"screenResolution"`
	ScreenDensity    string `json:"screenDensity"`
	BatteryLevel     string `json:"batteryLevel"`
	BatteryStatus    string `json:"batteryStatus"`
	BatteryTemp      string `json:"batteryTemp"`
	BatteryVoltage   string `json:"batteryVoltage"`
	BatteryHealth    string `json:"batteryHealth"`
	IPAddresses      string `json:"ipAddresses"`
	SystemAppCount   string `json:"systemAppCount"`
	UserAppCount     string `json:"userAppCount"`

	// Complete sorted `getprop` snapshot for searchable inspection
	AllPropsCount int              `json:"allPropsCount"`
	AllProps      []DevicePropItem `json:"allProps"`
	CollectedAt   string           `json:"collectedAt"`
}

// Client provides read-only ADB device listing, info reading, wireless pairing/connect,
// and streaming logcat capture across both pure-Go TCP protocol and official adb.exe CLI.
type Client struct {
	Backend    string // BackendTCP | BackendCLI
	ServerAddr string // defaults to 127.0.0.1:5037 for BackendTCP
	ADBPath    string // defaults to "adb" for BackendCLI
	Runner     *executil.Runner
}

func (c *Client) effectiveBackend() string {
	if strings.EqualFold(strings.TrimSpace(c.Backend), BackendCLI) {
		return BackendCLI
	}
	return BackendTCP
}

func (c *Client) effectiveAddr() string {
	if strings.TrimSpace(c.ServerAddr) != "" {
		return strings.TrimSpace(c.ServerAddr)
	}
	return DefaultADBServerAddr
}

func (c *Client) effectiveADBBin() string {
	if strings.TrimSpace(c.ADBPath) != "" {
		return strings.TrimSpace(c.ADBPath)
	}
	return "adb"
}

// ---- Pure-Go ADB Server Smart-Socket Wire Protocol (127.0.0.1:5037) ----

func (c *Client) dialADB(ctx context.Context) (net.Conn, error) {
	d := net.Dialer{Timeout: 4 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", c.effectiveAddr())
	if err != nil {
		return nil, apperr.Wrap(
			apperr.CodeADBNotConnected,
			fmt.Sprintf("无法连接本机 ADB 服务（%s）。请确认已启动 adb 服务或切换为「官方 adb.exe 兜底路径」。", c.effectiveAddr()),
			c.effectiveAddr(),
			err,
		)
	}
	return conn, nil
}

func sendADBCmd(conn net.Conn, cmd string) error {
	payload := fmt.Sprintf("%04x%s", len(cmd), cmd)
	if _, err := io.WriteString(conn, payload); err != nil {
		return apperr.Wrap(apperr.CodeADBNotConnected, "发送 ADB 协议指令失败。", cmd, err)
	}
	var status [4]byte
	if _, err := io.ReadFull(conn, status[:]); err != nil {
		return apperr.Wrap(apperr.CodeADBNotConnected, "读取 ADB 协议响应状态失败。", cmd, err)
	}
	if string(status[:]) == "OKAY" {
		return nil
	}
	if string(status[:]) == "FAIL" {
		msg, _ := readADBLengthPrefixed(conn)
		return apperr.New(apperr.CodeADBNotConnected, fmt.Sprintf("ADB 服务拒绝请求：%s", msg), cmd)
	}
	return apperr.New(apperr.CodeADBNotConnected, fmt.Sprintf("ADB 服务返回未知响应头：%q", string(status[:])), cmd)
}

func readADBLengthPrefixed(conn net.Conn) (string, error) {
	var lenHex [4]byte
	if _, err := io.ReadFull(conn, lenHex[:]); err != nil {
		return "", err
	}
	n, err := strconv.ParseInt(string(lenHex[:]), 16, 32)
	if err != nil || n < 0 || n > 16<<20 {
		return "", fmt.Errorf("invalid adb response length: %q", string(lenHex[:]))
	}
	if n == 0 {
		return "", nil
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

func applyADBDeadline(ctx context.Context, conn net.Conn, maxWait time.Duration) {
	deadline := time.Now().Add(maxWait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
}

func (c *Client) tcpHostQuery(ctx context.Context, hostCmd string) (string, error) {
	conn, err := c.dialADB(ctx)
	if err != nil {
		return "", err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	defer conn.Close()
	applyADBDeadline(ctx, conn, 15*time.Second)
	if err := sendADBCmd(conn, hostCmd); err != nil {
		return "", err
	}
	resp, err := readADBLengthPrefixed(conn)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeADBNotConnected, "读取 ADB 主机查询结果失败。", hostCmd, err)
	}
	return resp, nil
}

func (c *Client) tcpShellReadOnly(ctx context.Context, serial, shellCmd string) (string, error) {
	conn, err := c.dialADB(ctx)
	if err != nil {
		return "", err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	defer conn.Close()
	applyADBDeadline(ctx, conn, 15*time.Second)
	if err := sendADBCmd(conn, "host:transport:"+serial); err != nil {
		return "", err
	}
	if err := sendADBCmd(conn, "shell:"+shellCmd); err != nil {
		return "", err
	}
	const maxShellBytes = 2 << 20
	data, err := io.ReadAll(io.LimitReader(conn, maxShellBytes+1))
	if err != nil {
		return "", apperr.Wrap(apperr.CodeLogStreamBroken, "读取设备只读输出失败。", shellCmd, err)
	}
	if len(data) > maxShellBytes {
		return "", apperr.New(apperr.CodeLogStreamBroken, "设备只读输出超过 2 MiB 安全上限，已中止以免静默截断。", shellCmd)
	}
	return string(data), nil
}

// ParseDevicesList parses `adb devices -l` / `host:devices-l` output cleanly.
func ParseDevicesList(raw string) []DeviceSummary {
	var out []DeviceSummary
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(strings.ToLower(line), "list of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		dev := DeviceSummary{
			Serial: fields[0],
			State:  fields[1],
		}
		for _, f := range fields[2:] {
			if k, v, ok := strings.Cut(f, ":"); ok {
				switch k {
				case "product":
					dev.Product = v
				case "model":
					dev.Model = v
				case "device":
					dev.Device = v
				}
			}
		}
		out = append(out, dev)
	}
	return out
}

// ListDevices enumerates connected ADB devices (USB + Wireless).
func (c *Client) ListDevices(ctx context.Context) ([]DeviceSummary, error) {
	if c.effectiveBackend() == BackendCLI {
		runner := c.Runner
		if runner == nil {
			runner = executil.NewRunner(nil)
		}
		res, err := runner.Run(ctx, executil.Request{
			BinaryPath: c.effectiveADBBin(),
			Args:       []string{"devices", "-l"},
			Timeout:    10 * time.Second,
		})
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeADBNotConnected, "调用官方 adb.exe 获取设备列表失败，请确认 adb 路径可用。", c.effectiveADBBin(), err)
		}
		return ParseDevicesList(res.Stdout), nil
	}

	raw, err := c.tcpHostQuery(ctx, "host:devices-l")
	if err != nil {
		return nil, err
	}
	return ParseDevicesList(raw), nil
}

// PairWireless pairs an Android 11+ wireless debugging endpoint (`host:port` + 6-digit pairing code).
func (c *Client) PairWireless(ctx context.Context, addr, code string) (string, error) {
	addr = strings.TrimSpace(addr)
	code = strings.TrimSpace(code)
	if addr == "" || code == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "无线调试配对需要同时填写 IP:端口 与配对码。", "")
	}
	if c.effectiveBackend() == BackendCLI {
		runner := c.Runner
		if runner == nil {
			runner = executil.NewRunner(nil)
		}
		res, err := runner.Run(ctx, executil.Request{
			BinaryPath: c.effectiveADBBin(),
			Args:       []string{"pair", addr, code},
			Timeout:    15 * time.Second,
		})
		if err != nil {
			return "", apperr.Wrap(apperr.CodeADBNotConnected, "ADB 无线调试配对失败。", addr, err)
		}
		return strings.TrimSpace(res.CombinedOutput()), nil
	}
	return c.tcpHostQuery(ctx, fmt.Sprintf("host:pair:%s:%s", code, addr))
}

// ConnectWireless connects to an ADB wireless debugging endpoint (`host:port`).
func (c *Client) ConnectWireless(ctx context.Context, addr string) (string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "请填写无线调试地址（如 192.168.1.100:5555）。", "")
	}
	if c.effectiveBackend() == BackendCLI {
		runner := c.Runner
		if runner == nil {
			runner = executil.NewRunner(nil)
		}
		res, err := runner.Run(ctx, executil.Request{
			BinaryPath: c.effectiveADBBin(),
			Args:       []string{"connect", addr},
			Timeout:    15 * time.Second,
		})
		if err != nil {
			return "", apperr.Wrap(apperr.CodeADBNotConnected, "ADB 无线连接失败。", addr, err)
		}
		return strings.TrimSpace(res.CombinedOutput()), nil
	}
	return c.tcpHostQuery(ctx, "host:connect:"+addr)
}

func (c *Client) readOnlyShell(ctx context.Context, serial, shellCmd string) (string, error) {
	if c.effectiveBackend() == BackendCLI {
		runner := c.Runner
		if runner == nil {
			runner = executil.NewRunner(nil)
		}
		res, err := runner.Run(ctx, executil.Request{
			BinaryPath: c.effectiveADBBin(),
			Args:       []string{"-s", serial, "shell", shellCmd},
			Timeout:    10 * time.Second,
		})
		if err != nil {
			return "", err
		}
		return res.Stdout, nil
	}
	return c.tcpShellReadOnly(ctx, serial, shellCmd)
}

func valOrUnread(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "未读到"
	}
	return v
}

var safeRemoteFilePathRe = regexp.MustCompile(`^/[a-zA-Z0-9._/-]+$`)

// ReadDeviceFileReadOnly executes a strictly read-only `cat` for a safe device config path (E3).
func (c *Client) ReadDeviceFileReadOnly(ctx context.Context, serial, remotePath string) (string, error) {
	serial = strings.TrimSpace(serial)
	remotePath = strings.TrimSpace(remotePath)
	if serial == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "请先选择在线 ADB 设备序列号。", "")
	}
	if !safeRemoteFilePathRe.MatchString(remotePath) || strings.Contains(remotePath, "..") {
		return "", apperr.New(apperr.CodeInvalidPath, "无效或包含危险字符的设备端文件路径（仅允许绝对路径如 /system/build.prop）。", remotePath)
	}
	const rcOK = "\n__OF_RC__:0"
	const rcFail = "__OF_RC__:1"
	cmd := fmt.Sprintf("if [ -f '%s' ] && [ -r '%s' ]; then cat '%s' 2>/dev/null && printf '\\n__OF_RC__:0\\n'; else printf '__OF_RC__:1\\n'; fi", remotePath, remotePath, remotePath)
	out, err := c.readOnlyShell(ctx, serial, cmd)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeFileNotFound, "无法通过 ADB 只读读取该设备文件（可能无权限或路径不存在）。", remotePath, err)
	}
	trimmed := strings.TrimRight(out, "\r\n")
	if strings.HasSuffix(trimmed, rcFail) {
		return "", apperr.New(apperr.CodeFileNotFound, "设备端文件不存在、不是普通文件或当前 Shell 无只读权限。", remotePath)
	}
	if !strings.HasSuffix(trimmed, rcOK) {
		return "", apperr.New(apperr.CodeCorruptedInput, "读取设备端文件未完整结束（可能超出 2 MiB 限制或连接中断）。", remotePath)
	}
	body := strings.TrimSuffix(trimmed, rcOK)
	return body, nil
}

// ReadDeviceInfo reads comprehensive strictly read-only system properties, hardware/storage/battery/network
// telemetry, mounted partition filesystems, and dmesg accessibility from serial.
func (c *Client) ReadDeviceInfo(ctx context.Context, serial string) (*DeviceInfo, error) {
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "请先选择已连接的设备序列号。", "")
	}

	// 1. Collect full `getprop` snapshot in a single read-only ADB shell call.
	rawProps, err := c.readOnlyShell(ctx, serial, "getprop")
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeADBNotConnected, "无法读取设备基本信息（请检查手机是否已授权 USB 调试）。", serial, err)
	}

	info := &DeviceInfo{
		Serial:      serial,
		BackendUsed: c.effectiveBackend(),
		Partitions:  []PartitionMountInfo{},
		AllProps:    []DevicePropItem{},
		CollectedAt: time.Now().Format(time.RFC3339),
	}

	props, allItems := parseGetPropOutput(rawProps)
	if len(props) > 0 {
		populateOverviewFromProps(info, props, allItems)
	} else {
		// Fallback for minimal/legacy shells or custom mock responses separated by `---`.
		parts := strings.Split(rawProps, "---")
		get := func(i int) string {
			if i < len(parts) {
				return strings.TrimSpace(parts[i])
			}
			return ""
		}
		info.Model = valOrUnread(get(0))
		info.Brand = valOrUnread(get(1))
		info.DeviceCode = valOrUnread(get(2))
		info.AndroidVersion = valOrUnread(get(3))
		info.SDKVersion = valOrUnread(get(4))
		info.BuildFingerprint = valOrUnread(get(5))
		info.SecurityPatch = valOrUnread(get(6))
		info.BootloaderState = formatBootloaderState(get(7))
		info.VerifiedBootState = valOrUnread(get(8))
		info.KernelVersion = valOrUnread(get(9))
	}

	// 2. Collect hardware, kernel, SELinux, memory, partition mounts/df, screen, battery, IP, and package counts.
	if probeRaw, pErr := c.readOnlyShell(ctx, serial, overviewShellProbeCmd); pErr == nil && strings.TrimSpace(probeRaw) != "" {
		sec := parseOverviewSections(probeRaw)
		populateOverviewFromShellSections(info, sec)
	} else {
		// Ensure unreadable extended fields explicitly show "未读到"
		populateOverviewFromShellSections(info, map[string]string{})
	}
	if info.KernelVersion == "" {
		info.KernelVersion = "未读到"
	}

	// 3. Probe dmesg availability honestly (Spec Section 7: dmesg 等需 root 的部分，读不到就明确显示读不到).
	dmesgOut, dErr := c.readOnlyShell(ctx, serial, "dmesg | head -n 1")
	dmesgAvail := false
	dmesgStatus := "未读到（dmesg 通常需要 root 权限或非受限内核日志权限）"
	if dErr == nil {
		trimmed := strings.TrimSpace(dmesgOut)
		low := strings.ToLower(trimmed)
		if trimmed != "" && !strings.Contains(low, "permission denied") && !strings.Contains(low, "not permitted") && !strings.Contains(low, "klogctl") {
			dmesgAvail = true
			dmesgStatus = "可读（内核日志已授权访问）"
		}
	}
	info.DmesgAvailable = dmesgAvail
	info.DmesgStatus = dmesgStatus
	return info, nil
}

// StreamLogcat streams live `logcat -v threadtime` lines from serial until ctx is cancelled or the stream ends.
// Calls onLine synchronously for each line; caller owns non-blocking buffering and raw file persistence.
func (c *Client) StreamLogcat(ctx context.Context, serial, filterSpec string, onLine func(raw string)) error {
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return apperr.New(apperr.CodeInvalidPath, "未指定要抓取日志的设备序列号。", "")
	}
	// Strictly validate filterSpec against read-only logcat whitelist (rejecting -c/-G/-P/-f/etc. and shell metachars).
	filterArgs, err := parseLogcatFilterArgs(filterSpec)
	if err != nil {
		return err
	}

	if c.effectiveBackend() == BackendCLI {
		args := []string{"-s", serial, "logcat", "-v", "threadtime"}
		if len(filterArgs) > 0 {
			args = append(args, filterArgs...)
		}
		cmd := exec.CommandContext(ctx, c.effectiveADBBin(), args...)
		cmd.WaitDelay = 5 * time.Second
		configureHiddenCmd(cmd)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return apperr.Wrap(apperr.CodeLogStreamBroken, "无法创建 adb logcat 输出管道。", "", err)
		}
		stderrBuf := &adbCappedBuffer{limit: 32 << 10}
		cmd.Stderr = stderrBuf
		if err := cmd.Start(); err != nil {
			return apperr.Wrap(apperr.CodeADBNotConnected, "无法启动官方 adb.exe 抓取 logcat。", c.effectiveADBBin(), err)
		}
		stopCLI := context.AfterFunc(ctx, func() {
			_ = stdout.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		})
		defer stopCLI()
		readErr := scanLines(ctx, stdout, onLine)
		if readErr != nil && ctx.Err() == nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		waitErr := cmd.Wait()
		if ctx.Err() != nil {
			return nil
		}
		detail := fmt.Sprintf("serial=%s stderr=%q", serial, stderrBuf.String())
		if readErr != nil {
			return apperr.Wrap(apperr.CodeLogStreamBroken, "adb logcat 日志流意外中断。", detail, readErr)
		}
		if waitErr != nil {
			return apperr.Wrap(apperr.CodeLogStreamBroken, "adb logcat 进程异常退出。", detail, waitErr)
		}
		return apperr.Wrap(apperr.CodeLogStreamBroken, "adb logcat 日志流意外结束（设备可能已断开或未授权）。", detail, io.EOF)
	}

	// Mainline pure-Go ADB smart-socket streaming
	conn, err := c.dialADB(ctx)
	if err != nil {
		return err
	}
	stopWatch := context.AfterFunc(ctx, func() {
		_ = conn.SetReadDeadline(time.Now())
		_ = conn.Close()
	})
	defer stopWatch()
	defer conn.Close()

	if err := sendADBCmd(conn, "host:transport:"+serial); err != nil {
		return err
	}
	shellCmd := "logcat -v threadtime"
	if len(filterArgs) > 0 {
		shellCmd += " " + formatShellLogcatArgs(filterArgs)
	}
	if err := sendADBCmd(conn, "shell:"+shellCmd); err != nil {
		return err
	}
	if err := scanLines(ctx, conn, onLine); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return apperr.Wrap(apperr.CodeLogStreamBroken, "设备 logcat 流连接中断。", serial, err)
	}
	if ctx.Err() != nil {
		return nil
	}
	return apperr.Wrap(apperr.CodeLogStreamBroken, "设备 logcat 日志流意外断开（EOF）。", serial, io.EOF)
}

func scanLines(ctx context.Context, r io.Reader, onLine func(string)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 2<<20)
	for sc.Scan() {
		if ctx.Err() != nil {
			return nil
		}
		onLine(sc.Text())
	}
	return sc.Err()
}

type adbCappedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *adbCappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			b.buf.Write(p)
		} else {
			b.buf.Write(p[:rem])
		}
	}
	return len(p), nil
}

func (b *adbCappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

var allowedLogcatBuffers = map[string]bool{
	"main":    true,
	"system":  true,
	"crash":   true,
	"events":  true,
	"radio":   true,
	"all":     true,
	"default": true,
}

var allowedLogcatLevels = map[string]bool{
	"V": true, "D": true, "I": true, "W": true, "E": true, "F": true, "S": true,
}

func isValidLogcatBufferSpec(spec string) bool {
	if spec == "" {
		return false
	}
	for _, part := range strings.Split(spec, ",") {
		if !allowedLogcatBuffers[strings.ToLower(strings.TrimSpace(part))] {
			return false
		}
	}
	return true
}

func isValidLogcatTagSpec(tok string) bool {
	tag, lvl, ok := strings.Cut(tok, ":")
	if !ok || tag == "" || !allowedLogcatLevels[lvl] {
		return false
	}
	if tag == "*" {
		return true
	}
	if strings.HasPrefix(tag, "-") {
		return false
	}
	for _, r := range tag {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'):
		case r == '.' || r == '_' || r == '-' || r == '/':
		default:
			return false
		}
	}
	return true
}

func isSafeLogcatRegex(expr string) bool {
	if expr == "" || len(expr) > 256 {
		return false
	}
	for _, r := range expr {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	if strings.ContainsAny(expr, ";|&`$><\r\n'\"\\") {
		return false
	}
	_, err := regexp.Compile(expr)
	return err == nil
}

// parseLogcatFilterArgs validates filterSpec against a strict read-only logcat whitelist.
// Allowed: Tag:Level / *:Level (V|D|I|W|E|F|S), -s, -b <buf> / -b<buf>, and -e <regex> / -e<regex>.
func parseLogcatFilterArgs(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return nil, apperr.New(apperr.CodeInvalidPath, "logcat 过滤参数包含控制字符，已拒绝执行。", s)
		}
	}
	if strings.ContainsAny(s, ";|&`$><\r\n'\"\\") {
		return nil, apperr.New(apperr.CodeInvalidPath, "logcat 过滤参数包含非法 Shell 元字符，已拒绝执行。", s)
	}
	tokens := strings.Fields(s)
	args := make([]string, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		switch {
		case tok == "-s":
			args = append(args, "-s")
		case tok == "-b":
			if i+1 >= len(tokens) || !isValidLogcatBufferSpec(tokens[i+1]) {
				return nil, apperr.New(apperr.CodeInvalidPath, "logcat -b 缓冲区参数无效（仅允许 main/system/crash/events/radio/all/default）。", s)
			}
			args = append(args, "-b", strings.ToLower(tokens[i+1]))
			i++
		case strings.HasPrefix(tok, "-b") && len(tok) > 2:
			bufSpec := tok[2:]
			if !isValidLogcatBufferSpec(bufSpec) {
				return nil, apperr.New(apperr.CodeInvalidPath, "logcat -b 缓冲区参数无效（仅允许 main/system/crash/events/radio/all/default）。", tok)
			}
			args = append(args, "-b", strings.ToLower(bufSpec))
		case tok == "-e":
			if i+1 >= len(tokens) || !isSafeLogcatRegex(tokens[i+1]) {
				return nil, apperr.New(apperr.CodeInvalidPath, "logcat -e 正则过滤表达式无效或包含不允许的字符。", s)
			}
			args = append(args, "-e", tokens[i+1])
			i++
		case strings.HasPrefix(tok, "-e") && len(tok) > 2:
			expr := tok[2:]
			if !isSafeLogcatRegex(expr) {
				return nil, apperr.New(apperr.CodeInvalidPath, "logcat -e 正则过滤表达式无效或包含不允许的字符。", tok)
			}
			args = append(args, "-e", expr)
		case strings.HasPrefix(tok, "-"):
			return nil, apperr.New(apperr.CodeBlocked, fmt.Sprintf("ADB 日志抓取严格遵循只读模式，已拦截禁止的 logcat 标志：%s", tok), tok)
		default:
			if !isValidLogcatTagSpec(tok) {
				return nil, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("无效的 logcat 过滤表达式：%s（应为 Tag:V|D|I|W|E|F|S 或 *:Level）。", tok), tok)
			}
			args = append(args, tok)
		}
	}
	return args, nil
}

func formatShellLogcatArgs(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		// All tokens are guaranteed single-quote-free by parseLogcatFilterArgs; single-quoting
		// prevents /system/bin/sh from expanding glob characters like `*` or regex metacharacters.
		if strings.ContainsAny(a, "*?[]()^$+") {
			quoted[i] = "'" + a + "'"
		} else {
			quoted[i] = a
		}
	}
	return strings.Join(quoted, " ")
}
