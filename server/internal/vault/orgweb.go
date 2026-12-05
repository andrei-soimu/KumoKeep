package vault

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"errors"
	"slices"
	"strings"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/db"
)

// Shared vaults, as the web app manages them. Keys are made in the browser:
// the organization key (wrapped with each member's public key when they
// are added, so they need no further step once they accept), the
// organization's key pair, and collection names encrypted with the
// organization key. The server checks roles and the shapes of the keys.
//
// Roles: owners do everything; admins manage members (except owners) and
// collections; users see the collections they are given.

var (
	ErrOrgForbidden   = apperr.New("vault_forbidden", "not allowed in this organization")
	ErrLastOwner      = apperr.New("vault_last_owner", "an organization needs an owner")
	ErrMemberExists   = apperr.New("vault_member_exists", "already a member")
	ErrNoVaultAccount = apperr.New("vault_no_account", "no vault account for that email")
	errBadOrgName     = apperr.New("bad_request", "invalid organization name")
	errOrgNotFound    = apperr.New("not_found", "no such organization or member")
)

// Org is a membership, with the organization's members and collections
// for its owners and admins.
type Org struct {
	ID          string
	Name        string
	Role        int
	Status      int // 0 invited, 2 accepted
	Key         string
	Members     []OrgMember
	Collections []OrgCollection
}

type OrgMember struct {
	ID          string
	UserID      string
	Name        string
	Email       string
	Role        int
	Status      int
	Collections []CollectionGrant
}

type CollectionGrant struct {
	ID            string
	ReadOnly      bool
	HidePasswords bool
}

type OrgCollection struct {
	ID    string
	Name  string // encrypted with the organization key
	Items int
}

// Orgs lists the user's organizations, invitations included.
func (s *Service) Orgs(ctx context.Context, userID string) ([]Org, error) {
	ms, err := s.memberships(ctx, s.db, userID, false)
	if err != nil {
		return nil, err
	}
	out := []Org{}
	for _, m := range ms {
		o := Org{ID: m.OrgID, Name: m.OrgName, Role: m.Role, Status: m.Status, Key: m.Key}
		if m.Status == statusConfirmed {
			if o.Collections, err = s.orgCollections(ctx, o.ID, m); err != nil {
				return nil, err
			}
			if m.Role <= roleAdmin {
				if o.Members, err = s.orgMemberList(ctx, o.ID); err != nil {
					return nil, err
				}
			}
		}
		out = append(out, o)
	}
	return out, nil
}

