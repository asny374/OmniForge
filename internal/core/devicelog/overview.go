package devicelog

import (
	"bufio"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// PartitionMountInfo describes one mounted Android partition's filesystem type, mount flags, and capacity.
type PartitionMountInfo struct {
	MountPoint string `json:"mountPoint"`
	Filesystem string `json:"filesystem"`
	Size       string `json:"size"`
	Used       string `json:"used"`
	Available  string `json:"available"`
	UsePercent string `json:"usePercent"`
	MountFlags string `json:"mountFlags,omitempty"` // ro / rw
}

// DevicePropItem represents one raw Android system property from `getprop`.
type DevicePropItem struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

const overviewShellProbeCmd = "" +
	"echo '===OMNI_SEC:UNAME_R==='; uname -r 2>/dev/null; " +
	"echo '===OMNI_SEC:UNAME_A==='; uname -a 2>/dev/null; " +
	"echo '===OMNI_SEC:SELINUX==='; getenforce 2>/dev/null; " +
	"echo '===OMNI_SEC:ID==='; id 2>/dev/null; " +
	"echo '===OMNI_SEC:SU==='; which su 2>/dev/null; " +
	"echo '===OMNI_SEC:UPTIME==='; cat /proc/uptime 2>/dev/null; " +
	"echo '===OMNI_SEC:CPUINFO==='; cat /proc/cpuinfo 2>/dev/null; " +
	"echo '===OMNI_SEC:MEMINFO==='; head -n 20 /proc/meminfo 2>/dev/null; " +
	"echo '===OMNI_SEC:MOUNT==='; mount 2>/dev/null; " +
	"echo '===OMNI_SEC:DF==='; df -h 2>/dev/null; " +
	"echo '===OMNI_SEC:WMSIZE==='; wm size 2>/dev/null; " +
	"echo '===OMNI_SEC:WMDENSITY==='; wm density 2>/dev/null; " +
	"echo '===OMNI_SEC:BATTERY==='; dumpsys battery 2>/dev/null; " +
	"echo '===OMNI_SEC:IP==='; ip -4 addr 2>/dev/null; " +
	"echo '===OMNI_SEC:PKGS_SYS==='; pm list packages -s 2>/dev/null | wc -l; " +
	"echo '===OMNI_SEC:PKGS_USR==='; pm list packages -3 2>/dev/null | wc -l"

// parseGetPropOutput parses standard `getprop` `[key]: [value]` output into a lookup map and sorted list.
func parseGetPropOutput(raw string) (map[string]string, []DevicePropItem) {
	props := make(map[string]string, 256)
	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(make([]byte, 32<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "[") {
			continue
		}
		sep := strings.Index(line, "]: [")
		if sep <= 1 {
			continue
		}
		key := strings.TrimSpace(line[1:sep])
		val := line[sep+4:]
		val = strings.TrimSuffix(val, "]")
		val = strings.TrimSpace(val)
		if key != "" {
			props[key] = val
		}
	}
	items := make([]DevicePropItem, 0, len(props))
	for k, v := range props {
		items = append(items, DevicePropItem{Key: k, Value: v})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Key < items[j].Key
	})
	return props, items
}

func firstProp(props map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(props[k]); v != "" {
			return v
		}
	}
	return ""
}

func formatBoolProp(v, trueLabel, falseLabel string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "yes":
		return trueLabel
	case "false", "0", "no":
		return falseLabel
	default:
		return valOrUnread(v)
	}
}

func formatBootloaderState(lockedRaw string) string {
	switch strings.TrimSpace(lockedRaw) {
	case "0":
		return "已解锁 (unlocked)"
	case "1":
		return "已锁定 (locked)"
	default:
		return valOrUnread(lockedRaw)
	}
}

