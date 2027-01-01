// Package store owns the single-writer SQLite database. OS actions must run
// after Do returns a committed, non-replay response, never inside a transaction.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"modernc.org/sqlite"
)

var (
	ErrBusy      = errors.New("home already locked")
	ErrConflict  = errors.New("idempotency key reused with a different request")
	ErrDuplicate = errors.New("business key already reserved")
	ErrMissing   = sql.ErrNoRows
)

type Store struct {
	Home         string
	db           *sql.DB
	lock         *os.File
	beforeCommit func() error
}
type Tx struct {
	*sql.Tx
	Actor, OpID string
}
type Command struct {
	Actor, Key, Service, Action string
	Payload                     []byte
}
type Reply struct {
	Code   int
	Body   []byte
	Replay bool
	OpID   string
}

func ID() string              { return fmt.Sprintf("%x", random16()) }
func random16() (id [16]byte) { rand.Read(id[:]); return }

const schema = `
CREATE TABLE services(id TEXT PRIMARY KEY,revision INTEGER NOT NULL CHECK(revision>0),digest TEXT NOT NULL,manifest_json BLOB NOT NULL, desired TEXT NOT NULL, state BLOB NOT NULL);
CREATE TABLE runs(run_id TEXT PRIMARY KEY,service_id TEXT NOT NULL,revision INTEGER NOT NULL,identity BLOB NOT NULL,started TEXT NOT NULL,ended TEXT,state TEXT NOT NULL,exit_code INTEGER,logical_key TEXT);
CREATE UNIQUE INDEX single_live_run ON runs(service_id) WHERE ended IS NULL;
CREATE TABLE operations(id TEXT PRIMARY KEY, actor TEXT NOT NULL, idem_key TEXT NOT NULL, hash BLOB NOT NULL,service_id TEXT NOT NULL,action TEXT NOT NULL,code INTEGER,result BLOB,state TEXT NOT NULL,run_id TEXT,error TEXT,created INTEGER NOT NULL,UNIQUE(actor,idem_key));
CREATE TABLE triggers(service_id TEXT NOT NULL, logical_key TEXT NOT NULL,digest TEXT NOT NULL,owner TEXT NOT NULL,checkpoint TEXT,receipt TEXT,PRIMARY KEY(service_id,logical_key));
CREATE TABLE events(seq INTEGER PRIMARY KEY AUTOINCREMENT,at INTEGER NOT NULL,service_id TEXT NOT NULL,run_id TEXT NOT NULL,actor TEXT NOT NULL,action TEXT NOT NULL,result TEXT NOT NULL);
CREATE TABLE samples(service_id TEXT NOT NULL,at INTEGER NOT NULL,data BLOB NOT NULL,PRIMARY KEY(service_id,at));
CREATE TABLE overrides(service_id TEXT PRIMARY KEY, data BLOB NOT NULL);
`

func dsn(path string) string { return (&url.URL{Scheme: "file", Path: path}).String() }

// Walk each parent by descriptor so that mkdir never traverses an alias.
func walk(path string, create bool) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return os.ErrInvalid
	}
	if runtime.GOOS == "darwin" && (strings.HasPrefix(path+"/", "/tmp/") || strings.HasPrefix(path+"/", "/var/")) {
		path = "/private" + path
	}
	if path == "/" {
		return nil
	}
	const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC | unix.O_NOFOLLOW
	fd, err := unix.Open("/", flags, 0)
	if err != nil {
		return err
	}
	defer func() { unix.Close(fd) }()
	for _, name := range strings.Split(path[1:], "/") {
		next, err := unix.Openat(fd, name, flags, 0)
		if create && errors.Is(err, unix.ENOENT) {
			if err = unix.Mkdirat(fd, name, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
				return err
			}
			next, err = unix.Openat(fd, name, flags, 0)
		}
		if err != nil {
			return err
		}
		unix.Close(fd)
		fd = next
	}
	return nil
}

