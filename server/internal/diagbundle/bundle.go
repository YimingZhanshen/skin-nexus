// Package diagbundle assembles the downloadable diagnostics archive: a zip
// with the status summary, panel settings (secrets masked), environment
// variable names, plugin and job overviews, and the redacted log tail.
//
// The bundle is meant to leave the server — pasted into an issue or a chat —
// so every text section goes through redact.Scrubber before it is written.
// The caller collects the data; this package only shapes, redacts and zips.
package diagbundle

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"skin-nexus/server/internal/redact"
)

// TailLimit is the most log text included in logs/tail.log.
const TailLimit = 2 << 20

// Bundle is one diagnostics archive. Summary, Settings, Plugins and Jobs are
// JSON-marshaled as-is; nil values become empty placeholders so the archive
// always carries the same seven files.
type Bundle struct {
	GeneratedAt time.Time
	DataDir     string
	Summary     any
	Settings    any
	Env         []string
	Plugins     any
	Jobs        any
	LogTail     []byte
}

// files lists the archive entries in the order they are written.
var files = []string{
	"summary.json", "settings.json", "env.json", "plugins.json", "jobs.json", "logs/tail.log", "README.txt",
}

// FileList returns the entries every archive contains.
func FileList() []string { return append([]string(nil), files...) }

const readme = `SkinNexus 诊断包

包含文件：
- summary.json   版本/构建信息、运行环境、站点路径、数据库引擎与版本、迁移水位与待执行迁移、
                 部署自检各项结果、指标快照
- settings.json  面板设置当前值（密钥类只标记是否已设置 set，不包含值）
- env.json       已设置的环境变量名称列表（SKIN_* 与 ADMIN_TOKEN，不含值）
- plugins.json   插件清单：名称、版本、启用状态、加载状态、最近错误文本
- jobs.json      插件任务队列按状态计数与最近 20 条死信任务
- logs/tail.log  日志文件尾部（最多 2 MB，最新内容在前按时间顺序排列）

脱敏规则（写入前自动应用）：
- 数据目录路径 → <data>
- 邮箱地址 → <emailN>，公网 IPv4/IPv6 → <ipN>（同一值同一编号；环回与私网地址保留）
- URL 里的 user:pass、query 参数 token/code/secret、Bearer 令牌与 JWT → [redacted]

提醒：自动脱敏仅覆盖常见敏感格式，环境变量名称、插件错误文本与日志内容仍可能包含部署信息。
把诊断包发到论坛、工单或群聊之前，请先自行打开各文件检查一遍。
`

// WriteZip writes the archive to w. Names are fixed by this package — nothing
// from the request or the filesystem becomes a zip entry name.
func (b Bundle) WriteZip(w io.Writer) error {
	zw := zip.NewWriter(w)
	sc := redact.NewScrubber(b.DataDir)
	now := b.GeneratedAt
	if now.IsZero() {
		now = time.Now()
	}
	now = now.UTC()
	add := func(name string, data []byte) error {
		fw, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: now})
		if err != nil {
			return err
		}
		_, err = fw.Write(data)
		return err
	}
	addJSON := func(name string, v any) error {
		raw, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return fmt.Errorf("diagbundle: marshal %s: %w", name, err)
		}
		// Scrub the marshaled text: placeholders such as <email1> are valid
		// JSON string content, and this catches values nested in any field.
		return add(name, []byte(sc.Scrub(string(raw))+"\n"))
	}
	summary := b.Summary
	if summary == nil {
		summary = map[string]any{}
	}
	if err := addJSON("summary.json", summary); err != nil {
		return err
	}
	settings := b.Settings
	if settings == nil {
		settings = []any{}
	}
	if err := addJSON("settings.json", settings); err != nil {
		return err
	}
	env := b.Env
	if env == nil {
		env = []string{}
	}
	if err := addJSON("env.json", map[string]any{"set": env}); err != nil {
		return err
	}
	plugins := b.Plugins
	if plugins == nil {
		plugins = []any{}
	}
	if err := addJSON("plugins.json", plugins); err != nil {
		return err
	}
	jobs := b.Jobs
	if jobs == nil {
		jobs = map[string]any{"counts": map[string]int{}, "dead_letters": []any{}}
	}
	if err := addJSON("jobs.json", jobs); err != nil {
		return err
	}
	if err := add("logs/tail.log", []byte(sc.Scrub(string(b.LogTail)))); err != nil {
		return err
	}
	if err := add("README.txt", []byte(readme)); err != nil {
		return err
	}
	return zw.Close()
}
