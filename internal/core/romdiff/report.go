package romdiff

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"strings"
)

// WriteReports streams one change at a time so a large directory diff never
// needs a second in-memory copy of the complete serialized report.
func (r Report) WriteReports(ctx context.Context, jsonOut, markdownOut io.Writer) error {
	j, m := bufio.NewWriter(jsonOut), bufio.NewWriter(markdownOut)
	enc := json.NewEncoder(j)
	j.WriteString(`{"summary":`)
	if err := enc.Encode(r.Summary); err != nil {
		return err
	}
	j.WriteString(`,"entries":[`)
	fmt.Fprintln(m, "# OmniForge 双包对比")
	fmt.Fprintf(m, "\n- 基准　%s %s\n- 对照　%s %s\n", cell(r.Left), r.LeftSHA, cell(r.Right), r.RightSHA)
	fmt.Fprintf(m, "\n从基准到对照，新增 %d，删除 %d，修改 %d，相同 %d。\n", r.Added, r.Removed, r.Modified, r.Same)
	if r.Mode == "archive" {
		fmt.Fprintf(m, "\n分区条目 %d 个，变化 %d 个。按包内相对路径对齐，开头为 / 的路径位于线刷包根目录外。分区计入上方总数。SHA-256 按归档成员原始字节计算，Sparse 另列展开大小。AVB 来自预览元数据。\n", r.Partitions, r.ChangedPartitions)
	} else {
		fmt.Fprintln(m, "\n按相对路径和文件内容对比。原生链接按目标路径对比，Cygwin 链接文件按原始字节对比。")
	}
	fmt.Fprintln(m, "\n| 路径 | 结果 | 基准 | 对照 |\n| --- | --- | --- | --- |")
	labels := map[string]string{"added": "新增", "removed": "删除", "modified": "修改", "same": "相同"}
	for i, row := range r.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if i > 0 {
			j.WriteByte(',')
		}
		if err := enc.Encode(row); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(m, "| %s | %s | %s | %s |\n", cell(row.Path), labels[row.Status], describe(row.Before), describe(row.After)); err != nil {
			return err
		}
	}
	j.WriteString("]}\n")
	if err := j.Flush(); err != nil {
		return err
	}
	return m.Flush()
}

var escapeCell = strings.NewReplacer("|", "&#124;", "\n", "&#10;", "\r", "&#13;", "`", "&#96;")

func cell(s string) string {
	safe := escapeCell.Replace(html.EscapeString(s))
	return "<code>" + safe + "</code>"
}

func describe(e *Entry) string {
	if e == nil {
		return "—"
	}
	if e.Kind != "file" {
		return e.Kind + " → " + cell(e.Target)
	}
	text := fmt.Sprintf("%d 字节 · %s", e.Bytes, e.SHA256)
	if e.Format != "" {
		text = e.Format + " " + e.Filesystem + " · " + text
		if e.Format == "Sparse" {
			text += fmt.Sprintf(" · 展开 %d 字节", e.LogicalBytes)
		}
		if e.AVB != "" {
			text += " · " + cell(e.AVB)
		}
	}
	return text
}
