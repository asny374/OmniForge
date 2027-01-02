package toolset

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"omniforge/internal/core/apperr"
)

// ExternalToolName identifies a user-supplied external binary integrated into OmniForge.
type ExternalToolName string

const (
	ToolMagiskboot ExternalToolName = "magiskboot"
	ToolAapt2      ExternalToolName = "aapt2"
	ToolApksigner  ExternalToolName = "apksigner"
	ToolZipalign   ExternalToolName = "zipalign"
	ToolSecilc     ExternalToolName = "secilc"
)

// ExternalToolPaths mirrors the configured external tool paths from settings.PathsConfig.
type ExternalToolPaths struct {
	ToolsWorkDir   string
	MagiskbootPath string
	Aapt2Path      string
	ApksignerPath  string
	ZipalignPath   string
	SecilcPath     string
}

// ExternalToolStatus describes discovery status for one external binary.
type ExternalToolStatus struct {
	Name           ExternalToolName `json:"name"`
	DisplayName    string           `json:"displayName"`
	Role           string           `json:"role"`
	Found          bool             `json:"found"`
	Path           string           `json:"path,omitempty"`
	ConfiguredPath string           `json:"configuredPath,omitempty"`
	Source         string           `json:"source"` // configured | external_dir | android_sdk | path | missing
	RecommendedDir string           `json:"recommendedDir"`
	Hint           string           `json:"hint"`
}

type externalToolDef struct {
	name        ExternalToolName
	displayName string
	role        string
	winNames    []string
	unixNames   []string
	androidSDK  bool
}

var externalToolDefs = map[ExternalToolName]externalToolDef{
	ToolMagiskboot: {
		name:        ToolMagiskboot,
		displayName: "magiskboot",
		role:        "Boot / init_boot / vendor_boot 解包、Ramdisk 处理与重打包",
		winNames:    []string{"magiskboot.exe", "magiskboot"},
		unixNames:   []string{"magiskboot"},
		androidSDK:  false,
	},
	ToolAapt2: {
		name:        ToolAapt2,
		displayName: "aapt2",
		role:        "APK 资源编译与链接（Android SDK build-tools）",
		winNames:    []string{"aapt2.exe", "aapt2"},
		unixNames:   []string{"aapt2"},
		androidSDK:  true,
	},
	ToolApksigner: {
		name:        ToolApksigner,
		displayName: "apksigner",
		role:        "APK v1/v2/v3/v4 签名与签名校验（使用用户自备 keystore）",
		winNames:    []string{"apksigner.bat", "apksigner.exe", "apksigner.cmd", "apksigner.jar", "apksigner"},
		unixNames:   []string{"apksigner", "apksigner.jar"},
		androidSDK:  true,
	},
	ToolZipalign: {
		name:        ToolZipalign,
		displayName: "zipalign",
		role:        "APK 4 字节对齐（签名步骤前可选/推荐执行）",
		winNames:    []string{"zipalign.exe", "zipalign"},
		unixNames:   []string{"zipalign"},
		androidSDK:  true,
	},
	ToolSecilc: {
		name:        ToolSecilc,
		displayName: "secilc",
		role:        "SELinux CIL 策略编译验证（Enforcing 闭环检查）",
		winNames:    []string{"secilc.exe", "secilc"},
		unixNames:   []string{"secilc"},
		androidSDK:  false,
	},
}

// ExternalToolsDropDir returns the standard directory where users can drop external tools.
func ExternalToolsDropDir(toolsWorkDir string) string {
	clean := strings.TrimSpace(toolsWorkDir)
	if clean == "" {
		return "OmniForge_Data\\.internal\\tools_runtime\\external"
	}
	return filepath.Join(filepath.Clean(clean), "external")
}