// orgCollections lists an organization's collections (for a user-role
// member, the ones they are given).
func (s *Service) orgCollections(ctx context.Context, orgID string, m membership) ([]OrgCollection, error) {
	q := `SELECT c.id, c.name, (SELECT count(*) FROM vault_cipher_collections cc JOIN vault_ciphers x ON x.id = cc.cipher_id
		WHERE cc.collection_id = c.id AND x.deleted_ms IS NULL) FROM vault_collections c WHERE c.org_id = ?1`
	if m.Role > roleAdmin {
		q += ` AND c.id IN (SELECT collection_id FROM vault_collection_members WHERE member_id = ?2)`
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY c.created_ms`, orgID, m.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OrgCollection{}
	for rows.Next() {
		var c OrgCollection
		if err := rows.Scan(&c.ID, &c.Name, &c.Items); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) orgMemberList(ctx context.Context, orgID string) ([]OrgMember, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.id, m.user_id, a.name, a.email, m.role, m.status FROM vault_org_members m
		JOIN vault_accounts a ON a.user_id = m.user_id WHERE m.org_id = ? ORDER BY m.role, a.name, a.email`, orgID)
	if err != nil {
		return nil, err
	}
	var out []OrgMember
	idx := map[string]int{}
	for rows.Next() {
		var m OrgMember
		if err := rows.Scan(&m.ID, &m.UserID, &m.Name, &m.Email, &m.Role, &m.Status); err != nil {
			rows.Close()
			return nil, err
		}
		m.Collections = []CollectionGrant{}
		idx[m.ID] = len(out)
		out = append(out, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT cm.member_id, cm.collection_id, cm.read_only, cm.hide_passwords
		FROM vault_collection_members cm JOIN vault_collections c ON c.id = cm.collection_id WHERE c.org_id = ?
		ORDER BY c.created_ms`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var member string
		var g CollectionGrant
		if err := rows.Scan(&member, &g.ID, &g.ReadOnly, &g.HidePasswords); err != nil {
			return nil, err
		}
		if i, ok := idx[member]; ok {
			out[i].Collections = append(out[i].Collections, g)
		}
	}
	return out, rows.Err()
}

// role returns the user's accepted membership of an organization, or
// ErrOrgForbidden if their role is below need.
func (s *Service) role(ctx context.Context, q querier, userID, orgID string, need int) (membership, error) {
	var m membership
	err := q.QueryRowContext(ctx, `SELECT id, org_id, key, role, status FROM vault_org_members
		WHERE org_id = ? AND user_id = ? AND status = 2`, orgID, userID).Scan(&m.ID, &m.OrgID, &m.Key, &m.Role, &m.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return m, errOrgNotFound // not a member: as if it didn't exist
	}
	if err != nil {
		return m, err
	}
	if m.Role > need {
		return m, ErrOrgForbidden
	}
	return m, nil
}

// NewOrg is an organization made in the browser.
type NewOrg struct {
	Name           string
	Key            string // the organization key, wrapped with the creator's public key
	PublicKey      string // the organization's RSA public key, base64 DER
	PrivateKey     string // its private key, wrapped by the organization key
	CollectionName string // the first collection's name, encrypted
}

// CreateOrg makes an organization with the user as owner and one collection.
func (s *Service) CreateOrg(ctx context.Context, userID string, o NewOrg) (string, error) {
	name := strings.TrimSpace(o.Name)
	if name == "" || len([]rune(name)) > 50 {
		return "", errBadOrgName
	}
	if !rsaWrapped(o.Key) || !rsaPublicKey(o.PublicKey) || !encString(o.PrivateKey, 4096) || !encString(o.CollectionName, 2000) {
		return "", ErrInvalidVaultKey
	}
	if _, err := s.accountByUser(ctx, userID); errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoVault
	} else if err != nil {
		return "", err
	}
	id, now := newID(), s.now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO vault_orgs (id, name, public_key, private_key, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`, id, name, o.PublicKey, o.PrivateKey, now.UnixMilli(), now.UnixMilli()); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO vault_org_members (id, org_id, user_id, role, status, key, created_at)
		VALUES (?, ?, ?, 0, 2, ?, ?)`, newID(), id, userID, o.Key, now.UnixMilli()); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO vault_collections (id, org_id, name, created_ms, revision_ms) VALUES (?, ?, ?, ?, ?)`,
		newID(), id, o.CollectionName, now.UnixMilli(), now.UnixMilli()); err != nil {
		return "", err
	}
	if err := s.touch(ctx, tx, userID); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.log.Info("vault: organization created", "org", id, "user", userID)
	s.pushOrgChange(userID)
	return id, nil
}

// RenameOrg changes the name the members see (owners).
func (s *Service) RenameOrg(ctx context.Context, userID, orgID, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 50 {
		return errBadOrgName
	}
	return s.orgTx(ctx, userID, orgID, roleOwner, func(tx *sql.Tx, _ membership) error {
		_, err := tx.ExecContext(ctx, `UPDATE vault_orgs SET name = ?, updated_at = ? WHERE id = ?`, name, s.now().UnixMilli(), orgID)
		return err
	})
}

