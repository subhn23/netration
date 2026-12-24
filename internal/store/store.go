// Package store keeps NetRation's data in SQLite.
package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS groups (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	quota_bytes INTEGER NOT NULL,
	period TEXT NOT NULL,
	device_limit INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY,
	username TEXT NOT NULL UNIQUE COLLATE NOCASE,
	password_hash TEXT NOT NULL,
	group_id INTEGER NOT NULL REFERENCES groups(id),
	enabled INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS sessions (
	id INTEGER PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id),
	mac TEXT NOT NULL,
	ip TEXT NOT NULL,
	started_at INTEGER NOT NULL,
	last_seen INTEGER NOT NULL,
	last_up INTEGER NOT NULL DEFAULT 0,
	last_down INTEGER NOT NULL DEFAULT 0,
	ended_at INTEGER,
	end_reason TEXT
);
CREATE INDEX IF NOT EXISTS sessions_active ON sessions(ended_at);
CREATE TABLE IF NOT EXISTS usage (
	user_id INTEGER NOT NULL REFERENCES users(id),
	period_start TEXT NOT NULL,
	bytes_up INTEGER NOT NULL DEFAULT 0,
	bytes_down INTEGER NOT NULL DEFAULT 0,
	bonus_bytes INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (user_id, period_start)
);
CREATE TABLE IF NOT EXISTS traffic (
	hour INTEGER NOT NULL,
	user_id INTEGER NOT NULL REFERENCES users(id),
	bytes_up INTEGER NOT NULL,
	bytes_down INTEGER NOT NULL,
	PRIMARY KEY (hour, user_id)
);
CREATE TABLE IF NOT EXISTS devices (
	mac TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id),
	label TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`

// migrations adds columns introduced after the first schema.
var migrations = []string{
	`ALTER TABLE users ADD COLUMN is_admin INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE user_devices ADD COLUMN remembered INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE groups ADD COLUMN down_kbps INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE groups ADD COLUMN up_kbps INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE groups ADD COLUMN exhaust_action TEXT NOT NULL DEFAULT 'block'`,
	`ALTER TABLE groups ADD COLUMN throttle_kbps INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE groups ADD COLUMN local_quota_bytes INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE groups ADD COLUMN local_down_kbps INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE groups ADD COLUMN local_up_kbps INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE groups ADD COLUMN internet_devices INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE usage ADD COLUMN local_up INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE usage ADD COLUMN local_down INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN last_local_up INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE sessions ADD COLUMN last_local_down INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE traffic ADD COLUMN local_up INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE traffic ADD COLUMN local_down INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE users ADD COLUMN down_kbps INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE users ADD COLUMN up_kbps INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE users ADD COLUMN admin_role TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE users ADD COLUMN expires_at INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE groups ADD COLUMN hours_days INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE groups ADD COLUMN hours_from INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE groups ADD COLUMN hours_to INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE user_devices ADD COLUMN nickname TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE users ADD COLUMN email TEXT NOT NULL DEFAULT ''`,
	`CREATE TABLE IF NOT EXISTS quota_warnings (user_id INTEGER NOT NULL REFERENCES users(id),
		kind TEXT NOT NULL, period_start TEXT NOT NULL, level INTEGER NOT NULL,
		PRIMARY KEY (user_id, kind, period_start))`,
	`ALTER TABLE groups ADD COLUMN blocked TEXT NOT NULL DEFAULT ''`,
}

// ErrNotFound is returned when a looked-up row does not exist.
var ErrNotFound = errors.New("not found")

type Store struct{ db *sql.DB }

type Group struct {
	ID          int64
	Name        string
	QuotaBytes  uint64
	Period      string
	DeviceLimit int
	Rules
}

// Rules are the optional limits of a group. A rate or quota of 0 is unlimited.
// The group's QuotaBytes and the plain rates apply to internet traffic.
type Rules struct {
	LocalQuotaBytes uint64
	LocalDownKbps   uint32
	LocalUpKbps     uint32
	InternetDevices int // devices per user that may use the internet; 0 for all

	DownKbps      uint32
	UpKbps        uint32
	ExhaustAction string // Block or Throttle
	ThrottleKbps  uint32

	Hours Hours // when the internet may be used

	Blocked string // kinds of website the group may not look up, one per line
}

// What happens when a group's quota runs out.
const (
	Block    = "block"
	Throttle = "throttle"
)

type User struct {
	ID           int64
	Username     string
	PasswordHash string
	Enabled      bool
	IsAdmin      bool // may use the Admin Console
	Group        Group

	// The user's own internet speed limit, on top of the group's. 0 adds none.
	DownKbps uint32
	UpKbps   uint32

	Role    string    // of an administrator; see RoleFull
	Expires time.Time // of a temporary account; zero for never
	Email   string    // where to warn the user about their quota; may be empty
}

type Session struct {
	ID       int64
	UserID   int64
	Username string
	MAC      string
	IP       string
	Started  time.Time
	LastSeen time.Time
	LastUp   uint64
	LastDown uint64

	LastLocalUp   uint64
	LastLocalDown uint64
}

type Usage struct{ Up, Down, Bonus, LocalUp, LocalDown uint64 }

// Bytes is an amount of traffic in each direction, internet and local.
type Bytes struct{ Up, Down, LocalUp, LocalDown uint64 }

// Open opens (and creates if needed) the database at path.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(userDeviceSchema + loginSchema + siteSchema); err != nil {
		db.Close()
		return nil, err
	}
	for _, m := range migrations {
		if _, err := db.Exec(m); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			db.Close()
			return nil, err
		}
	}
	return &Store{db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) AddGroup(ctx context.Context, g Group) error {
	if g.ExhaustAction == "" {
		g.ExhaustAction = Block
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO groups (name, quota_bytes, period, device_limit, down_kbps, up_kbps, exhaust_action, throttle_kbps,
		local_quota_bytes, local_down_kbps, local_up_kbps, internet_devices, hours_days, hours_from, hours_to, blocked)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		g.Name, g.QuotaBytes, g.Period, g.DeviceLimit, g.DownKbps, g.UpKbps, g.ExhaustAction, g.ThrottleKbps,
		g.LocalQuotaBytes, g.LocalDownKbps, g.LocalUpKbps, g.InternetDevices, g.Hours.Days, g.Hours.From, g.Hours.To, g.Blocked)
	return err
}

// SetGroupAllowance changes a group's internet quota and devices per user.
func (s *Store) SetGroupAllowance(ctx context.Context, id int64, quotaBytes uint64, devices int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE groups SET quota_bytes=?, device_limit=? WHERE id=?`, quotaBytes, devices, id)
	return err
}