func deriveOSDisplayName(props map[string]string) string {
	if v := firstProp(props, "ro.mi.os.version.incremental", "ro.mi.os.version.name"); v != "" {
		return "HyperOS " + v
	}
	if v := firstProp(props, "ro.miui.ui.version.name"); v != "" {
		inc := firstProp(props, "ro.build.version.incremental")
		if inc != "" {
			return fmt.Sprintf("MIUI %s (%s)", v, inc)
		}
		return "MIUI " + v
	}
	if v := firstProp(props, "ro.build.version.oplusrom", "ro.rom.different.version", "ro.build.display.oplus"); v != "" {
		return "ColorOS / OxygenOS " + v
	}
	if v := firstProp(props, "ro.build.version.oneui"); v != "" {
		return "One UI " + v
	}
	if v := firstProp(props, "ro.build.version.emui", "ro.build.version.magic"); v != "" {
		return v
	}
	if v := firstProp(props, "ro.lineage.display.version", "ro.modversion"); v != "" {
		return v
	}
	return valOrUnread(firstProp(props, "ro.build.display.id"))
}

func populateOverviewFromProps(info *DeviceInfo, props map[string]string, allItems []DevicePropItem) {
	info.Model = valOrUnread(firstProp(props, "ro.product.model", "ro.product.vendor.model", "ro.product.system.model"))
	info.Brand = valOrUnread(firstProp(props, "ro.product.brand", "ro.product.vendor.brand", "ro.product.system.brand"))
	info.Manufacturer = valOrUnread(firstProp(props, "ro.product.manufacturer", "ro.product.vendor.manufacturer"))
	info.MarketName = valOrUnread(firstProp(props, "ro.product.marketname", "ro.product.vendor.marketname", "ro.vendor.oplus.market.name", "ro.config.marketing_name"))
	info.DeviceCode = valOrUnread(firstProp(props, "ro.product.device", "ro.product.vendor.device", "ro.build.product"))
	info.ProductName = valOrUnread(firstProp(props, "ro.product.name", "ro.product.vendor.name"))
	info.Board = valOrUnread(firstProp(props, "ro.product.board"))
	info.AndroidVersion = valOrUnread(firstProp(props, "ro.build.version.release"))
	info.SDKVersion = valOrUnread(firstProp(props, "ro.build.version.sdk"))
	info.BuildFingerprint = valOrUnread(firstProp(props, "ro.build.fingerprint", "ro.system.build.fingerprint"))
	info.SecurityPatch = valOrUnread(firstProp(props, "ro.build.version.security_patch"))
	info.OSDisplayName = deriveOSDisplayName(props)
	info.IncrementalVer = valOrUnread(firstProp(props, "ro.build.version.incremental"))
	info.BuildType = valOrUnread(firstProp(props, "ro.build.type"))
	info.BuildTags = valOrUnread(firstProp(props, "ro.build.tags"))
	info.BuildDate = valOrUnread(firstProp(props, "ro.build.date"))
	info.Locale = valOrUnread(firstProp(props, "persist.sys.locale", "ro.product.locale"))
	info.Region = valOrUnread(firstProp(props, "ro.miui.region", "persist.sys.country", "ro.csc.country_code"))
	info.TimeZone = valOrUnread(firstProp(props, "persist.sys.timezone"))

	info.BootloaderState = formatBootloaderState(firstProp(props, "ro.boot.flash.locked"))
	info.VerifiedBootState = valOrUnread(firstProp(props, "ro.boot.verifiedbootstate"))
	info.VBMetaDigest = valOrUnread(firstProp(props, "ro.boot.vbmeta.digest"))
	info.VBMetaDeviceState = valOrUnread(firstProp(props, "ro.boot.vbmeta.device_state"))
	info.ABUpdate = formatBoolProp(firstProp(props, "ro.build.ab_update"), "支持 A/B (Virtual A/B)", "非 A/B (仅 A 槽)")
	info.CurrentSlot = valOrUnread(firstProp(props, "ro.boot.slot_suffix"))
	info.DynamicPartitions = formatBoolProp(firstProp(props, "ro.boot.dynamic_partitions"), "已启用动态分区 (super)", "传统固定分区")
	info.SuperPartition = valOrUnread(firstProp(props, "ro.boot.super_partition"))
	info.TrebleEnabled = formatBoolProp(firstProp(props, "ro.treble.enabled"), "已启用 Treble", "未启用")
	info.VNDKVersion = valOrUnread(firstProp(props, "ro.vndk.version", "ro.board.api_level"))
	info.CryptoState = valOrUnread(firstProp(props, "ro.crypto.state"))
	info.CryptoType = valOrUnread(firstProp(props, "ro.crypto.type"))
	info.WarrantyBit = valOrUnread(firstProp(props, "ro.boot.warranty_bit", "ro.warranty_bit"))

	info.CPUABI = valOrUnread(firstProp(props, "ro.product.cpu.abi"))
	info.CPUABIList = valOrUnread(firstProp(props, "ro.product.cpu.abilist"))
	info.SoCPlatform = valOrUnread(firstProp(props, "ro.board.platform"))
	socMan := firstProp(props, "ro.soc.manufacturer")
	socMod := firstProp(props, "ro.soc.model")
	if socMan != "" && socMod != "" {
		info.SoCModel = socMan + " " + socMod
	} else {
		info.SoCModel = valOrUnread(firstProp(props, "ro.soc.model", "ro.hardware.chipname", "ro.mediatek.platform"))
	}
	info.Hardware = valOrUnread(firstProp(props, "ro.hardware"))
	info.AllProps = allItems
	info.AllPropsCount = len(allItems)
}