// DeleteOrg deletes an organization and its items, after the master
// password (owners).
func (s *Service) DeleteOrg(ctx context.Context, userID, orgID, hash string) error {
	if _, err := s.checkMasterPassword(ctx, userID, hash); err != nil {
		return err
	}
	var members, files []string
	err := s.orgTx(ctx, userID, orgID, roleOwner, func(tx *sql.Tx, _ membership) (err error) {
		if members, err = s.orgMembers(ctx, tx, orgID); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id FROM vault_ciphers WHERE org_id = ?`, orgID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			rows.Scan(&id)
			files = append(files, id)
		}
		rows.Close()
		_, err = tx.ExecContext(ctx, `DELETE FROM vault_orgs WHERE id = ?`, orgID)
		return err
	})
	if err != nil {
		return err
	}
	s.removeCipherFiles(files...)
	s.log.Info("vault: organization deleted", "org", orgID, "user", userID)
	s.pushOrgChange(members...)
	return nil
}

// orgTx runs fn for a member with at least the given role, then marks
// every member's vault changed.
func (s *Service) orgTx(ctx context.Context, userID, orgID string, need int, fn func(*sql.Tx, membership) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	m, err := s.role(ctx, tx, userID, orgID, need)
	if err != nil {
		return err
	}
	if err := s.touchOrg(ctx, tx, orgID); err != nil { // before fn: members it removes sync too
		return err
	}
	if err := fn(tx, m); err != nil {
		return err
	}
	return tx.Commit()
}

// Candidate is someone who can be added: a KumoKeep user with a vault.
type Candidate struct {
	UserID    string
	Name      string
	Email     string
	PublicKey string // the browser wraps the organization key with it
}

// FindCandidate looks up a vault account by email for an organization's
// owners and admins.
func (s *Service) FindCandidate(ctx context.Context, userID, orgID, email string) (Candidate, error) {
	if _, err := s.role(ctx, s.db, userID, orgID, roleAdmin); err != nil {
		return Candidate{}, err
	}
	var c Candidate
	err := s.db.QueryRowContext(ctx, `SELECT user_id, name, email, public_key FROM vault_accounts WHERE email = ?`,
		strings.TrimSpace(email)).Scan(&c.UserID, &c.Name, &c.Email, &c.PublicKey)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNoVaultAccount
	}
	if err != nil {
		return c, err
	}
	var member bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM vault_org_members WHERE org_id = ? AND user_id = ?)`,
		orgID, c.UserID).Scan(&member); err != nil {
		return c, err
	}
	if member {
		return c, ErrMemberExists
	}
	return c, nil
}

// NewMember is someone being added, with the organization key wrapped for
// them in the browser.
type NewMember struct {
	UserID      string
	Role        int
	Key         string
	Collections []CollectionGrant
}

// AddMember invites a vault user; they are in once they accept.
func (s *Service) AddMember(ctx context.Context, userID, orgID string, n NewMember) (string, error) {
	if !rsaWrapped(n.Key) || n.Role < roleOwner || n.Role > roleUser {
		return "", ErrInvalidVaultKey
	}
	id := newID()
	err := s.orgTx(ctx, userID, orgID, roleAdmin, func(tx *sql.Tx, me membership) error {
		if n.Role < me.Role {
			return ErrOrgForbidden // admins don't make owners
		}
		if _, err := s.accountByUser(ctx, n.UserID); errors.Is(err, sql.ErrNoRows) {
			return ErrNoVaultAccount
		} else if err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO vault_org_members (id, org_id, user_id, role, status, key, created_at)
			VALUES (?, ?, ?, ?, 0, ?, ?)`, id, orgID, n.UserID, n.Role, n.Key, s.now().UnixMilli())
		if db.IsUniqueViolation(err) {
			return ErrMemberExists
		}
		if err != nil {
			return err
		}
		return setGrants(ctx, tx, orgID, id, n.Collections)
	})
	if err == nil {
		s.log.Info("vault: member invited", "org", orgID, "member", id, "by", userID)
	}
	return id, err
}

// setGrants replaces the collections a member is given.
func setGrants(ctx context.Context, tx *sql.Tx, orgID, memberID string, grants []CollectionGrant) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM vault_collection_members WHERE member_id = ?`, memberID); err != nil {
		return err
	}
	for _, g := range grants {
		res, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO vault_collection_members (collection_id, member_id, read_only, hide_passwords)
			SELECT id, ?, ?, ? FROM vault_collections WHERE id = ? AND org_id = ?`, memberID, g.ReadOnly, g.HidePasswords, g.ID, orgID)
		if err := mustChange(res, err); err != nil {
			return err
		}
	}
	return nil
}

// UpdateMember changes a member's role and collections.
func (s *Service) UpdateMember(ctx context.Context, userID, orgID, memberID string, role int, grants []CollectionGrant) error {
	if role < roleOwner || role > roleUser {
		return ErrOrgForbidden
	}
	var affected string
	err := s.orgTx(ctx, userID, orgID, roleAdmin, func(tx *sql.Tx, me membership) error {
		cur, err := s.member(ctx, tx, orgID, memberID)
		if err != nil {
			return err
		}
		if me.Role > roleOwner && (cur.Role == roleOwner || role == roleOwner) {
			return ErrOrgForbidden
		}
		if cur.Role == roleOwner && role != roleOwner {
			if err := s.keepOwner(ctx, tx, orgID, memberID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE vault_org_members SET role = ? WHERE id = ?`, role, memberID); err != nil {
			return err
		}
		affected = cur.UserID
		return setGrants(ctx, tx, orgID, memberID, grants)
	})
	if err == nil {
		s.pushOrgChange(affected)
	}
	return err
}