// SetGroupRules changes a group's optional limits and exhaustion action.
func (s *Store) SetGroupRules(ctx context.Context, id int64, r Rules) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE groups SET down_kbps=?, up_kbps=?, exhaust_action=?, throttle_kbps=?,
		local_quota_bytes=?, local_down_kbps=?, local_up_kbps=?, internet_devices=?,
		hours_days=?, hours_from=?, hours_to=?, blocked=? WHERE id=?`,
		r.DownKbps, r.UpKbps, r.ExhaustAction, r.ThrottleKbps,
		r.LocalQuotaBytes, r.LocalDownKbps, r.LocalUpKbps, r.InternetDevices,
		r.Hours.Days, r.Hours.From, r.Hours.To, r.Blocked, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrNotFound, err)
	}
	return nil
}

func (s *Store) Groups(ctx context.Context) ([]Group, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, quota_bytes, period, device_limit,
		down_kbps, up_kbps, exhaust_action, throttle_kbps,
		local_quota_bytes, local_down_kbps, local_up_kbps, internet_devices, hours_days, hours_from, hours_to, blocked FROM groups ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Group
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.Name, &g.QuotaBytes, &g.Period, &g.DeviceLimit,
			&g.DownKbps, &g.UpKbps, &g.ExhaustAction, &g.ThrottleKbps,
			&g.LocalQuotaBytes, &g.LocalDownKbps, &g.LocalUpKbps, &g.InternetDevices,
			&g.Hours.Days, &g.Hours.From, &g.Hours.To, &g.Blocked); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) AddUser(ctx context.Context, username, passwordHash string, groupID int64) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO users (username, password_hash, group_id) VALUES (?,?,?)`,
		username, passwordHash, groupID)
	return err
}

func (s *Store) SetUserEnabled(ctx context.Context, id int64, enabled bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET enabled=? WHERE id=?`, enabled, id)
	return err
}

// SetUserSpeed changes a user's own internet speed limit. 0 removes it.
func (s *Store) SetUserSpeed(ctx context.Context, id int64, downKbps, upKbps uint32) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET down_kbps=?, up_kbps=? WHERE id=?`, downKbps, upKbps, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrNotFound, err)
	}
	return nil
}