func parseOverviewSections(raw string) map[string]string {
	sections := make(map[string]string)
	var curKey string
	var buf strings.Builder
	flush := func() {
		if curKey != "" {
			sections[curKey] = strings.TrimSpace(buf.String())
			buf.Reset()
		}
	}
	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(make([]byte, 32<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "===OMNI_SEC:") && strings.HasSuffix(trimmed, "===") {
			flush()
			curKey = strings.TrimSuffix(strings.TrimPrefix(trimmed, "===OMNI_SEC:"), "===")
			continue
		}
		if curKey != "" {
			if buf.Len() > 0 {
				buf.WriteByte('\n')
			}
			buf.WriteString(line)
		}
	}
	flush()
	return sections
}

func formatKBHuman(kb uint64) string {
	if kb == 0 {
		return "未读到"
	}
	mib := float64(kb) / 1024.0
	if mib >= 1024.0 {
		return fmt.Sprintf("%.2f GiB (%.0f MiB)", mib/1024.0, mib)
	}
	return fmt.Sprintf("%.0f MiB", mib)
}

func parseMemInfoSection(sec string) (total, avail, swap string) {
	var totalKB, availKB, swapKB uint64
	sc := bufio.NewScanner(strings.NewReader(sec))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		val, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSuffix(fields[0], ":") {
		case "MemTotal":
			totalKB = val
		case "MemAvailable":
			availKB = val
		case "SwapTotal":
			swapKB = val
		}
	}
	return formatKBHuman(totalKB), formatKBHuman(availKB), formatKBHuman(swapKB)
}

func parseCPUInfoSection(sec string) (cores int, hw string) {
	sc := bufio.NewScanner(strings.NewReader(sec))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "processor") && strings.Contains(line, ":") {
			cores++
		} else if hw == "" && (strings.HasPrefix(line, "Hardware") || strings.HasPrefix(line, "model name")) {
			if _, v, ok := strings.Cut(line, ":"); ok {
				hw = strings.TrimSpace(v)
			}
		}
	}
	return cores, valOrUnread(hw)
}

func parseUptimeSection(sec string) string {
	fields := strings.Fields(sec)
	if len(fields) == 0 {
		return "未读到"
	}
	secsFloat, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || secsFloat < 0 {
		return "未读到"
	}
	totalSecs := int64(secsFloat)
	days := totalSecs / 86400
	hours := (totalSecs % 86400) / 3600
	mins := (totalSecs % 3600) / 60
	if days > 0 {
		return fmt.Sprintf("%d 天 %d 小时 %d 分钟", days, hours, mins)
	}
	if hours > 0 {
		return fmt.Sprintf("%d 小时 %d 分钟", hours, mins)
	}
	return fmt.Sprintf("%d 分钟 %d 秒", mins, totalSecs%60)
}