// ResolveExternalTool locates an external tool strictly without silent fallback.
// Search order:
//  1. Explicit configuredPath (if non-empty, must exist as a file or an error is returned immediately)
//  2. <toolsWorkDir>/external/<exe> and <toolsWorkDir>/<exe>
//  3. System PATH
//  4. Android SDK build-tools (for aapt2, apksigner, zipalign)
func ResolveExternalTool(name ExternalToolName, configuredPath, toolsWorkDir string) (ExternalToolStatus, error) {
	def, ok := externalToolDefs[name]
	if !ok {
		return ExternalToolStatus{}, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("未知外部工具名：%s", name), string(name))
	}
	recDir := ExternalToolsDropDir(toolsWorkDir)
	candidates := def.unixNames
	if runtime.GOOS == "windows" {
		candidates = def.winNames
	}
	primaryExe := candidates[0]
	hint := buildMissingToolHint(def, primaryExe, recDir)
	base := ExternalToolStatus{
		Name:           def.name,
		DisplayName:    def.displayName,
		Role:           def.role,
		ConfiguredPath: strings.TrimSpace(configuredPath),
		Source:         "missing",
		RecommendedDir: recDir,
		Hint:           hint,
	}

	// 1. Explicit configured path: never silently ignore a broken configured path.
	if cfg := strings.TrimSpace(configuredPath); cfg != "" {
		cleanCfg := filepath.Clean(cfg)
		if st, err := os.Stat(cleanCfg); err == nil && !st.IsDir() {
			base.Found = true
			base.Path = cleanCfg
			base.Source = "configured"
			return base, nil
		}
		if st, err := os.Stat(cleanCfg); err == nil && st.IsDir() {
			for _, cand := range candidates {
				p := filepath.Join(cleanCfg, cand)
				if fst, fErr := os.Stat(p); fErr == nil && !fst.IsDir() {
					base.Found = true
					base.Path = p
					base.Source = "configured"
					return base, nil
				}
			}
		}
		return base, apperr.New(
			apperr.CodeToolNotFound,
			fmt.Sprintf("已配置的外部工具 %s 路径不存在或不是可执行文件：%s。请在「设置 → 外部工具链路径」重新指定，或清空后将 %s 放入 %s。", def.displayName, cleanCfg, primaryExe, recDir),
			cleanCfg,
		)
	}

	// 2. Standard drop directories under toolsWorkDir.
	if strings.TrimSpace(toolsWorkDir) != "" {
		dirs := []string{
			filepath.Join(filepath.Clean(toolsWorkDir), "external"),
			filepath.Clean(toolsWorkDir),
		}
		for _, dir := range dirs {
			for _, cand := range candidates {
				p := filepath.Join(dir, cand)
				if st, err := os.Stat(p); err == nil && !st.IsDir() {
					base.Found = true
					base.Path = p
					base.Source = "external_dir"
					return base, nil
				}
			}
		}
	}

	// 3. System PATH.
	for _, cand := range candidates {
		if strings.HasSuffix(strings.ToLower(cand), ".jar") {
			continue
		}
		if found, err := exec.LookPath(cand); err == nil && strings.TrimSpace(found) != "" {
			base.Found = true
			base.Path = filepath.Clean(found)
			base.Source = "path"
			return base, nil
		}
	}

	// 4. Android SDK build-tools auto-discovery for aapt2 / apksigner / zipalign.
	if def.androidSDK {
		if found := findInAndroidBuildTools(candidates); found != "" {
			base.Found = true
			base.Path = found
			base.Source = "android_sdk"
			return base, nil
		}
	}

	return base, apperr.New(
		apperr.CodeToolNotFound,
		fmt.Sprintf("未找到外部工具 %s。%s", def.displayName, hint),
		string(def.name),
	)
}