const userSelect = `SELECT u.id, u.username, u.password_hash, u.enabled, u.is_admin,
	g.id, g.name, g.quota_bytes, g.period, g.device_limit,
	g.down_kbps, g.up_kbps, g.exhaust_action, g.throttle_kbps,
	g.local_quota_bytes, g.local_down_kbps, g.local_up_kbps, g.internet_devices,
	u.down_kbps, u.up_kbps, u.admin_role,
	u.expires_at, g.hours_days, g.hours_from, g.hours_to, u.email, g.blocked
	FROM users u JOIN groups g ON g.id = u.group_id `

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	var expires int64
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Enabled, &u.IsAdmin,
		&u.Group.ID, &u.Group.Name, &u.Group.QuotaBytes, &u.Group.Period, &u.Group.DeviceLimit,
		&u.Group.DownKbps, &u.Group.UpKbps, &u.Group.ExhaustAction, &u.Group.ThrottleKbps,
		&u.Group.LocalQuotaBytes, &u.Group.LocalDownKbps, &u.Group.LocalUpKbps, &u.Group.InternetDevices,
		&u.DownKbps, &u.UpKbps, &u.Role,
		&expires, &u.Group.Hours.Days, &u.Group.Hours.From, &u.Group.Hours.To, &u.Email, &u.Group.Blocked)
	if expires != 0 {
		u.Expires = time.Unix(expires, 0)
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return u, err
}

func (s *Store) UserByName(ctx context.Context, name string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, userSelect+`WHERE u.username=?`, name))
}

func (s *Store) UserByID(ctx context.Context, id int64) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, userSelect+`WHERE u.id=?`, id))
}

func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, userSelect+`ORDER BY u.username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// ActiveSessions returns all sessions that have not ended.
func (s *Store) ActiveSessions(ctx context.Context) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT s.id, s.user_id, u.username, s.mac, s.ip,
		s.started_at, s.last_seen, s.last_up, s.last_down, s.last_local_up, s.last_local_down
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.ended_at IS NULL ORDER BY s.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var x Session
		var started, seen int64
		if err := rows.Scan(&x.ID, &x.UserID, &x.Username, &x.MAC, &x.IP, &started, &seen, &x.LastUp, &x.LastDown,
			&x.LastLocalUp, &x.LastLocalDown); err != nil {
			return nil, err
		}
		x.Started, x.LastSeen = time.Unix(started, 0), time.Unix(seen, 0)
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) StartSession(ctx context.Context, userID int64, mac, ip string, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (user_id, mac, ip, started_at, last_seen) VALUES (?,?,?,?,?)`,
		userID, mac, ip, now.Unix(), now.Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) EndSession(ctx context.Context, id int64, reason string, now time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET ended_at=?, end_reason=? WHERE id=? AND ended_at IS NULL`,
		now.Unix(), reason, id)
	return err
}

// Account adds newly used bytes to the user's period and records the counter
// readings they came from, in one transaction so bytes are not counted twice.
func (s *Store) Account(ctx context.Context, x Session, period string, used Bytes) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage (user_id, period_start, bytes_up, bytes_down, local_up, local_down)
		VALUES (?,?,?,?,?,?) ON CONFLICT (user_id, period_start) DO UPDATE SET
		bytes_up = bytes_up + excluded.bytes_up, bytes_down = bytes_down + excluded.bytes_down,
		local_up = local_up + excluded.local_up, local_down = local_down + excluded.local_down`,
		x.UserID, period, used.Up, used.Down, used.LocalUp, used.LocalDown); err != nil {
		return err
	}
	if used != (Bytes{}) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO traffic (hour, user_id, bytes_up, bytes_down, local_up, local_down)
			VALUES (?,?,?,?,?,?) ON CONFLICT (hour, user_id) DO UPDATE SET
			bytes_up = bytes_up + excluded.bytes_up, bytes_down = bytes_down + excluded.bytes_down,
			local_up = local_up + excluded.local_up, local_down = local_down + excluded.local_down`,
			hourStart(x.LastSeen).Unix(), x.UserID, used.Up, used.Down, used.LocalUp, used.LocalDown); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET last_up=?, last_down=?, last_local_up=?, last_local_down=?,
		last_seen=? WHERE id=?`, x.LastUp, x.LastDown, x.LastLocalUp, x.LastLocalDown, x.LastSeen.Unix(), x.ID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) AddBonus(ctx context.Context, userID int64, period string, bytes uint64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO usage (user_id, period_start, bonus_bytes) VALUES (?,?,?)
		ON CONFLICT (user_id, period_start) DO UPDATE SET bonus_bytes = bonus_bytes + excluded.bonus_bytes`,
		userID, period, bytes)
	return err
}

func (s *Store) Usage(ctx context.Context, userID int64, period string) (Usage, error) {
	var u Usage
	err := s.db.QueryRowContext(ctx,
		`SELECT bytes_up, bytes_down, bonus_bytes, local_up, local_down FROM usage WHERE user_id=? AND period_start=?`,
		userID, period).Scan(&u.Up, &u.Down, &u.Bonus, &u.LocalUp, &u.LocalDown)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return u, err
}

// Device is an approved device that is signed in without the portal.
type Device struct {
	MAC      string
	UserID   int64
	Username string
	Label    string
}

// SaveDevice approves a device, or changes whose it is.
func (s *Store) SaveDevice(ctx context.Context, d Device) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO devices (mac, user_id, label) VALUES (?,?,?)
		ON CONFLICT (mac) DO UPDATE SET user_id = excluded.user_id, label = excluded.label`,
		d.MAC, d.UserID, d.Label)
	return err
}

