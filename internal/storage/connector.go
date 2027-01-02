package storage

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"time"

	"modernc.org/sqlite"
)

const (
	sqliteIOErrCode    = 10
	sqliteCantOpenCode = 14
	sqliteProtocolCode = 15

	/** connProbeInterval 为两次存活探测的最短间隔。卷断开又接回时文件标识可能完全相同，只有真正读一次才能发现句柄已经失效。 */
	connProbeInterval = 250 * time.Millisecond
)

/**
 * connTarget 为连接应当指向的数据库。libraryID 为空时不核对，仅用于首次打开与独立的短时连接。
 */
type connTarget struct {
	path      string
	libraryID string
}

/**
 * switchConnector 让 *sql.DB 与具体数据库文件解耦：连接池保持不变，新连接总是打开当前路径指向的文件。
 * 全部仓储因此可以一直持有同一个 *sql.DB，数据目录迁移时不必重建它们。
 */
type switchConnector struct {
	target atomic.Pointer[connTarget]
	/**
	 * opened 为 true 后只打开已经存在的文件。连接会因查询被取消而重建，
	 * 若此时外置磁盘恰好断开，SQLite 默认行为是原地新建空库，用户会看到历史全部消失。
	 */
	opened atomic.Bool
}

func newSwitchConnector(dbPath string) *switchConnector {
	c := &switchConnector{}
	c.target.Store(&connTarget{path: dbPath})
	return c
}

func (c *switchConnector) dbPath() string {
	return c.target.Load().path
}

func (c *switchConnector) dsn() string {
	path := c.dbPath()
	dsn := buildSQLiteDSN(path)
	// 只有 URI 形式才可能自带 mode 参数，普通路径中的同样字样是目录名的一部分。
	if c.opened.Load() && !isInMemorySQLitePath(path) && !(isSQLiteURI(path) && uriHasMode(path)) {
		dsn += "&mode=rw"
	}
	return dsn
}

/**
 * Connect 打开一条新连接，连接级 PRAGMA 全部由连接串携带，重建的连接与首次打开时行为一致。
 * 重建时先核对资料库标识，同一路径上换成了别的资料库就拒绝，不会把历史写进另一份库。
 */
func (c *switchConnector) Connect(ctx context.Context) (driver.Conn, error) {
	target := c.target.Load()
	onDisk := !isInMemorySQLitePath(target.path)
	file := cleanSQLitePath(target.path)
	if onDisk && c.opened.Load() {
		if _, err := os.Stat(file); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrDataDirUnavailable, err)
		}
	}
	base, err := sqlite.NewConnector(c.dsn())
	if err != nil {
		return nil, err
	}
	raw, err := base.Connect(ctx)
	if err != nil {
		if onDisk && c.opened.Load() && isConnectionLost(err) {
			err = fmt.Errorf("%w: %w", ErrDataDirUnavailable, err)
		}
		return nil, err
	}
	inner, ok := raw.(sqliteConn)
	if !ok {
		_ = raw.Close()
		return nil, errors.New("storage: sqlite driver misses required interfaces")
	}
	if !onDisk {
		// 内存库的连接就是数据本身，任何情况下都不能主动丢弃。
		return inner, nil
	}
	conn := &storeConn{sqliteConn: inner, path: file}
	if conn.opened, err = os.Stat(file); err != nil {
		_ = inner.Close()
		return nil, fmt.Errorf("%w: %w", ErrDataDirUnavailable, err)
	}
	if target.libraryID != "" {
		id, err := conn.queryText(ctx, `SELECT value FROM library_meta WHERE key = '`+libraryIDKey+`'`)
		if err == nil && id != target.libraryID {
			err = errors.New("a different library is now at this location")
		}
		if err != nil {
			_ = inner.Close()
			return nil, fmt.Errorf("%w: %w", ErrDataDirUnavailable, err)
		}
	}
	conn.probed = time.Now()
	return conn, nil
}

/**
 * Driver 返回包内注册的 sqlite 驱动，与 sql.Open 得到的实例相同。
 */
func (c *switchConnector) Driver() driver.Driver {
	base, err := sqlite.NewConnector(":memory:")
	if err != nil {
		return nil
	}
	return base.Driver()
}

/** sqliteConn 为 modernc.org/sqlite 连接实现的全部可选接口，包装时必须完整转发，否则会丢失取消与校验能力。 */
type sqliteConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

/**
 * storeConn 在每次复用前确认连接仍指向资料库当前的文件。
 *
 * 外置磁盘断开再接回后，旧句柄的每次读写都报磁盘错误，而驱动从不声明连接失效；
 * 数据库文件被移走时更隐蔽，写入会继续成功，内容却进了别处。两种情况都返回 ErrBadConn，由连接池重新打开。
 * 只在取出连接时这样做：此时还没有执行任何语句，连接池的自动重试不会造成重复写入。
 * database/sql 保证同一连接不会并发使用，因此这里的字段不需要加锁。
 */
type storeConn struct {
	sqliteConn
	path    string
	opened  os.FileInfo
	probed  time.Time
	suspect bool
}

/** Unwrap 返回被包装的连接，供驱动自带的工具函数识别。 */
func (c *storeConn) Unwrap() driver.Conn { return c.sqliteConn }

func (c *storeConn) ResetSession(ctx context.Context) error {
	if err := c.sqliteConn.ResetSession(ctx); err != nil {
		return err
	}
	if info, err := os.Stat(c.path); err != nil || !os.SameFile(info, c.opened) {
		return driver.ErrBadConn
	}
	if !c.suspect && time.Since(c.probed) < connProbeInterval {
		return nil
	}
	if _, err := c.queryText(ctx, `SELECT COUNT(*) FROM sqlite_master`); err != nil {
		if isConnectionLost(err) {
			return driver.ErrBadConn
		}
		// 锁等待或取消与连接好坏无关，交给随后的语句自行报告。
		return nil
	}
	c.probed, c.suspect = time.Now(), false
	return nil
}

func (c *storeConn) note(err error) error {
	if err != nil && isConnectionLost(err) {
		c.suspect = true
		if _, statErr := os.Stat(c.path); statErr != nil {
			return fmt.Errorf("%w: %w", ErrDataDirUnavailable, err)
		}
	}
	return err
}

func (c *storeConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.sqliteConn.BeginTx(ctx, opts)
	return tx, c.note(err)
}

func (c *storeConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	stmt, err := c.sqliteConn.PrepareContext(ctx, query)
	return stmt, c.note(err)
}

func (c *storeConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	res, err := c.sqliteConn.ExecContext(ctx, query, args)
	return res, c.note(err)
}

func (c *storeConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := c.sqliteConn.QueryContext(ctx, query, args)
	return rows, c.note(err)
}

/**
 * queryText 直接在连接上执行返回单个值的查询，没有结果时返回空字符串。
 */
func (c *storeConn) queryText(ctx context.Context, query string) (string, error) {
	rows, err := c.sqliteConn.QueryContext(ctx, query, nil)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	values := make([]driver.Value, len(rows.Columns()))
	if err := rows.Next(values); err != nil {
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		return "", err
	}
	return fmt.Sprint(values[0]), nil
}

/**
 * isConnectionLost 判断错误是否意味着底层文件已经无法访问。
 */
func isConnectionLost(err error) bool {
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	switch sqliteErr.Code() & 0xff {
	case sqliteIOErrCode, sqliteCantOpenCode, sqliteProtocolCode:
		return true
	}
	return false
}