type memberRow struct {
	UserID       string
	Role, Status int
}

func (s *Service) member(ctx context.Context, q querier, orgID, memberID string) (memberRow, error) {
	var m memberRow
	err := q.QueryRowContext(ctx, `SELECT user_id, role, status FROM vault_org_members WHERE id = ? AND org_id = ?`,
		memberID, orgID).Scan(&m.UserID, &m.Role, &m.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return m, errOrgNotFound
	}
	return m, err
}

// keepOwner fails if memberID is the organization's last accepted owner.
func (s *Service) keepOwner(ctx context.Context, q querier, orgID, memberID string) error {
	var others int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM vault_org_members WHERE org_id = ? AND role = 0 AND status = 2 AND id <> ?`,
		orgID, memberID).Scan(&others); err != nil {
		return err
	}
	if others == 0 {
		return ErrLastOwner
	}
	return nil
}

// RemoveMember takes someone out (or withdraws their invitation). Shared
// items stay with the organization.
func (s *Service) RemoveMember(ctx context.Context, userID, orgID, memberID string) error {
	var affected string
	err := s.orgTx(ctx, userID, orgID, roleAdmin, func(tx *sql.Tx, me membership) error {
		cur, err := s.member(ctx, tx, orgID, memberID)
		if err != nil {
			return err
		}
		if cur.Role == roleOwner {
			if me.Role > roleOwner {
				return ErrOrgForbidden
			}
			if err := s.keepOwner(ctx, tx, orgID, memberID); err != nil {
				return err
			}
		}
		affected = cur.UserID
		_, err = tx.ExecContext(ctx, `DELETE FROM vault_org_members WHERE id = ?`, memberID)
		return err
	})
	if err == nil {
		s.log.Info("vault: member removed", "org", orgID, "member", memberID, "by", userID)
		s.pushOrgChange(affected)
	}
	return err
}

// AcceptOrg accepts an invitation: the key was wrapped for the user when
// they were added, so they are in at once.
func (s *Service) AcceptOrg(ctx context.Context, userID, orgID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE vault_org_members SET status = 2 WHERE org_id = ? AND user_id = ? AND status = 0`, orgID, userID)
	if n, _ := res.RowsAffected(); err == nil && n == 0 {
		return errOrgNotFound
	}
	if err != nil {
		return err
	}
	if err := s.touchOrg(ctx, tx, orgID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.pushOrgChange(userID)
	return nil
}

