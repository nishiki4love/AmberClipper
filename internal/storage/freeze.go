package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nishiki4love/AmberClipper/internal/domain"
)

/** ErrStoreNotFrozen 表示冻结已经结束，不能再通过该对象切换或访问资料库。 */
var ErrStoreNotFrozen = errors.New("storage: store is no longer frozen")

/** gatePollInterval 为等待写入闸门时的检查间隔。 */
const gatePollInterval = 2 * time.Millisecond

/**
 * storageGate 协调媒体文件的写入、删除与资料库冻结。普通操作并行持有读锁，冻结独占写锁。
 *
 * 加锁顺序固定为：闸门、residueJanitor.mu、数据库连接。已经开启事务的代码不得再获取闸门。
 * 冻结方用轮询而不是排队等待写锁：排队中的写锁会阻塞新的读锁，而残留清理会嵌套获取读锁。
 */
type storageGate struct {
	mu sync.RWMutex
}

func (g *storageGate) enter() func() {
	g.mu.RLock()
	return g.mu.RUnlock
}

func (g *storageGate) freeze(ctx context.Context) error {
	if g.mu.TryLock() {
		return nil
	}
	ticker := time.NewTicker(gatePollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if g.mu.TryLock() {
				return nil
			}
		}
	}
}

/**
 * FrozenStore 表示一次进行中的资料库冻结。期间数据库与媒体目录内容保持不变，可以安全复制。
 * 必须以 SwitchTo 或 Release 之一结束；SwitchTo 返回错误时见其说明。
 */
type FrozenStore struct {
	store *Store

	mu   sync.Mutex
	conn *sql.Conn
}

/**
 * Freeze 阻止全部数据库访问与媒体写入，并把 WAL 完整写回主库文件，供数据目录迁移复制。
 * 冻结期间的数据库访问在连接池中等待，直到解冻或各自的 ctx 到期；媒体写入同样等待。
 * 冻结期间不要在同一 goroutine 里调用其他仓储方法，它们会一直等待本次冻结结束。
 * @param ctx 只控制等待进行中的操作结束的时长，冻结成功后不再影响冻结本身。
 */
func (s *Store) Freeze(ctx context.Context) (*FrozenStore, error) {
	if isInMemorySQLitePath(s.DBPath()) || s.media == nil {
		return nil, fmt.Errorf("%w: only file-backed stores can be frozen", domain.ErrInvalidArgument)
	}
	gate := s.media.gate
	if err := gate.freeze(ctx); err != nil {
		return nil, fmt.Errorf("storage: wait for media writes: %w", err)
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		gate.mu.Unlock()
		return nil, fmt.Errorf("storage: wait for database writes: %w", err)
	}
	if err := truncateWAL(ctx, conn); err != nil {
		_ = conn.Close()
		gate.mu.Unlock()
		return nil, err
	}
	return &FrozenStore{store: s, conn: conn}, nil
}

/**
 * BaseDir 返回冻结中的资料库根目录。
 */
func (f *FrozenStore) BaseDir() string { return f.store.BaseDir() }

/**
 * DBPath 返回冻结中的数据库文件路径。WAL 已经清空，复制该文件即得到完整内容。
 */
func (f *FrozenStore) DBPath() string { return f.store.DBPath() }

/**
 * MediaDir 返回冻结中的媒体根目录。
 */
func (f *FrozenStore) MediaDir() string { return filepath.Join(f.store.media.BaseDir(), "media") }

/**
 * Conn 返回占用中的唯一连接，可用于 PRAGMA integrity_check 或 VACUUM INTO。调用方不得关闭它，也不要借此写入业务数据。
 */
func (f *FrozenStore) Conn() (*sql.Conn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conn == nil {
		return nil, ErrStoreNotFrozen
	}
	return f.conn, nil
}

/**
 * Release 原样解冻，继续使用原目录。可重复调用，SwitchTo 成功后调用也没有影响，适合放在 defer 中。
 */
func (f *FrozenStore) Release() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conn == nil {
		return nil
	}
	err := f.conn.Close()
	f.conn = nil
	f.store.media.gate.mu.Unlock()
	return err
}

/**
 * SwitchTo 关闭旧数据库文件的连接，让全部既有仓储改用 newDir，随后解冻。
 * newDir 必须已经包含结构版本一致的数据库；媒体路径应事先用 RebaseMediaPaths 改写。
 * 成功返回后 BaseDir 与 DBPath 即为新值，旧目录不会被修改或删除。
 * 返回错误时资料库始终停留在原目录；校验阶段失败仍保持冻结，由调用方重试或 Release。
 */