// InspectExternalTools returns live discovery status for all 4 external tools.
func InspectExternalTools(paths ExternalToolPaths) []ExternalToolStatus {
	order := []struct {
		name ExternalToolName
		cfg  string
	}{
		{ToolMagiskboot, paths.MagiskbootPath},
		{ToolAapt2, paths.Aapt2Path},
		{ToolApksigner, paths.ApksignerPath},
		{ToolZipalign, paths.ZipalignPath},
		{ToolSecilc, paths.SecilcPath},
	}
	out := make([]ExternalToolStatus, 0, len(order))
	for _, item := range order {
		st, _ := ResolveExternalTool(item.name, item.cfg, paths.ToolsWorkDir)
		out = append(out, st)
	}
	return out
}

func buildMissingToolHint(def externalToolDef, primaryExe, recDir string) string {
	if def.androidSDK {
		return fmt.Sprintf("请将 %s 放入 %s，或安装 Android SDK Build-Tools（%%LOCALAPPDATA%%\\Android\\Sdk\\build-tools），也可以在「设置 → 外部工具链路径」中手动指定路径。", primaryExe, recDir)
	}
	return fmt.Sprintf("请将 %s 放入 %s，或在「设置 → 外部工具链路径」中手动指定其绝对路径。", primaryExe, recDir)
}

func findInAndroidBuildTools(candidates []string) string {
	sdkRoots := make([]string, 0, 4)
	seen := make(map[string]bool)
	addRoot := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		key := strings.ToLower(clean)
		if seen[key] {
			return
		}
		seen[key] = true
		sdkRoots = append(sdkRoots, clean)
	}
	addRoot(os.Getenv("ANDROID_HOME"))
	addRoot(os.Getenv("ANDROID_SDK_ROOT"))
	if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
		addRoot(filepath.Join(localApp, "Android", "Sdk"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		addRoot(filepath.Join(home, "AppData", "Local", "Android", "Sdk"))
		addRoot(filepath.Join(home, "Android", "Sdk"))
	}

	for _, sdkRoot := range sdkRoots {
		btRoot := filepath.Join(sdkRoot, "build-tools")
		entries, err := os.ReadDir(btRoot)
		if err != nil {
			continue
		}
		var dirs []string
		for _, de := range entries {
			if de.IsDir() {
				dirs = append(dirs, de.Name())
			}
		}
		sort.Slice(dirs, func(i, j int) bool {
			return compareVersionStrings(dirs[i], dirs[j]) > 0
		})
		for _, ver := range dirs {
			verDir := filepath.Join(btRoot, ver)
			for _, cand := range candidates {
				p := filepath.Join(verDir, cand)
				if st, sErr := os.Stat(p); sErr == nil && !st.IsDir() {
					return p
				}
			}
		}
	}
	return ""
}

func compareVersionStrings(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var sa, sb string
		if i < len(pa) {
			sa = pa[i]
		}
		if i < len(pb) {
			sb = pb[i]
		}
		ia, ea := strconv.Atoi(sa)
		ib, eb := strconv.Atoi(sb)
		if ea == nil && eb == nil {
			if ia != ib {
				if ia > ib {
					return 1
				}
				return -1
			}
			continue
		}
		if cmp := strings.Compare(sa, sb); cmp != 0 {
			return cmp
		}
	}
	return 0
}

