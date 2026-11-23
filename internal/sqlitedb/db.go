// Package sqlitedb provides the SQLite analytics connection and transactional batches.
package sqlitedb

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

type Conn struct{ DB *sql.DB }

// FileURL encodes an absolute filesystem path as a SQLite file URI, including
// the leading slash required before a Windows drive letter.
func FileURL(absolutePath string) url.URL {
	path := filepath.ToSlash(absolutePath)
	if len(path) >= 3 && path[1] == ':' && path[2] == '/' {
		path = "/" + path
	}
	return url.URL{Scheme: "file", Path: path}
}

func Open(path string) (*Conn, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := FileURL(abs)
	p := url.Values{"_txlock": {"immediate"}}
	for _, pragma := range []string{"journal_mode(WAL)", "busy_timeout(5000)", "synchronous(NORMAL)", "foreign_keys(ON)", "temp_store(MEMORY)", "cache_size(-20000)"} {
		p.Add("_pragma", pragma)
	}
	u.RawQuery = p.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	if err = db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return &Conn{DB: db}, nil
}

func (c *Conn) Close() error                   { return c.DB.Close() }
func (c *Conn) Ping(ctx context.Context) error { return c.DB.PingContext(ctx) }

// Analytics timestamps use integer milliseconds, independent of local timezone.
func args(values []any) []any {
	result := make([]any, len(values))
	for i, v := range values {
		switch x := v.(type) {
		case time.Time:
			result[i] = x.UnixMilli()
		case []string:
			data, _ := json.Marshal(x)
			result[i] = string(data)
		case fmt.Stringer:
			result[i] = x.String()
		default:
			result[i] = v
		}
	}
	return result
}

type Rows struct{ *sql.Rows }
type Row struct{ row *sql.Row }
type scanner interface{ Scan(...any) error }
type timeValue struct{ target *time.Time }

func (v timeValue) Scan(raw any) error {
	switch x := raw.(type) {
	case int64:
		*v.target = time.UnixMilli(x).UTC()
		return nil
	case time.Time:
		*v.target = x
		return nil
	case string:
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999 -0700 MST", "2006-01-02 15:04:05.999999999", "2006-01-02"} {
			if t, err := time.Parse(layout, x); err == nil {
				*v.target = t
				return nil
			}
		}
	}
	return fmt.Errorf("invalid analytics timestamp %v", raw)
}

type stringsValue struct{ target *[]string }

func (v stringsValue) Scan(raw any) error {
	if raw == nil {
		*v.target = nil
		return nil
	}
	switch x := raw.(type) {
	case string:
		return json.Unmarshal([]byte(x), v.target)
	case []byte:
		return json.Unmarshal(x, v.target)
	}
	return fmt.Errorf("invalid JSON array")
}
func scan(row scanner, dest ...any) error {
	for i, d := range dest {
		switch x := d.(type) {
		case *time.Time:
			dest[i] = timeValue{x}
		case *[]string:
			dest[i] = stringsValue{x}
		}
	}
	return row.Scan(dest...)
}
func (r *Rows) Scan(dest ...any) error { return scan(r.Rows, dest...) }
func (r *Row) Scan(dest ...any) error  { return scan(r.row, dest...) }
func (c *Conn) Query(ctx context.Context, query string, values ...any) (*Rows, error) {
	r, err := c.DB.QueryContext(ctx, query, args(values)...)
	if err != nil {
		return nil, err
	}
	return &Rows{r}, nil
}
func (c *Conn) QueryRow(ctx context.Context, query string, values ...any) *Row {
	return &Row{c.DB.QueryRowContext(ctx, query, args(values)...)}
}
func (c *Conn) Exec(ctx context.Context, query string, values ...any) error {
	_, err := c.DB.ExecContext(ctx, query, args(values)...)
	return err
}

type Batch struct {
	ctx   context.Context
	tx    *sql.Tx
	query string
	stmt  *sql.Stmt
}

func (c *Conn) PrepareBatch(ctx context.Context, query string) (*Batch, error) {
	tx, err := c.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &Batch{ctx: ctx, tx: tx, query: query}, nil
}
func (b *Batch) Append(values ...any) error {
	if b.stmt == nil {
		query := b.query + " (" + strings.TrimSuffix(strings.Repeat("?,", len(values)), ",") + ")"
		stmt, err := b.tx.PrepareContext(b.ctx, query)
		if err != nil {
			b.tx.Rollback()
			return err
		}
		b.stmt = stmt
	}
	_, err := b.stmt.ExecContext(b.ctx, args(values)...)
	return err
}
func (b *Batch) Send() error {
	if b.stmt != nil {
		defer b.stmt.Close()
	}
	return b.tx.Commit()
}
func (b *Batch) Abort() error {
	if b.stmt != nil {
		defer b.stmt.Close()
	}
	return b.tx.Rollback()
}
