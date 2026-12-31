package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"skin-nexus/server/internal/dbx"
	"skin-nexus/server/internal/dialect"
)

// Simulate only the pinned server session. The protected mutation uses
// a separate real SQL connection just like an upload does.
type unlockConnector struct {
	acquire, release        string
	block                   bool
	opened, closed, unlocks int
}

func (d *unlockConnector) Driver() driver.Driver { return nil }
func (d *unlockConnector) Connect(context.Context) (driver.Conn, error) {
	d.opened++
	return &unlockConn{d: d}, nil
}

type unlockConn struct {
	driver.Conn
	d *unlockConnector
}

func (c *unlockConn) Close() error { c.d.closed++; return nil }
func (c *unlockConn) QueryContext(ctx context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	switch query {
	case c.d.acquire:
		return &lockAnswer{value: 1}, nil
	case c.d.release:
		c.d.unlocks++
		if c.d.block {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return &lockAnswer{value: 0}, nil
	default:
		return nil, errors.New("unknown lock statement")
	}
}

type lockAnswer struct {
	value int64
	read  bool
}

func (*lockAnswer) Columns() []string { return []string{"result"} }
func (*lockAnswer) Close() error      { return nil }
func (r *lockAnswer) Next(dst []driver.Value) error {
	if r.read {
		return io.EOF
	}
	r.read = true
	dst[0] = r.value
	return nil
}

func TestCommittedTextureUnlockDeadline(t *testing.T) {
	for _, engine := range []dialect.Engine{dialect.MySQL, dialect.Postgres} {
		t.Run(string(engine), func(t *testing.T) {
			data := openSQLiteStore(t)
			synctest.Test(t, func(t *testing.T) {
				acquire, release, _ := engine.SessionLock(0)
				d := &unlockConnector{acquire: engine.Bind(acquire), release: engine.Bind(release), block: true}
				raw := sql.OpenDB(d)
				defer raw.Close()
				s := &Mysql{db: dbx.Wrap(raw, engine)}
				for i := range 2 {
					ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
					start := time.Now()
					hash := hashOf(string(rune('a' + i)))
					err := s.WithHashLock(ctx, hash, func(ctx context.Context) error {
						time.Sleep(20 * time.Millisecond)
						_, err := data.AddTexture(ctx, 1, "skin", hash, "default", TextureMeta{})
						return err
					})
					if err != nil || ctx.Err() != nil || time.Since(start) > 60*time.Millisecond {
						t.Fatalf("mutation: %v, caller %v, elapsed %s", err, ctx.Err(), time.Since(start))
					}
					cancel()
					if _, ok, err := data.TextureByOwnerHash(t.Context(), 1, "skin", hash); err != nil || !ok {
						t.Fatal("missing committed texture", err)
					}
					if d.unlocks != i+1 || d.closed != i+1 || d.opened != i+1 || raw.Stats().OpenConnections != 0 {
						t.Fatal("contaminated session returned to pool", d, raw.Stats())
					}
					d.block = false // a negative unlock result also requires discard
				}
			})
		})
	}
}
