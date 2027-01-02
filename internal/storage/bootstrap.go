package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	/** BootstrapFileName 为记录自定义数据目录的引导文件名，固定位于默认数据目录。 */
	BootstrapFileName = "storage_bootstrap.json"
	/** bootstrapVersion 为引导文件格式版本。 */
	bootstrapVersion = 1
	/** sqliteHeader 为 SQLite 数据库文件的固定文件头。 */
	sqliteHeader = "SQLite format 3\x00"
)

var (
	/**
	 * ErrDataDirUnavailable 表示配置的数据目录当前无法使用，例如外置磁盘没有连接或数据库文件缺失。
	 * 收到该错误时不得新建资料库，否则用户会误以为历史已经丢失，随后的写入还会造成两份分叉的数据。
	 */
	ErrDataDirUnavailable = errors.New("storage: configured data directory is unavailable")
	/** ErrBootstrapCorrupt 表示引导文件存在但无法解析，此时无从得知真实的数据目录。 */
	ErrBootstrapCorrupt = errors.New("storage: storage bootstrap file is corrupt")
)

/**
 * bootstrapFile 为引导文件的内容。
 */
type bootstrapFile struct {
	Version int    `json:"version"`
	DataDir string `json:"data_dir"`
	/** History 为历次提交的迁移，由旧到新。迁移残留清理据此区分「从未提交」与「提交之后又迁往别处」。 */
	History []bootstrapCommit `json:"history,omitempty"`
}

/**
 * bootstrapCommit 为一次已经提交的迁移。
 */
type bootstrapCommit struct {
	MigrationID string `json:"migration_id"`
	DataDir     string `json:"data_dir"`
}

/** maxBootstrapHistory 为保留的提交记录数。残留登记通常在下次启动时就会处理，远用不到这么多。 */
const maxBootstrapHistory = 200

/**
 * ResolveDataDir 读取 bootstrapDir 下的引导文件并返回实际的数据目录。没有引导文件时就是 bootstrapDir 本身。
 * 本函数只读，不创建任何目录或文件。
 * @returns 目录或数据库不可用时返回 ErrDataDirUnavailable，引导文件损坏时返回 ErrBootstrapCorrupt。
 *          目录不可用时仍一并返回配置的路径，供界面提示用户。
 */
func ResolveDataDir(bootstrapDir string) (string, error) {
	base, err := absoluteDir(bootstrapDir)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(base, BootstrapFileName))
	if errors.Is(err, os.ErrNotExist) {
		return base, nil
	}
	if err != nil {
		return "", fmt.Errorf("storage: read bootstrap file: %w", err)
	}
	var cfg bootstrapFile
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return "", fmt.Errorf("%w: %w", ErrBootstrapCorrupt, err)
	}
	if cfg.Version != bootstrapVersion || !filepath.IsAbs(cfg.DataDir) {
		return "", fmt.Errorf("%w: version %d, data_dir %q", ErrBootstrapCorrupt, cfg.Version, cfg.DataDir)
	}
	dir := filepath.Clean(cfg.DataDir)
	if err := checkDatabaseFile(filepath.Join(dir, DefaultDatabaseFileName)); err != nil {
		return dir, fmt.Errorf("%w: %w", ErrDataDirUnavailable, err)
	}
	return dir, nil
}

/**
 * WriteBootstrap 原子地把 dataDir 记录为数据目录。写入任何一步失败或断电，旧的引导文件都保持完整。
 * 只接受已经包含资料库的目录，避免写入后下次启动无法打开。
 */
func WriteBootstrap(bootstrapDir, dataDir string) error {
	return CommitBootstrap(bootstrapDir, dataDir, "")
}

/**
 * CommitBootstrap 与 WriteBootstrap 相同，并在同一次原子写入中记下本次迁移已经提交。
 * @param migrationID 本次迁移的唯一标识，为空时不记录。
 */
func CommitBootstrap(bootstrapDir, dataDir, migrationID string) error {
	base, err := absoluteDir(bootstrapDir)
	if err != nil {
		return err
	}
	target, err := absoluteDir(dataDir)
	if err != nil {
		return err
	}
	if err := checkDatabaseFile(filepath.Join(target, DefaultDatabaseFileName)); err != nil {
		return fmt.Errorf("%w: %w", ErrDataDirUnavailable, err)
	}
	history, err := bootstrapHistory(base)
	if err != nil {
		return err
	}
	if migrationID != "" {
		history = append(history, bootstrapCommit{MigrationID: migrationID, DataDir: target})
		history = history[max(0, len(history)-maxBootstrapHistory):]
	}
	raw, err := json.MarshalIndent(bootstrapFile{Version: bootstrapVersion, DataDir: target, History: history}, "", "  ")
	if err != nil {
		return fmt.Errorf("storage: encode bootstrap file: %w", err)
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return fmt.Errorf("storage: create bootstrap directory: %w", err)
	}
	if err := writeFileDurably(filepath.Join(base, BootstrapFileName), append(raw, '\n')); err != nil {
		return fmt.Errorf("storage: write bootstrap file: %w", err)
	}
	return nil
}

/**
 * MigrationCommitted 判断标识为 migrationID 的迁移是否曾经提交，之后是否又迁往别处不影响结果。
 */
func MigrationCommitted(bootstrapDir, migrationID string) (bool, error) {
	history, err := bootstrapHistory(bootstrapDir)
	if err != nil {
		return false, err
	}
	for _, c := range history {
		if migrationID != "" && c.MigrationID == migrationID {
			return true, nil
		}
	}
	return false, nil
}

/**
 * bootstrapHistory 读取引导文件中的提交记录。文件不存在或内容损坏时为空，损坏的文件会在写入时整体替换。
 */
func bootstrapHistory(dir string) ([]bootstrapCommit, error) {
	raw, err := os.ReadFile(filepath.Join(dir, BootstrapFileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read bootstrap file: %w", err)
	}
	var cfg bootstrapFile
	if json.Unmarshal(raw, &cfg) != nil {
		return nil, nil
	}
	return cfg.History, nil
}

func absoluteDir(dir string) (string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return "", errors.New("storage: directory is empty")
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("storage: resolve directory: %w", err)
	}
	return abs, nil
}

/**
 * checkDatabaseFile 确认路径是一个 SQLite 数据库文件。只读文件头，不通过 SQLite 打开，因此不会创建文件。
 */
func checkDatabaseFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	header := make([]byte, len(sqliteHeader))
	if _, err := io.ReadFull(f, header); err != nil || string(header) != sqliteHeader {
		return fmt.Errorf("%s is not a sqlite database", path)
	}
	return nil
}

/**
 * writeFileDurably 经同目录临时文件写入、同步并重命名，最后同步目录项，返回 nil 时内容已经落盘。
 */
func writeFileDurably(target string, data []byte) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, mediaTempPrefix+"*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return err
	}
	return syncPath(dir)
}
