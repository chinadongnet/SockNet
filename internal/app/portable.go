package app

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/chinadong/socknet/internal/config"
)

// ImportResult carries a parsed config back to the frontend. The imported
// config is NOT persisted here: it is loaded into the editor so the user can
// review it (e.g. fill in credentials) and then Save. Cancelled = the user
// dismissed the open dialog (Imported false, no Error).
type ImportResult struct {
	Imported bool          `json:"imported"`
	Path     string        `json:"path,omitempty"`
	Config   config.Config `json:"config"`
	Error    string        `json:"error,omitempty"`
}

// ExportConfig writes the current configuration to a file chosen by the user.
// The exported JSON holds real (decrypted) credentials so it is a portable
// backup — regardless of whether credential encryption is enabled — so the file
// is sensitive and should be kept safe.
func (a *App) ExportConfig() ExportResult {
	// Load resolves any credential-vault placeholders back to plaintext.
	cfg, err := a.store.Load()
	if err != nil {
		return ExportResult{Error: err.Error()}
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return ExportResult{Error: err.Error()}
	}

	path, err := wailsruntime.SaveFileDialog(a.ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出配置",
		DefaultFilename: fmt.Sprintf("socknet-config-%s.json", time.Now().Format("20060102")),
		Filters:         []wailsruntime.FileFilter{{DisplayName: "SockNet 配置 (*.json)", Pattern: "*.json"}},
	})
	if err != nil {
		return ExportResult{Error: err.Error()}
	}
	if path == "" {
		return ExportResult{} // user cancelled
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return ExportResult{Error: fmt.Errorf("写入 %s：%w", path, err).Error()}
	}
	return ExportResult{Exported: true, Path: path}
}

// ImportConfig reads a configuration file chosen by the user, parses and
// lightly normalizes it, and returns it for the editor to load. It deliberately
// does not save: the user reviews the imported lines (and enters any missing
// credentials) before persisting via SaveConfig, which performs full validation.
func (a *App) ImportConfig() ImportResult {
	path, err := wailsruntime.OpenFileDialog(a.ctx, wailsruntime.OpenDialogOptions{
		Title:   "导入配置",
		Filters: []wailsruntime.FileFilter{{DisplayName: "SockNet 配置 (*.json)", Pattern: "*.json"}},
	})
	if err != nil {
		return ImportResult{Error: err.Error()}
	}
	if path == "" {
		return ImportResult{} // user cancelled
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ImportResult{Error: fmt.Errorf("读取 %s：%w", path, err).Error()}
	}
	var cfg config.Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return ImportResult{Error: "无法解析配置文件（不是有效的 SockNet 配置 JSON）：" + err.Error()}
	}
	if len(cfg.Instances) == 0 {
		return ImportResult{Error: "配置文件中没有任何线路"}
	}
	// Normalize so the imported config is internally consistent before editing.
	cfg.Version = config.CurrentVersion
	if cfg.LogLevel == "" {
		cfg.LogLevel = config.DefaultLogLevel
	}
	return ImportResult{Imported: true, Path: path, Config: cfg}
}