// ResolveJavaExe locates a Java executable for running `.jar` / `apksigner.bat`.
func ResolveJavaExe() string {
	exeName := "java"
	if runtime.GOOS == "windows" {
		exeName = "java.exe"
	}
	if p, err := exec.LookPath(exeName); err == nil && p != "" {
		return filepath.Clean(p)
	}
	if jh := strings.TrimSpace(os.Getenv("JAVA_HOME")); jh != "" {
		p := filepath.Join(jh, "bin", exeName)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if runtime.GOOS == "windows" {
		probePatterns := []string{
			`C:\Program Files\Android\Android Studio\jbr\bin\java.exe`,
			`C:\Program Files\Java\*\bin\java.exe`,
			`C:\Program Files\Eclipse Adoptium\*\bin\java.exe`,
			`C:\Program Files\Microsoft\jdk-*\bin\java.exe`,
			`C:\Program Files\Zulu\*\bin\java.exe`,
		}
		for _, pat := range probePatterns {
			matches, _ := filepath.Glob(pat)
			sort.Strings(matches)
			for i := len(matches) - 1; i >= 0; i-- {
				if st, err := os.Stat(matches[i]); err == nil && !st.IsDir() {
					return matches[i]
				}
			}
		}
	}
	return ""
}

// BuildExternalToolCommand creates an *exec.Cmd ready to invoke an external binary (.exe, .bat/.cmd, or .jar)
// with hidden console windows on Windows and Java PATH augmentation when needed.
func BuildExternalToolCommand(ctx context.Context, toolPath string, args ...string) (*exec.Cmd, error) {
	cleanPath := filepath.Clean(strings.TrimSpace(toolPath))
	if cleanPath == "" {
		return nil, apperr.New(apperr.CodeToolNotFound, "外部工具路径不能为空。", "")
	}
	ext := strings.ToLower(filepath.Ext(cleanPath))
	var cmd *exec.Cmd
	switch ext {
	case ".jar":
		javaExe := ResolveJavaExe()
		if javaExe == "" {
			return nil, apperr.New(
				apperr.CodeToolNotFound,
				fmt.Sprintf("运行 %s 需要 Java 运行时（java.exe），当前系统未检测到 Java，请安装 JDK/JRE 或配置 JAVA_HOME。", filepath.Base(cleanPath)),
				cleanPath,
			)
		}
		fullArgs := append([]string{"-jar", cleanPath}, args...)
		cmd = exec.CommandContext(ctx, javaExe, fullArgs...)
	case ".bat", ".cmd":
		if runtime.GOOS == "windows" {
			// If this is Android build-tools apksigner.bat and sibling lib/apksigner.jar exists,
			// prefer invoking java -jar lib/apksigner.jar directly to avoid cmd.exe quoting issues
			// on paths containing spaces or Chinese characters.
			siblingJar := filepath.Join(filepath.Dir(cleanPath), "lib", strings.TrimSuffix(filepath.Base(cleanPath), filepath.Ext(cleanPath))+".jar")
			if st, err := os.Stat(siblingJar); err == nil && !st.IsDir() {
				javaExe := ResolveJavaExe()
				if javaExe == "" {
					return nil, apperr.New(
						apperr.CodeToolNotFound,
						fmt.Sprintf("运行 %s 需要 Java 运行时（java.exe），当前系统未检测到 Java，请安装 JDK/JRE 或配置 JAVA_HOME。", filepath.Base(cleanPath)),
						cleanPath,
					)
				}
				fullArgs := append([]string{"-jar", siblingJar}, args...)
				cmd = exec.CommandContext(ctx, javaExe, fullArgs...)
			} else {
				var bErr error
				cmd, bErr = buildBatchCmd(ctx, cleanPath, args)
				if bErr != nil {
					return nil, bErr
				}
				if javaExe := ResolveJavaExe(); javaExe != "" {
					cmd.Env = prependPathEnv(os.Environ(), filepath.Dir(javaExe))
				}
			}
		} else {
			cmd = exec.CommandContext(ctx, cleanPath, args...)
		}
	default:
		cmd = exec.CommandContext(ctx, cleanPath, args...)
	}
	hideWindowCmd(cmd)
	return cmd, nil
}

func prependPathEnv(env []string, dir string) []string {
	out := make([]string, 0, len(env)+1)
	found := false
	for _, kv := range env {
		if len(kv) >= 5 && strings.EqualFold(kv[:5], "PATH=") {
			out = append(out, "PATH="+dir+string(os.PathListSeparator)+kv[5:])
			found = true
		} else {
			out = append(out, kv)
		}
	}
	if !found {
		out = append(out, "PATH="+dir)
	}
	return out
}