func parseMountAndDF(mountSec, dfSec string) ([]PartitionMountInfo, string) {
	// Key Android partitions relevant to ROM builders & flashing
	wantedOrder := []string{"/", "/system", "/system_ext", "/vendor", "/product", "/odm", "/mi_ext", "/my_product", "/data", "/metadata", "/cache"}
	wantedSet := make(map[string]bool, len(wantedOrder))
	for _, mp := range wantedOrder {
		wantedSet[mp] = true
	}

	type mountMeta struct {
		fs    string
		flags string
	}
	mounts := make(map[string]mountMeta)
	scM := bufio.NewScanner(strings.NewReader(mountSec))
	for scM.Scan() {
		fields := strings.Fields(scM.Text())
		// Standard Android mount format: `<dev> on <mp> type <fs> (<opts>)`
		if len(fields) >= 6 && fields[1] == "on" && fields[3] == "type" {
			mp := fields[2]
			fs := fields[4]
			opts := strings.Trim(fields[5], "()")
			flag := ""
			for _, tok := range strings.Split(opts, ",") {
				if tok == "ro" || tok == "rw" {
					flag = tok
					break
				}
			}
			if wantedSet[mp] {
				mounts[mp] = mountMeta{fs: fs, flags: flag}
			}
		}
	}

	type dfMeta struct {
		size, used, avail, pct string
	}
	dfs := make(map[string]dfMeta)
	scD := bufio.NewScanner(strings.NewReader(dfSec))
	for scD.Scan() {
		fields := strings.Fields(scD.Text())
		if len(fields) < 6 || strings.EqualFold(fields[0], "Filesystem") {
			continue
		}
		mp := fields[len(fields)-1]
		if wantedSet[mp] {
			dfs[mp] = dfMeta{
				size:  fields[1],
				used:  fields[2],
				avail: fields[3],
				pct:   fields[4],
			}
		}
	}

	out := make([]PartitionMountInfo, 0, len(wantedOrder))
	dataSummary := "未读到"
	for _, mp := range wantedOrder {
		mm, hasM := mounts[mp]
		dm, hasD := dfs[mp]
		if !hasM && !hasD {
			continue
		}
		item := PartitionMountInfo{
			MountPoint: mp,
			Filesystem: valOrUnread(mm.fs),
			Size:       valOrUnread(dm.size),
			Used:       valOrUnread(dm.used),
			Available:  valOrUnread(dm.avail),
			UsePercent: valOrUnread(dm.pct),
			MountFlags: mm.flags,
		}
		out = append(out, item)
		if mp == "/data" && hasD {
			dataSummary = fmt.Sprintf("可用 %s / 总计 %s（已用 %s）", dm.avail, dm.size, dm.pct)
		}
	}
	return out, dataSummary
}

func parseBatterySection(sec string) (level, status, temp, volt, health string) {
	level, status, temp, volt, health = "未读到", "未读到", "未读到", "未读到", "未读到"
	var ac, usb, wireless bool
	var statusCode, healthCode string
	sc := bufio.NewScanner(strings.NewReader(sec))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		switch k {
		case "level":
			if v != "" {
				level = v + "%"
			}
		case "status":
			statusCode = v
		case "health":
			healthCode = v
		case "temperature":
			if iv, err := strconv.Atoi(v); err == nil {
				temp = fmt.Sprintf("%.1f °C", float64(iv)/10.0)
			}
		case "voltage":
			if iv, err := strconv.Atoi(v); err == nil && iv > 0 {
				if iv > 10000 { // microvolts on some kernels
					volt = fmt.Sprintf("%.2f V", float64(iv)/1000000.0)
				} else {
					volt = fmt.Sprintf("%.2f V", float64(iv)/1000.0)
				}
			}
		case "ac powered":
			ac = strings.EqualFold(v, "true")
		case "usb powered":
			usb = strings.EqualFold(v, "true")
		case "wireless powered":
			wireless = strings.EqualFold(v, "true")
		}
	}
	switch statusCode {
	case "2":
		status = "充电中"
	case "3":
		status = "放电中"
	case "4":
		status = "未充电"
	case "5":
		status = "已充满"
	}
	var sources []string
	if ac {
		sources = append(sources, "AC")
	}
	if usb {
		sources = append(sources, "USB")
	}
	if wireless {
		sources = append(sources, "无线")
	}
	if len(sources) > 0 && status != "未读到" {
		status = fmt.Sprintf("%s (%s)", status, strings.Join(sources, "+"))
	}
	switch healthCode {
	case "2":
		health = "良好"
	case "3":
		health = "过热"
	case "4":
		health = "已损坏"
	case "5":
		health = "过压"
	case "7":
		health = "过冷"
	}
	return level, status, temp, volt, health
}