func (f *FrozenStore) SwitchTo(ctx context.Context, newDir string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conn == nil {
		return ErrStoreNotFrozen
	}
	s := f.store
	target, err := filepath.Abs(strings.TrimSpace(newDir))
	if err != nil || strings.TrimSpace(newDir) == "" {
		return fmt.Errorf("%w: invalid target directory", domain.ErrInvalidArgument)
	}
	if target == s.media.BaseDir() {
		return fmt.Errorf("%w: target directory is already in use", domain.ErrInvalidArgument)
	}
	dbPath := filepath.Join(target, DefaultDatabaseFileName)
	if err := verifySwitchTarget(ctx, dbPath); err != nil {
		return err
	}
	libraryID, err := f.adoptTarget(ctx, dbPath, target)
	if err != nil {
		return err
	}
	dirs := newMediaDirs(target)
	if err := dirs.ensure(); err != nil {
		return err
	}

	var closeErr error
	// 直接关闭底层连接，确认旧文件真正释放后才改变路径；返回 ErrBadConn 让连接池丢弃它。
	// 连接数上限为 1，丢弃完成之前不会有新连接打开，因此不存在新旧文件同时在用的时刻。
	_ = f.conn.Raw(func(driverConn any) error {
		closer, ok := driverConn.(io.Closer)
		if !ok {
			closeErr = errors.New("storage: sqlite connection cannot be closed")
			return driver.ErrBadConn
		}
		if closeErr = closer.Close(); closeErr == nil {
			s.connector.target.Store(&connTarget{path: dbPath, libraryID: libraryID})
			s.media.switchDirs(dirs)
		}
		return driver.ErrBadConn
	})
	f.conn = nil
	s.media.gate.mu.Unlock()
	if closeErr != nil {
		return fmt.Errorf("storage: close previous database: %w", closeErr)
	}
	return nil
}

/**
 * adoptTarget 返回目标库的标识。目标仍带着当前库的标识，说明复制之后还没有登记旧目录，在这里补登。
 * 冻结期间 WAL 为空且没有写入，当前数据库文件的摘要就是旧目录此后应保持的样子。
 */
func (f *FrozenStore) adoptTarget(ctx context.Context, dbPath, target string) (string, error) {
	var id string
	read := func(db *sql.DB) (err error) {
		id, err = ensureLibrary(ctx, db, false)
		return err
	}
	if err := withExistingDatabase(dbPath, read); err != nil {
		return "", err
	}
	if id != f.store.connector.target.Load().libraryID {
		return id, nil
	}
	digest, err := fileDigest(f.DBPath())
	if err != nil {
		return "", fmt.Errorf("storage: hash previous database: %w", err)
	}
	if err := RegisterRetired(ctx, dbPath, Retirement{SourceDir: f.BaseDir(), TargetDir: target, Digest: digest}); err != nil {
		return "", err
	}
	if err := withExistingDatabase(dbPath, read); err != nil {
		return "", err
	}
	return id, nil
}

/**
 * verifySwitchTarget 以独立连接确认目标数据库存在、可写且结构版本与当前程序一致。
 */
func verifySwitchTarget(ctx context.Context, dbPath string) error {
	if err := checkDatabaseFile(dbPath); err != nil {
		return fmt.Errorf("%w: %w", ErrDataDirUnavailable, err)
	}
	return withExistingDatabase(dbPath, func(db *sql.DB) error {
		var version int
		if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&version); err != nil {
			return fmt.Errorf("storage: inspect target database: %w", err)
		}
		if want := allMigrations[len(allMigrations)-1].version; version != want {
			return fmt.Errorf("%w: target database schema is v%d, expected v%d", domain.ErrInvalidArgument, version, want)
		}
		return nil
	})
}

/**
 * withExistingDatabase 以读写方式打开已经存在的数据库文件执行 fn，文件不存在时报错而不新建。
 */
func withExistingDatabase(dbPath string, fn func(db *sql.DB) error) error {
	connector := newSwitchConnector(dbPath)
	connector.opened.Store(true)
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	return errors.Join(fn(db), db.Close())
}

/**
 * RebaseMediaPaths 把 dbPath 指向的数据库副本中位于 oldBase 之下的媒体路径改写到 newBase，返回改写的行数。
 * 用于数据目录迁移：在复制出的新库上、SwitchTo 之前调用，绝不能用于正在使用的库。
 * 媒体路径属于本机信息，改写不会产生同步流量。完成后 WAL 已写回，新库是单个完整文件。
 */
func RebaseMediaPaths(ctx context.Context, dbPath, oldBase, newBase string) (int64, error) {
	if !filepath.IsAbs(oldBase) || !filepath.IsAbs(newBase) {
		return 0, fmt.Errorf("%w: media base directories must be absolute", domain.ErrInvalidArgument)
	}
	sep := string(os.PathSeparator)
	from := strings.TrimSuffix(filepath.Clean(oldBase), sep) + sep
	to := strings.TrimSuffix(filepath.Clean(newBase), sep) + sep

	var total int64
	err := withExistingDatabase(dbPath, func(db *sql.DB) error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("storage: begin rebase media tx: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		for _, col := range mediaPathColumns {
			res, err := tx.ExecContext(ctx, fmt.Sprintf(
				`UPDATE OR REPLACE %[1]s SET %[2]s = ? || substr(%[2]s, length(?) + 1) WHERE substr(%[2]s, 1, length(?)) = ?%[3]s`,
				col.table, col.column, col.where,
			), to, from, from, from)
			if err != nil {
				return fmt.Errorf("storage: rebase %s.%s: %w", col.table, col.column, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			total += n
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("storage: commit rebase media tx: %w", err)
		}
		return truncateWAL(ctx, db)
	})
	return total, err
}

/**
 * mediaPathColumns 列出全部保存媒体绝对路径的列。新增此类列时必须同步登记，否则迁移目录后图片会失去引用。
 */
var mediaPathColumns = []struct{ table, column, where string }{
	{"clip_items", "media_original_path", ""},
	{"clip_items", "media_thumb_path", ""},
	{"paste_queue_items", "media_path", ""},
	{"sync_conflicts", "media_original_path", ""},
	{"sync_conflicts", "media_thumb_path", ""},
	{"maintenance_journal", "key", " AND kind = '" + journalKindMedia + "'"},
}