func (s *Store) DeleteDevice(ctx context.Context, mac string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE mac=?`, mac)
	return err
}

func (s *Store) Devices(ctx context.Context) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT d.mac, d.user_id, u.username, d.label
		FROM devices d JOIN users u ON u.id = d.user_id ORDER BY d.label, d.mac`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		var d Device
		if err := rows.Scan(&d.MAC, &d.UserID, &d.Username, &d.Label); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Setting returns a stored value, or ErrNotFound.
func (s *Store) Setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return v, err
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?,?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// AdminAccount is a person who may use the admin screen.
// SetAdmin gives or takes away the administrator role. It never takes it from
// the last administrator whose account is not blocked.
func (s *Store) SetAdmin(ctx context.Context, userID int64, admin bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET is_admin=?, admin_role=CASE WHEN ? THEN admin_role ELSE '' END
		WHERE id=? AND (? OR admin_role<>'' OR `+anotherFull+`)`, admin, admin, userID, admin, userID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrNotFound, err)
	}
	return nil
}

// Span is when a session used an address.
type Span struct {
	Username string
	IP, MAC  string
	Started  time.Time
	Ended    time.Time // zero while active
}

// SpansSince returns the sessions that were active at or after t.
func (s *Store) SpansSince(ctx context.Context, t time.Time) ([]Span, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT u.username, s.ip, s.mac, s.started_at, coalesce(s.ended_at, 0)
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.ended_at IS NULL OR s.ended_at >= ? ORDER BY s.id`, t.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Span
	for rows.Next() {
		var x Span
		var started, ended int64
		if err := rows.Scan(&x.Username, &x.IP, &x.MAC, &started, &ended); err != nil {
			return nil, err
		}
		x.Started = time.Unix(started, 0)
		if ended != 0 {
			x.Ended = time.Unix(ended, 0)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// PurgeSessions deletes sessions that ended before t.
func (s *Store) PurgeSessions(ctx context.Context, t time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE ended_at IS NOT NULL AND ended_at < ?`, t.Unix()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM traffic WHERE hour < ?`, t.Unix())
	return err
}

// Traffic is what all users moved in one hour.
type Traffic struct {
	Hour time.Time
	Bytes
}

// hourStart is the start of t's hour in t's own time zone, which may be offset
// from UTC by part of an hour.
func hourStart(t time.Time) time.Time {
	return t.Add(-time.Duration(t.Minute())*time.Minute - time.Duration(t.Second())*time.Second - time.Duration(t.Nanosecond()))
}

// TrafficSince returns hourly totals from t, which should be the start of an hour.
func (s *Store) TrafficSince(ctx context.Context, t time.Time) ([]Traffic, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT hour, sum(bytes_up), sum(bytes_down), sum(local_up), sum(local_down)
		FROM traffic WHERE hour >= ? GROUP BY hour ORDER BY hour`, t.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Traffic
	for rows.Next() {
		var hour int64
		var x Traffic
		if err := rows.Scan(&hour, &x.Up, &x.Down, &x.LocalUp, &x.LocalDown); err != nil {
			return nil, err
		}
		x.Hour = time.Unix(hour, 0)
		out = append(out, x)
	}
	return out, rows.Err()
}

// UserTraffic returns one user's hourly traffic from t, the start of an hour.
func (s *Store) UserTraffic(ctx context.Context, userID int64, t time.Time) ([]Traffic, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT hour, bytes_up, bytes_down, local_up, local_down
		FROM traffic WHERE user_id = ? AND hour >= ? ORDER BY hour`, userID, t.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Traffic
	for rows.Next() {
		var hour int64
		var x Traffic
		if err := rows.Scan(&hour, &x.Up, &x.Down, &x.LocalUp, &x.LocalDown); err != nil {
			return nil, err
		}
		x.Hour = time.Unix(hour, 0)
		out = append(out, x)
	}
	return out, rows.Err()
}

// UserTrafficSince returns each user's traffic from t, the start of an hour.
func (s *Store) UserTrafficSince(ctx context.Context, t time.Time) (map[int64]Bytes, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, sum(bytes_up), sum(bytes_down), sum(local_up), sum(local_down)
		FROM traffic WHERE hour >= ? GROUP BY user_id`, t.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]Bytes{}
	for rows.Next() {
		var id int64
		var x Bytes
		if err := rows.Scan(&id, &x.Up, &x.Down, &x.LocalUp, &x.LocalDown); err != nil {
			return nil, err
		}
		out[id] = x
	}
	return out, rows.Err()
}
