package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"skin-nexus/server/internal/dbx"
)

const NotifInviteApplication = "invite.application"

var ErrApplicationConflict = errors.New("application conflict")
var ErrNoReviewers = errors.New("no reviewers")

type ApplicationInput struct {
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
	Reason      string `json:"reason"`
	ReceiptHash string `json:"receiptHash"`
}

type Application struct {
	Ref          string `json:"ref"`
	DisplayName  string `json:"displayName"`
	Email        string `json:"email"`
	Reason       string `json:"reason"`
	Status       string `json:"status"`
	PublicReason string `json:"publicReason"`
	ReviewedBy   int64  `json:"reviewedBy"`
	ReviewedAt   int64  `json:"reviewedAt"`
	CreatedAt    int64  `json:"createdAt"`
	ExpiresAt    int64  `json:"expiresAt"`
	Used         bool   `json:"used"`
}

func (m *Mysql) ClaimInviteNonce(ctx context.Context, nonce string) error {
	_, err := m.db.ExecContext(ctx, "INSERT INTO invite_nonces (nonce,expires_at) VALUES (?,?)", nonce, m.now().Unix()+601)
	if isDupKey(err) {
		return ErrApplicationConflict
	}
	return err
}

func (m *Mysql) SubmitApplication(ctx context.Context, source, key, hash string, a ApplicationInput) (string, error) {
	var id [8]byte
	rand.Read(id[:])
	ref := hex.EncodeToString(id[:])
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	now := m.now().UTC()
	_, err = tx.ExecContext(ctx, `INSERT INTO invite_applications
(ref,source_id,request_key,body_hash,receipt_token_hash,display_name,email,reason,status,public_reason,created_at,expires_at)
VALUES (?,?,?,?,?,?,?,?,'pending','',?,?)`, ref, source, key, hash, a.ReceiptHash, a.DisplayName, a.Email, a.Reason, now.Unix(), now.Add(7*24*time.Hour).Unix())
	if isDupKey(err) {
		// PostgreSQL aborts a transaction after a unique violation. Read the winner outside it.
		tx.Rollback()
		err = m.db.QueryRowContext(ctx, `SELECT ref FROM invite_applications WHERE source_id=? AND request_key=? AND body_hash=? AND receipt_token_hash=?`, source, key, hash, a.ReceiptHash).Scan(&ref)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrApplicationConflict
		}
		return ref, err
	}
	if err != nil {
		return "", err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO notifications (uid,kind,tid,ref,created_at)
SELECT id,?,0,?,? FROM users WHERE permission>0`, NotifInviteApplication, ref, now)
	if err != nil {
		return "", err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", ErrNoReviewers
	}
	return ref, tx.Commit()
}

// DecideApplication records the first decision on a pending application, and who
// made it. The audit row is part of the transaction: a decision nobody can trace
// must not exist. It names the application by ref only, because the applicant's
// details are scrubbed at expiry and the audit log is not.
func (m *Mysql) DecideApplication(ctx context.Context, ref, status, reason string, uid int64) error {
	if status != "approved" && status != "rejected" {
		return ErrApplicationConflict
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := m.now().UTC()
	res, err := tx.ExecContext(ctx, `UPDATE invite_applications SET status=?,public_reason=?,reviewed_by=?,reviewed_at=?,expires_at=?
WHERE ref=? AND status='pending' AND expires_at>? AND EXISTS (SELECT 1 FROM users WHERE id=? AND permission>0)`, status, reason, uid, now.Unix(), now.Add(48*time.Hour).Unix(), ref, now.Unix(), uid)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrApplicationConflict
	}
	if status == "rejected" {
		err = insertAuditTx(ctx, tx, uid, "invite_application_reject", map[string]any{"application": ref, "reason": reason}, now)
		if err != nil {
			return err
		}
		return tx.Commit()
	}
	id, _, err := insertInvitation(ctx, tx, now, "")
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE invite_applications SET invitation_id=? WHERE ref=?", id, ref); err != nil {
		return err
	}
	if err = insertAuditTx(ctx, tx, uid, "invite_application_approve", map[string]any{"application": ref}, now); err != nil {
		return err
	}
	return tx.Commit()
}

const applicationSelect = `SELECT a.ref,a.display_name,a.email,a.reason,a.status,a.public_reason,a.reviewed_by,a.reviewed_at,a.created_at,a.expires_at,COALESCE(i.used_by,0)
FROM invite_applications a LEFT JOIN invitation_codes i ON i.id=a.invitation_id`

func scanApplication(row interface{ Scan(...any) error }, now int64) (Application, error) {
	var a Application
	var used int64
	err := row.Scan(&a.Ref, &a.DisplayName, &a.Email, &a.Reason, &a.Status, &a.PublicReason, &a.ReviewedBy, &a.ReviewedAt, &a.CreatedAt, &a.ExpiresAt, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	a.Used = used > 0
	if at := strings.LastIndexByte(a.Email, '@'); at > 0 {
		a.Email = "***" + a.Email[at:]
	} else {
		a.Email = ""
	}
	if a.ExpiresAt <= now {
		a.Status = "expired"
		a.Email = ""
		a.DisplayName = ""
		a.Reason = ""
		a.PublicReason = ""
	}
	return a, err
}

func (m *Mysql) Application(ctx context.Context, ref string) (Application, error) {
	return scanApplication(m.db.QueryRowContext(ctx, applicationSelect+" WHERE a.ref=?", ref), m.now().Unix())
}

func (m *Mysql) Applications(ctx context.Context, status string, page, size int) ([]Application, int, error) {
	now := m.now().Unix()
	where := ""
	args := []any{}
	if status == "expired" {
		where = " WHERE a.expires_at<=?"
		args = append(args, now)
	} else if status != "" {
		where = " WHERE a.status=? AND a.expires_at>?"
		args = append(args, status, now)
	}
	var total int
	if err := m.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM invite_applications a"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := m.db.QueryContext(ctx, applicationSelect+where+" ORDER BY a.created_at DESC,a.ref DESC LIMIT ? OFFSET ?", append(args, size, dbx.Offset(page, size))...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Application{}
	for rows.Next() {
		a, err := scanApplication(rows, now)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

type Receipt struct {
	Status       string `json:"status"`
	ExpiresAt    int64  `json:"expiresAt"`
	Code         string `json:"invite_code,omitempty"`
	PublicReason string `json:"publicReason,omitempty"`
	RegisterURL  string `json:"registerUrl,omitempty"`
}

func (m *Mysql) ApplicationReceipt(ctx context.Context, hash string) (Receipt, error) {
	var r Receipt
	var code string
	var used int64
	err := m.db.QueryRowContext(ctx, `SELECT a.status,a.expires_at,a.public_reason,COALESCE(i.code,''),COALESCE(i.used_by,0)
FROM invite_applications a LEFT JOIN invitation_codes i ON i.id=a.invitation_id WHERE a.receipt_token_hash=?`, hash).Scan(&r.Status, &r.ExpiresAt, &r.PublicReason, &code, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, ErrNotFound
	}
	if err != nil {
		return Receipt{}, err
	}
	if r.ExpiresAt <= m.now().Unix() {
		return Receipt{Status: "expired", ExpiresAt: r.ExpiresAt}, nil
	}
	if r.Status == "approved" {
		switch {
		case used > 0:
			r.Status = "used"
		case code == "":
			r.Status = "expired"
		default:
			r.Code = code
		}
	}
	return r, nil
}

// SweepInviteApplications claims each expired row before deleting its unused code.
// Clear the link to deleted SQLite rowids, which may later be reused.
func (m *Mysql) SweepInviteApplications(ctx context.Context) error {
	now := m.now().Unix()
	// Fan-out bypasses InsertNotification, so enforce the same inbox retention here.
	if _, err := m.db.ExecContext(ctx, "DELETE FROM notifications WHERE created_at<? AND kind=?", m.now().UTC().Add(-notifRetention), NotifInviteApplication); err != nil {
		return err
	}
	if _, err := m.db.ExecContext(ctx, "DELETE FROM invite_nonces WHERE expires_at<=?", now); err != nil {
		return err
	}
	rows, err := m.db.QueryContext(ctx, `SELECT ref FROM invite_applications WHERE scrubbed_at=0 AND expires_at<=? ORDER BY expires_at LIMIT 100`, now)
	if err != nil {
		return err
	}
	defer rows.Close()
	var refs []string
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return err
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, ref := range refs {
		if err := m.scrubApplication(ctx, ref, now); err != nil {
			return err
		}
	}
	return nil
}

func (m *Mysql) scrubApplication(ctx context.Context, ref string, now int64) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE invite_applications SET status='expired',scrubbed_at=?,display_name='',email='',reason='',public_reason=''
WHERE ref=? AND scrubbed_at=0 AND expires_at<=?`, now, ref, now)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM invitation_codes WHERE used_by=0 AND id=(SELECT invitation_id FROM invite_applications WHERE ref=?)`, ref)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE invite_applications SET invitation_id=NULL WHERE ref=? AND NOT EXISTS (SELECT 1 FROM invitation_codes WHERE id=invite_applications.invitation_id)`, ref)
	if err != nil {
		return err
	}
	return tx.Commit()
}