func Open(home string) (*Store, error) {
	if !filepath.IsAbs(home) || filepath.Clean(home) != home {
		return nil, errors.New("absolute clean home required")
	}
	if err := walk(home, true); err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err := unix.Lstat(home, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0077 != 0 || int(st.Uid) != os.Getuid() {
		return nil, errors.New("home must be private, owned directory (0700)")
	}
	lock, err := os.OpenFile(filepath.Join(home, "hos.lock"), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	s := &Store{Home: home, lock: lock}
	ok := false
	defer func() {
		if !ok {
			s.Close()
		}
	}()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, ErrBusy
	}
	path := filepath.Join(home, "hos.sqlite")
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		var f unix.Stat_t
		if err = unix.Lstat(path+suffix, &f); err == nil {
			if f.Mode&unix.S_IFMT != unix.S_IFREG || f.Nlink != 1 || int(f.Uid) != os.Getuid() || f.Mode&0077 != 0 {
				return nil, errors.New("unsafe database file")
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	file.Close()
	s.db, err = sql.Open("sqlite", dsn(path)+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(3000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	s.db.SetMaxOpenConns(1)
	if err = s.migrate(1, schema); err != nil {
		return nil, err
	}
	ok = true
	return s, nil
}

func (s *Store) Close() error {
	var err error
	if s.db != nil {
		err = s.db.Close()
	}
	if s.lock != nil {
		err = errors.Join(err, s.lock.Close())
		s.lock = nil
	}
	return err
}

func (s *Store) migrate(target int, ddl string) error {
	var v int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	if v == target {
		return nil
	}
	if target != v+1 {
		return errors.New("unsupported schema version")
	}
	if v > 0 {
		if err := s.Backup(filepath.Join(s.Home, "backup-"+ID()+".sqlite")); err != nil {
			return err
		}
	}
	return s.Update(func(tx *Tx) error {
		if _, err := tx.Exec(ddl); err != nil {
			return err
		}
		_, err := tx.Exec(fmt.Sprintf("PRAGMA user_version=%d", target))
		return err
	})
}

func check(path string) error {
	db, err := sql.Open("sqlite", dsn(path)+"?mode=ro&immutable=1")
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err = db.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New("integrity check failed")
	}
	var count int
	if err = db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE type='table' AND name IN ('operations','services','events','runs','triggers','samples','overrides')").Scan(&count); err != nil || count != 7 {
		return errors.New("invalid snapshot")
	}
	return nil
}
func (s *Store) Backup(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || walk(filepath.Dir(path), false) != nil {
		return errors.New("absolute snapshot path required")
	}
	out, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	out.Close()
	c, err := s.db.Conn(context.Background())
	if err != nil {
		return err
	}
	defer c.Close()
	err = c.Raw(func(driver any) error {
		b, err := driver.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		}).NewBackup(path)
		if err != nil {
			return err
		}
		more, err := b.Step(-1)
		err = errors.Join(err, b.Finish())
		if more {
			return errors.New("incomplete backup")
		}
		return err
	})
	if err != nil {
		return err
	}
	return check(path)
}

func standalone(snapshot string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(snapshot + suffix); !errors.Is(err, os.ErrNotExist) {
			return errors.New("restore requires a standalone snapshot from Backup")
		}
	}
	return nil
}

// Restore always targets a new directory. It never replaces a live database.
func Restore(snapshot, dest string) error {
	if filepath.Clean(dest) != dest || filepath.Clean(snapshot) != snapshot || walk(filepath.Dir(dest), false) != nil || walk(filepath.Dir(snapshot), false) != nil {
		return errors.New("absolute paths required")
	}
	if err := standalone(snapshot); err != nil {
		return err
	}
	in, err := os.OpenFile(snapshot, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	stat, err := in.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		return errors.New("invalid snapshot")
	}
	if err = os.Mkdir(dest, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dest, "restore-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, in)
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		return err
	}
	if err = check(f.Name()); err != nil {
		return err
	}
	if err = standalone(snapshot); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", dsn(f.Name())+"?mode=ro&immutable=1")
	if err != nil {
		return err
	}
	defer db.Close()
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		return errors.New("unsupported snapshot version")
	}
	return os.Rename(f.Name(), filepath.Join(dest, "hos.sqlite"))
}
func (s *Store) Update(fn func(*Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(&Tx{Tx: tx, Actor: "hosd"}); err != nil {
		return err
	}
	if s.beforeCommit != nil {
		if err = s.beforeCommit(); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Do(c Command, fn func(*Tx) (Reply, error)) (Reply, error) {
	if c.Actor == "" || c.Key == "" || len(c.Key) > 200 {
		return Reply{}, errors.New("invalid request identity")
	}
	enc, _ := json.Marshal([]any{c.Service, c.Action, c.Payload})
	digest := sha256.Sum256(enc)
	var result Reply
	err := s.Update(func(tx *Tx) error {
		var old []byte
		err := tx.QueryRow("SELECT id,hash,code,result FROM operations WHERE actor=? AND idem_key=?", c.Actor, c.Key).Scan(&result.OpID, &old, &result.Code, &result.Body)
		if err == nil {
			if string(old) != string(digest[:]) {
				return ErrConflict
			}
			result.Replay = true
			return nil
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		tx.Actor, tx.OpID = c.Actor, ID()
		_, err = tx.Exec("INSERT INTO operations(id,actor,idem_key,hash,service_id,action,state,created) VALUES(?,?,?,?,?,?,'pending',?)", tx.OpID, c.Actor, c.Key, digest[:], c.Service, c.Action, time.Now().Unix())
		if err != nil {
			return err
		}
		result, err = fn(tx)
		if err != nil {
			return err
		}
		result.OpID = tx.OpID
		state := "succeeded"
		if result.Code == 202 {
			state = "pending"
		}
		if _, err = tx.Exec("UPDATE operations SET code=?,result=?,state=? WHERE id=?", result.Code, result.Body, state, tx.OpID); err != nil {
			return err
		}
		return tx.Emit(c.Service, "", c.Action, state)
	})
	if err != nil {
		return Reply{}, err
	}
	return result, nil
}