// LeaveOrg takes the user out of an organization, or declines its
// invitation. The last owner can't leave.
func (s *Service) LeaveOrg(ctx context.Context, userID, orgID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id string
	var role int
	err = tx.QueryRowContext(ctx, `SELECT id, role FROM vault_org_members WHERE org_id = ? AND user_id = ?`, orgID, userID).Scan(&id, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return errOrgNotFound
	}
	if err != nil {
		return err
	}
	if role == roleOwner {
		if err := s.keepOwner(ctx, tx, orgID, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM vault_org_members WHERE id = ?`, id); err != nil {
		return err
	}
	if err := s.touch(ctx, tx, userID); err != nil {
		return err
	}
	if err := s.touchOrg(ctx, tx, orgID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.pushOrgChange(userID)
	return nil
}

// CreateCollection adds a collection (owners and admins); its name is
// encrypted with the organization key.
func (s *Service) CreateCollection(ctx context.Context, userID, orgID, name string) (string, error) {
	if !encString(name, 2000) {
		return "", ErrInvalidVaultKey
	}
	id := newID()
	var members []string
	err := s.orgTx(ctx, userID, orgID, roleAdmin, func(tx *sql.Tx, _ membership) (err error) {
		now := s.now().UnixMilli()
		if _, err = tx.ExecContext(ctx, `INSERT INTO vault_collections (id, org_id, name, created_ms, revision_ms) VALUES (?, ?, ?, ?, ?)`,
			id, orgID, name, now, now); err != nil {
			return err
		}
		members, err = s.orgMembers(ctx, tx, orgID)
		return err
	})
	if err == nil {
		s.pushOrgChange(members...)
	}
	return id, err
}

// RenameCollection sets a collection's (encrypted) name.
func (s *Service) RenameCollection(ctx context.Context, userID, orgID, collID, name string) error {
	if !encString(name, 2000) {
		return ErrInvalidVaultKey
	}
	var members []string
	err := s.orgTx(ctx, userID, orgID, roleAdmin, func(tx *sql.Tx, _ membership) (err error) {
		res, err := tx.ExecContext(ctx, `UPDATE vault_collections SET name = ?, revision_ms = ? WHERE id = ? AND org_id = ?`,
			name, s.now().UnixMilli(), collID, orgID)
		if err := mustChange(res, err); err != nil {
			return err
		}
		members, err = s.orgMembers(ctx, tx, orgID)
		return err
	})
	if err == nil {
		s.pushOrgChange(members...)
	}
	return err
}

// DeleteCollection deletes a collection. Its items stay in the
// organization (in their other collections, or with none: then only owners
// and admins see them).
func (s *Service) DeleteCollection(ctx context.Context, userID, orgID, collID string) error {
	var members []string
	err := s.orgTx(ctx, userID, orgID, roleAdmin, func(tx *sql.Tx, _ membership) (err error) {
		if _, err := tx.ExecContext(ctx, `UPDATE vault_ciphers SET revision_ms = ? WHERE id IN
			(SELECT cipher_id FROM vault_cipher_collections WHERE collection_id = ?)`, s.now().UnixMilli(), collID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM vault_collections WHERE id = ? AND org_id = ?`, collID, orgID)
		if err := mustChange(res, err); err != nil {
			return err
		}
		members, err = s.orgMembers(ctx, tx, orgID)
		return err
	})
	if err == nil {
		s.pushOrgChange(members...)
	}
	return err
}

// OrgKeys is what the browser needs to work with shared vaults: the user's
// key pair (the private key wrapped by the user key).
type OrgKeys struct {
	UserKey    string
	PublicKey  string
	PrivateKey string
}

// UnlockKeys returns the user's wrapped keys once the browser proves it
// knows the master password.
func (s *Service) UnlockKeys(ctx context.Context, userID, hash string) (OrgKeys, error) {
	a, err := s.checkMasterPassword(ctx, userID, hash)
	if err != nil {
		return OrgKeys{}, err
	}
	return OrgKeys{UserKey: a.UserKey, PublicKey: a.PublicKey, PrivateKey: a.PrivateKey}, nil
}

// rsaWrapped checks the shape of a key encrypted with RSA-OAEP for a
// member ("4.<base64>", a 2048- to 4096-bit modulus).
func rsaWrapped(s string) bool {
	b64, ok := strings.CutPrefix(s, "4.")
	if !ok {
		return false
	}
	b, err := base64.StdEncoding.DecodeString(b64)
	return err == nil && slices.Contains([]int{256, 384, 512}, len(b))
}

func rsaPublicKey(s string) bool {
	der, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return false
	}
	k, err := x509.ParsePKIXPublicKey(der)
	pk, ok := k.(*rsa.PublicKey)
	return err == nil && ok && pk.N.BitLen() >= 2048
}

// encString checks the shape of an AES-CBC + HMAC encrypted string
// ("2.<iv>|<ciphertext>|<mac>").
func encString(s string, max int) bool {
	rest, ok := strings.CutPrefix(s, "2.")
	parts := strings.Split(rest, "|")
	if !ok || len(s) > max || len(parts) != 3 {
		return false
	}
	iv, e1 := base64.StdEncoding.DecodeString(parts[0])
	ct, e2 := base64.StdEncoding.DecodeString(parts[1])
	mac, e3 := base64.StdEncoding.DecodeString(parts[2])
	return e1 == nil && e2 == nil && e3 == nil && len(iv) == 16 && len(ct) > 0 && len(ct)%16 == 0 && len(mac) == 32
}
