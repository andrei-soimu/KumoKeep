package vault

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
)

// Shared vaults ("organizations" in the apps). Each has its own key, which
// the browser makes and wraps for every member with their public key, so
// the server never holds it in the clear. Items belong to an organization
// and sit in collections: owners and admins see every collection, members
// with the user role the ones they are given (read-only and hidden
// passwords per collection). Setting up organizations, members and
// collections happens on KumoKeep's Passwords page (orgweb.go); the apps
// use them: list, share items into them, edit, move between collections,
// leave.

const (
	roleOwner = 0
	roleAdmin = 1
	roleUser  = 2

	statusInvited   = 0
	statusConfirmed = 2
)

type membership struct {
	ID, OrgID, OrgName, Key string
	Role, Status            int
}

type collAccess struct{ ReadOnly, HidePasswords bool }

// acl is what a user may see and change in shared vaults.
type acl struct {
	userID string
	orgs   map[string]membership // accepted memberships, by organization
	colls  map[string]collAccess // collections given to the user (user role)
}

func (s *Service) loadACL(ctx context.Context, q querier, userID string) (*acl, error) {
	a := &acl{userID: userID, orgs: map[string]membership{}, colls: map[string]collAccess{}}
	ms, err := s.memberships(ctx, q, userID, true)
	if err != nil {
		return nil, err
	}
	for _, m := range ms {
		a.orgs[m.OrgID] = m
	}
	if len(ms) == 0 {
		return a, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT cm.collection_id, cm.read_only, cm.hide_passwords FROM vault_collection_members cm
		JOIN vault_org_members m ON m.id = cm.member_id WHERE m.user_id = ? AND m.status = 2`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var ca collAccess
		if err := rows.Scan(&id, &ca.ReadOnly, &ca.HidePasswords); err != nil {
			return nil, err
		}
		a.colls[id] = ca
	}
	return a, rows.Err()
}

// memberships lists a user's organizations (accepted only, or with
// pending invitations too).
func (s *Service) memberships(ctx context.Context, q querier, userID string, acceptedOnly bool) ([]membership, error) {
	query := `SELECT m.id, m.org_id, o.name, m.key, m.role, m.status FROM vault_org_members m
		JOIN vault_orgs o ON o.id = m.org_id WHERE m.user_id = ?`
	if acceptedOnly {
		query += ` AND m.status = 2`
	}
	rows, err := q.QueryContext(ctx, query+` ORDER BY o.name, o.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []membership
	for rows.Next() {
		var m membership
		if err := rows.Scan(&m.ID, &m.OrgID, &m.OrgName, &m.Key, &m.Role, &m.Status); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (a *acl) admin(orgID string) bool {
	m, ok := a.orgs[orgID]
	return ok && m.Role <= roleAdmin
}

// apply sets what the user may do with c (c.Collections must be loaded),
// and reports whether they see it at all.
func (a *acl) apply(c *cipher) bool {
	if !c.OrgID.Valid {
		c.Edit, c.ViewPassword = true, true
		return c.UserID.String == a.userID
	}
	if a.admin(c.OrgID.String) {
		c.Edit, c.ViewPassword, c.CollectionIDs = true, true, c.Collections
		return true
	}
	if _, ok := a.orgs[c.OrgID.String]; !ok {
		return false
	}
	c.CollectionIDs = nil
	for _, id := range c.Collections {
		if ca, ok := a.colls[id]; ok {
			c.CollectionIDs = append(c.CollectionIDs, id)
			c.Edit = c.Edit || !ca.ReadOnly
			c.ViewPassword = c.ViewPassword || !ca.HidePasswords
		}
	}
	return len(c.CollectionIDs) > 0
}

// writable reports whether the user may put items in a collection.
func (a *acl) writable(orgID, collID string) bool {
	if a.admin(orgID) {
		return true
	}
	ca, ok := a.colls[collID]
	return ok && !ca.ReadOnly
}

var errNoCollection = badRequest("Choose at least one collection you can edit.")

// checkCollections checks the user may put an item in all of ids, of org.
func (s *Service) checkCollections(ctx context.Context, tx *sql.Tx, userID, orgID string, ids []string) error {
	if len(ids) == 0 || len(ids) > 1000 {
		return errNoCollection
	}
	a, err := s.loadACL(ctx, tx, userID)
	if err != nil {
		return err
	}
	if _, ok := a.orgs[orgID]; !ok {
		return errNotFound
	}
	for _, id := range ids {
		var org string
		err := tx.QueryRowContext(ctx, `SELECT org_id FROM vault_collections WHERE id = ?`, id).Scan(&org)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if org != orgID || !a.writable(orgID, id) {
			return errNoCollection
		}
	}
	return nil
}

func setCollections(ctx context.Context, tx *sql.Tx, cipherID string, ids []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM vault_cipher_collections WHERE cipher_id = ?`, cipherID); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO vault_cipher_collections (cipher_id, collection_id) VALUES (?, ?)`,
			cipherID, id); err != nil {
			return err
		}
	}
	return nil
}

// touchOrg marks every member's vault changed, so their apps sync.
func (s *Service) touchOrg(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, orgID string) error {
	_, err := q.ExecContext(ctx, `UPDATE vault_accounts SET revision_ms = ? WHERE user_id IN
		(SELECT user_id FROM vault_org_members WHERE org_id = ? AND status = 2)`, s.now().UnixMilli(), orgID)
	return err
}

// cipherUsers lists who sees an item: its owner, or the organization's
// owners and admins and the members given one of its collections.
func (s *Service) cipherUsers(ctx context.Context, q querier, cipherID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT user_id FROM vault_ciphers WHERE id = ?1 AND user_id IS NOT NULL
		UNION SELECT m.user_id FROM vault_ciphers c JOIN vault_org_members m ON m.org_id = c.org_id AND m.status = 2
		WHERE c.id = ?1 AND (m.role <= 1 OR EXISTS (SELECT 1 FROM vault_collection_members cm
			JOIN vault_cipher_collections cc ON cc.collection_id = cm.collection_id
			WHERE cm.member_id = m.id AND cc.cipher_id = ?1))`, cipherID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// pushItem tells the apps of everyone who sees an item about a change.
// For shared items the payload has no user, as the apps skip messages
// meant for another account.
func (s *Service) pushItem(au authed, t updateType, id, orgID string, users []string) {
	userID, org := any(au.Account.UserID), any(nil)
	if orgID != "" {
		userID, org = nil, orgID
	}
	msg := invocation(au.Device.Identifier, t, mp{
		{"Id", id}, {"UserId", userID}, {"OrganizationId", org}, {"CollectionIds", nil}, {"RevisionDate", s.now()},
	})
	for _, u := range users {
		s.hub.send(u, "", msg)
	}
}

// pushOrgChange has the apps of the given users sync everything, keys
// included (membership or collection access changed).
func (s *Service) pushOrgChange(users ...string) {
	for _, u := range users {
		s.pushUser(u, "", syncOrgKeys)
	}
}

// orgMembers lists the accepted members of an organization.
func (s *Service) orgMembers(ctx context.Context, q querier, orgID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT user_id FROM vault_org_members WHERE org_id = ? AND status = 2`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// profileOrgJSON is a membership as the apps read it in the profile.
func profileOrgJSON(m membership, userID string) map[string]any {
	var key any
	if m.Key != "" {
		key = m.Key
	}
	return map[string]any{
		"id": m.OrgID, "name": m.OrgName, "identifier": nil, "organizationUserId": m.ID, "userId": userID,
		"key": key, "status": m.Status, "type": m.Role, "enabled": true, "object": "profileOrganization",
		"seats": nil, "maxCollections": nil, "maxStorageGb": 32767, "usersGetPremium": true, "use2fa": true,
		"useDirectory": false, "useEvents": false, "useGroups": false, "useTotp": true, "useScim": false,
		"usePolicies": false, "useApi": false, "selfHost": true, "hasPublicAndPrivateKeys": true,
		"resetPasswordEnrolled": false, "useResetPassword": false, "ssoBound": false, "useSso": false,
		"ssoEnabled": false, "useKeyConnector": false, "keyConnectorEnabled": false, "keyConnectorUrl": nil,
		"useSecretsManager": false, "usePasswordManager": true, "useCustomPermissions": false,
		"useActivateAutofillPolicy": false, "useAdminSponsoredFamilies": false, "useRiskInsights": false,
		"useDisableSMAdsForUsers": true, "useInviteLinks": false, "useMyItems": false,
		"useOrganizationDomains": false, "usePam": false, "usePhishingBlocker": false,
		"useAutomaticUserConfirmation": false, "providerId": nil, "providerName": nil, "providerType": nil,
		"familySponsorshipFriendlyName": nil, "familySponsorshipAvailable": false, "isAdminInitiated": false,
		"productTierType": 3, "familySponsorshipLastSyncDate": nil, "familySponsorshipValidUntil": nil,
		"familySponsorshipToDelete": nil, "accessSecretsManager": false, "accessPam": false,
		"limitCollectionCreation": true, "limitCollectionDeletion": true, "limitItemDeletion": false,
		"allowAdminAccessToAllCollectionItems": true, "userIsClaimedByOrganization": false,
		"permissions": map[string]any{
			"accessEventLogs": false, "accessImportExport": false, "accessReports": false,
			"createNewCollections": false, "editAnyCollection": false, "deleteAnyCollection": false,
			"manageGroups": false, "managePolicies": false, "manageSso": false, "manageUsers": false,
			"manageResetPassword": false, "manageScim": false,
		},
	}
}

func (s *Service) profileOrgs(ctx context.Context, userID string) ([]any, error) {
	ms, err := s.memberships(ctx, s.db, userID, true)
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, m := range ms {
		out = append(out, profileOrgJSON(m, userID))
	}
	return out, nil
}

// collectionsFor lists the collections a user sees, as the apps read them.
func (s *Service) collectionsFor(ctx context.Context, userID string) ([]any, error) {
	a, err := s.loadACL(ctx, s.db, userID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.org_id, c.name FROM vault_collections c
		JOIN vault_org_members m ON m.org_id = c.org_id AND m.user_id = ? AND m.status = 2 ORDER BY c.created_ms`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []any{}
	for rows.Next() {
		var id, org, name string
		if err := rows.Scan(&id, &org, &name); err != nil {
			return nil, err
		}
		ca, given := a.colls[id]
		admin := a.admin(org)
		if !admin && !given {
			continue
		}
		if admin {
			ca = collAccess{}
		}
		out = append(out, map[string]any{
			"id": id, "organizationId": org, "name": name, "externalId": nil, "type": 0,
			"readOnly": ca.ReadOnly, "hidePasswords": ca.HidePasswords, "manage": admin,
			"defaultUserCollectionEmail": nil, "object": "collectionDetails",
		})
	}
	return out, rows.Err()
}

func (s *Service) handleCollections(w http.ResponseWriter, r *http.Request, au authed) {
	cs, err := s.collectionsFor(r.Context(), au.Account.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list(cs))
}

// handleShare moves a personal item into an organization, re-encrypted by
// the app with the organization's key.
func (s *Service) handleShare(w http.ResponseWriter, r *http.Request, au authed) {
	in, err := s.readCipher(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	id := r.PathValue("id")
	var others []string
	err = s.inTx(r.Context(), au.Account.UserID, func(tx *sql.Tx) (err error) {
		others, err = s.share(r.Context(), tx, au.Account.UserID, id, in)
		return err
	})
	if err == nil {
		s.pushShared(au, id, in.OrgID, others)
	}
	s.respondCipher(w, r, au, id, err)
}

// handleShareMany shares several items into the same collections.
func (s *Service) handleShareMany(w http.ResponseWriter, r *http.Request, au authed) {
	var req struct {
		Ciphers     []map[string]json.RawMessage `json:"ciphers"`
		Collections []string                     `json:"collectionIds"`
	}
	if err := decode(r, maxImportBody, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(req.Ciphers) == 0 || len(req.Ciphers) > 1000 {
		s.fail(w, r, badRequest("Choose between 1 and 1,000 items to share."))
		return
	}
	type shared struct {
		id, org string
		others  []string
	}
	var done []shared
	err := s.inTx(r.Context(), au.Account.UserID, func(tx *sql.Tx) error {
		for _, raw := range req.Ciphers {
			in, err := parseCipher(raw)
			if err != nil {
				return err
			}
			var id string
			json.Unmarshal(raw["id"], &id)
			in.Collections = req.Collections
			others, err := s.share(r.Context(), tx, au.Account.UserID, id, in)
			if err != nil {
				return err
			}
			done = append(done, shared{id, in.OrgID, others})
		}
		return nil
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var out []any
	for _, d := range done {
		s.pushShared(au, d.id, d.org, d.others)
		if c, err := s.cipherByID(r.Context(), s.db, au.Account.UserID, d.id); err == nil {
			out = append(out, c.json())
		}
	}
	writeJSON(w, http.StatusOK, list(out))
}

// share moves one item; it returns the other members who now see it.
func (s *Service) share(ctx context.Context, tx *sql.Tx, userID, id string, in cipherInput) ([]string, error) {
	cur, err := s.cipherFor(ctx, tx, userID, id, true)
	if err != nil {
		return nil, err
	}
	if cur.OrgID.Valid {
		return nil, badRequest("This item is already shared.")
	}
	if in.OrgID == "" {
		return nil, badRequest("Choose an organization to share with.")
	}
	if err := s.checkCollections(ctx, tx, userID, in.OrgID, in.Collections); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE vault_ciphers SET user_id = NULL, org_id = ? WHERE id = ?`, in.OrgID, id); err != nil {
		return nil, err
	}
	if err := setCollections(ctx, tx, id, in.Collections); err != nil {
		return nil, err
	}
	cur.OrgID = sql.NullString{String: in.OrgID, Valid: true}
	if err := s.writeCipher(ctx, tx, userID, cur, in); err != nil {
		return nil, err
	}
	users, err := s.cipherUsers(ctx, tx, id)
	return slices.DeleteFunc(users, func(u string) bool { return u == userID }), err
}

// pushShared: the sharer's apps update their copy, the others get a new item.
func (s *Service) pushShared(au authed, id, orgID string, others []string) {
	s.pushItem(au, syncCipherUpdate, id, orgID, []string{au.Account.UserID})
	s.pushItem(au, syncCipherCreate, id, orgID, others)
}

// handleCipherCollections changes a shared item's collections. Members
// with the user role change only the collections they can edit; the
// others stay.
func (s *Service) handleCipherCollections(v2 bool) func(http.ResponseWriter, *http.Request, authed) {
	return func(w http.ResponseWriter, r *http.Request, au authed) {
		var req struct {
			CollectionIDs   []string `json:"collectionIds"`
			SharedFolderIDs []string `json:"sharedFolderIds"`
		}
		if err := decode(r, maxBody, &req); err != nil {
			s.fail(w, r, err)
			return
		}
		ids := req.CollectionIDs
		if ids == nil {
			ids = req.SharedFolderIDs
		}
		id, userID := r.PathValue("id"), au.Account.UserID
		var before, after []string
		var org string
		err := s.inTx(r.Context(), userID, func(tx *sql.Tx) error {
			c, err := s.cipherFor(r.Context(), tx, userID, id, true)
			if err != nil {
				return err
			}
			if !c.OrgID.Valid {
				return badRequest("Only shared items are in collections.")
			}
			org = c.OrgID.String
			a, err := s.loadACL(r.Context(), tx, userID)
			if err != nil {
				return err
			}
			var keep, add []string
			for _, cid := range c.Collections {
				if !a.writable(org, cid) {
					keep = append(keep, cid)
				}
			}
			for _, cid := range ids {
				if !slices.Contains(keep, cid) {
					add = append(add, cid)
				}
			}
			if len(add) > 0 {
				if err := s.checkCollections(r.Context(), tx, userID, org, add); err != nil {
					return err
				}
			}
			if len(keep)+len(add) == 0 {
				return errNoCollection
			}
			if before, err = s.cipherUsers(r.Context(), tx, id); err != nil {
				return err
			}
			if err := setCollections(r.Context(), tx, id, append(keep, add...)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(r.Context(), `UPDATE vault_ciphers SET revision_ms = ? WHERE id = ?`, s.now().UnixMilli(), id); err != nil {
				return err
			}
			if after, err = s.cipherUsers(r.Context(), tx, id); err != nil {
				return err
			}
			return s.touchOrg(r.Context(), tx, org)
		})
		if err != nil {
			s.fail(w, r, err)
			return
		}
		// Who gained or lost the item syncs; the rest just refresh it.
		var stay []string
		for _, u := range after {
			if slices.Contains(before, u) {
				stay = append(stay, u)
			} else {
				s.pushUser(u, au.Device.Identifier, syncCiphers)
			}
		}
		for _, u := range before {
			if !slices.Contains(after, u) {
				s.pushUser(u, au.Device.Identifier, syncCiphers)
			}
		}
		s.pushItem(au, syncCipherUpdate, id, org, stay)
		c, err := s.cipherByID(r.Context(), s.db, userID, id)
		if err != nil {
			// The user moved it out of their own reach.
			if v2 {
				writeJSON(w, http.StatusOK, map[string]any{"object": "optionalCipherDetails", "unavailable": true, "cipher": nil})
			} else {
				writeJSON(w, http.StatusOK, map[string]any{})
			}
			return
		}
		j := c.json()
		j["sharedFolderIds"] = j["collectionIds"]
		if v2 {
			writeJSON(w, http.StatusOK, map[string]any{"object": "optionalCipherDetails", "unavailable": false, "cipher": j})
			return
		}
		writeJSON(w, http.StatusOK, j)
	}
}

// handleLeave takes the user out of an organization (from an app).
func (s *Service) handleLeave(w http.ResponseWriter, r *http.Request, au authed) {
	if err := s.LeaveOrg(r.Context(), au.Account.UserID, r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// handleOrg answers an app asking about one of the user's organizations.
func (s *Service) handleOrg(w http.ResponseWriter, r *http.Request, au authed) {
	ms, err := s.memberships(r.Context(), s.db, au.Account.UserID, true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, m := range ms {
		if m.OrgID == r.PathValue("id") {
			j := profileOrgJSON(m, au.Account.UserID)
			j["object"] = "organization"
			writeJSON(w, http.StatusOK, j)
			return
		}
	}
	s.fail(w, r, errNotFound)
}

// handleOrgKeys gives a member the organization's public key (the apps
// fetch it, e.g. for exports).
func (s *Service) handleOrgKeys(w http.ResponseWriter, r *http.Request, au authed) {
	var pub, priv string
	err := s.db.QueryRowContext(r.Context(), `SELECT o.public_key, o.private_key FROM vault_orgs o
		JOIN vault_org_members m ON m.org_id = o.id AND m.user_id = ? AND m.status = 2 WHERE o.id = ?`,
		au.Account.UserID, r.PathValue("id")).Scan(&pub, &priv)
	if err == sql.ErrNoRows {
		err = errNotFound
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"publicKey": pub, "privateKey": priv, "object": "organizationKeys"})
}