func parseIPv4Section(sec string) string {
	var ips []string
	curIf := ""
	sc := bufio.NewScanner(strings.NewReader(sec))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if fields := strings.Fields(line); len(fields) >= 2 && strings.HasSuffix(fields[0], ":") {
			curIf = strings.TrimSuffix(fields[1], ":")
		} else if strings.HasPrefix(line, "inet ") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				ip := fields[1]
				if strings.HasPrefix(ip, "127.") {
					continue
				}
				if curIf != "" {
					ips = append(ips, fmt.Sprintf("%s: %s", curIf, ip))
				} else {
					ips = append(ips, ip)
				}
			}
		}
	}
	if len(ips) == 0 {
		return "未读到"
	}
	return strings.Join(ips, " · ")
}

func parseWMValue(sec string) string {
	var parts []string
	sc := bufio.NewScanner(strings.NewReader(sec))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line != "" && !strings.Contains(strings.ToLower(line), "not found") && !strings.Contains(strings.ToLower(line), "permission") {
			parts = append(parts, line)
		}
	}
	if len(parts) == 0 {
		return "未读到"
	}
	return strings.Join(parts, " / ")
}

func parseCountSection(sec string) string {
	fields := strings.Fields(sec)
	if len(fields) == 0 {
		return "未读到"
	}
	if _, err := strconv.Atoi(fields[0]); err != nil {
		return "未读到"
	}
	return fields[0]
}

func populateOverviewFromShellSections(info *DeviceInfo, sec map[string]string) {
	if v := strings.TrimSpace(sec["UNAME_R"]); v != "" {
		info.KernelVersion = v
	}
	info.KernelFull = valOrUnread(sec["UNAME_A"])
	info.SELinuxMode = valOrUnread(sec["SELINUX"])
	info.ShellUser = valOrUnread(sec["ID"])

	suPath := strings.TrimSpace(sec["SU"])
	idStr := strings.ToLower(sec["ID"])
	if strings.Contains(idStr, "uid=0(root)") {
		info.RootStatus = "Shell 已具有 Root 权限 (uid=0)"
	} else if suPath != "" && strings.HasPrefix(suPath, "/") {
		info.RootStatus = fmt.Sprintf("检测到 su 二进制 (%s)", suPath)
	} else {
		info.RootStatus = "普通 Shell 权限（未检测到 su 或已隐藏）"
	}

	info.Uptime = parseUptimeSection(sec["UPTIME"])
	info.CPUCores, info.CPUHardwareInfo = parseCPUInfoSection(sec["CPUINFO"])
	info.MemTotal, info.MemAvailable, info.SwapTotal = parseMemInfoSection(sec["MEMINFO"])
	info.Partitions, info.DataStorage = parseMountAndDF(sec["MOUNT"], sec["DF"])
	info.ScreenResolution = parseWMValue(sec["WMSIZE"])
	info.ScreenDensity = parseWMValue(sec["WMDENSITY"])
	info.BatteryLevel, info.BatteryStatus, info.BatteryTemp, info.BatteryVoltage, info.BatteryHealth = parseBatterySection(sec["BATTERY"])
	info.IPAddresses = parseIPv4Section(sec["IP"])
	info.SystemAppCount = parseCountSection(sec["PKGS_SYS"])
	info.UserAppCount = parseCountSection(sec["PKGS_USR"])
}
