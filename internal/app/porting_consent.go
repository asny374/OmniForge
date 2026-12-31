package app

import (
	"crypto/sha256"
	"fmt"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"omniforge/internal/core/apperr"
	"omniforge/internal/core/porting"
)

// Approvals exist only for the lifetime of one submission. Never deserialize
// trust from a shared recipe, a board file, or a frontend-supplied flag.
type scriptApprovals map[string][sha256.Size]byte

func scriptDetails(b *porting.Board, c *porting.Card, projects string) (string, string, [sha256.Size]byte) {
	cmd := strings.TrimSpace(cfgStr(c.Config, "command"))
	dir := firstNonEmptyStr(derivePortingCardWriteLockTarget(b, c, projects), projects)
	return cmd, dir, sha256.Sum256([]byte(fmt.Sprintf("%q %q %q %q %q", b.ID, b.Author, c.ID, dir, cmd)))
}

func confirmPlan(b *porting.Board, plan []porting.Card, projects string, ask func(string) (bool, error)) (scriptApprovals, error) {
	approved := scriptApprovals{}
	for _, c := range plan {
		if c.Type != porting.CardModifyScript {
			continue
		}
		cmd, dir, digest := scriptDetails(b, &c, projects)
		if cmd == "" {
			return nil, apperr.New(apperr.CodeInvalidPath, "自定义命令不能为空。", c.ID)
		}
		if _, exists := approved[c.ID]; exists {
			return nil, apperr.New(apperr.CodeBlocked, "脚本卡片 ID 重复，请先检查配方。", c.ID)
		}
		// Only display a bounded preview; the full command is in the card editor.
		preview := []rune(cmd)
		if len(preview) > 480 {
			preview = append(preview[:480], []rune("…（已截断，请先在卡片内核对全文）")...)
		}
		message := fmt.Sprintf("此脚本将以当前用户权限运行 PowerShell，可修改文件、访问网络及读取环境变量。来源未经验证，仅在确认代码可信后继续。\n\n看板 %q，作者 %q\n卡片 %q，工作目录 %q\n指纹 %x\n命令预览 %q\n\n仅允许本次运行？选择“否”将取消整次执行。", b.Name, firstNonEmptyStr(b.Author, "未知"), c.Title, dir, digest[:8], string(preview))
		ok, err := ask(message)
		if err != nil || !ok {
			return nil, apperr.New(apperr.CodeBlocked, "未确认配方脚本，已取消本次运行。", c.ID)
		}
		approved[c.ID] = digest
	}
	return approved, nil
}

func (a scriptApprovals) check(b *porting.Board, c *porting.Card, projects string) error {
	if c.Type != porting.CardModifyScript {
		return nil
	}
	_, _, actual := scriptDetails(b, c, projects)
	if expected, ok := a[c.ID]; !ok || expected != actual {
		return apperr.New(apperr.CodeBlocked, "脚本或运行目录已变化，请重新核对并确认。", c.ID)
	}
	return nil
}

func (s *Service) askScriptConsent(message string) (bool, error) {
	ctx := s.wailsCtx()
	if ctx == nil {
		return false, nil
	}
	answer, err := wailsruntime.MessageDialog(ctx, wailsruntime.MessageDialogOptions{
		Type: wailsruntime.QuestionDialog, Title: "确认运行自定义脚本", Message: message,
		DefaultButton: "No", CancelButton: "No", Buttons: []string{"Yes", "No"},
	})
	return answer == "Yes", err
}
