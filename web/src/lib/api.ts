// Minimal client for the KumoKeep API (see api/openapi.yaml).

import type { MasterPasswordChange, VaultKdf } from './vaultcrypto';

export type Locale = 'en' | 'it';

export type User = {
	id: string;
	username: string;
	email: string;
	role: 'admin' | 'user';
	locale: Locale;
	created_at: string;
	/** Two-step sign-in is on (an authenticator app or a passkey). */
	two_step: boolean;
};

export type TwoStepMethod = 'totp' | 'passkey' | 'recovery_code';

/** A sign-in waiting for its second step; see POST /auth/login. */
export type PendingSignIn = { token: string; methods: TwoStepMethod[]; expires_at: string };

export type LoginResult = User | { second_step: PendingSignIn };

export type Passkey = {
	id: string;
	name: string;
	/** Backed up by a password manager or the platform, so it's on the user's other devices too. */
	synced: boolean;
	created_at: string;
	last_used_at: string | null;
};

export type TwoStepStatus = {
	enabled: boolean;
	totp: boolean;
	passkeys: Passkey[];
	recovery_codes_left: number;
};

/** Groups of activity events, for filtering. */
export type ActivityCategory = 'sign_in' | 'two_step' | 'devices' | 'sharing' | 'vault' | 'accounts' | 'problems';

/** One audit-log event. `detail` depends on the event (a device or passkey name, a sign-in method...). */
export type ActivityEvent = {
	id: number;
	event: string;
	ip: string;
	user_agent: string;
	detail: Record<string, unknown>;
	created_at: string;
	/** Administrators' list only: who it was about; absent for sign-ins with an unknown username. */
	user?: { id: string; username: string };
};

/** A page of activity, newest first; pass `next` as `before` for the following page. */
export type ActivityPage = { events: ActivityEvent[]; next: number | null };

export type ActivityQuery = { category?: ActivityCategory | ''; before?: number; limit?: number; user?: string };

const activityQuery = (q: ActivityQuery) => {
	const p = new URLSearchParams();
	for (const [k, v] of Object.entries(q)) if (v) p.set(k, String(v));
	const s = p.toString();
	return s ? `?${s}` : '';
};

/** A new authenticator secret waiting for its first code. */
export type TotpSetup = {
	/** Base32 key, for typing into an authenticator app. */
	secret: string;
	/** otpauth:// URI, as in the QR code. */
	uri: string;
	expires_at: string;
	/** QR code: size × size modules, row by row, "1" dark. */
	qr: { size: number; modules: string };
};

/** WebAuthn options from the server, as JSON (`{ publicKey: … }`). */
export type PasskeyCeremony = { token: string; options: { publicKey: Record<string, unknown> } };

/** Error codes from the API (ErrorCode in api/openapi.yaml), plus client-side ones. */
export type ErrorCode =
	| 'bad_request'
	| 'password_too_short'
	| 'password_too_long'
	| 'invalid_username'
	| 'invalid_email'
	| 'invalid_role'
	| 'invalid_locale'
	| 'invite_email_mismatch'
	| 'invalid_credentials'
	| 'unauthenticated'
	| 'forbidden'
	| 'invalid_invite'
	| 'not_found'
	| 'username_taken'
	| 'email_taken'
	| 'too_large'
	| 'unsupported_media_type'
	| 'rate_limited'
	| 'internal'
	| 'invalid_name'
	| 'name_taken'
	| 'not_a_directory'
	| 'not_a_file'
	| 'invalid_move'
	| 'root_readonly'
	| 'version_conflict'
	| 'quota_exceeded'
	| 'upload_too_large'
	| 'upload_offset_mismatch'
	| 'upload_busy'
	| 'checksum_mismatch'
	| 'invalid_upload'
	| 'invalid_cursor'
	| 'cursor_expired'
	| 'invalid_redirect_uri'
	| 'invalid_scope'
	| 'invalid_code_challenge'
	| 'invalid_device_name'
	| 'invalid_device_kind'
	| 'invalid_grant'
	| 'insufficient_scope'
	| 'invalid_app_password_name'
	| 'too_many_app_passwords'
	| 'share_expired'
	| 'share_password_required'
	| 'wrong_share_password'
	| 'wrong_master_password'
	| 'vault_forbidden'
	| 'vault_last_owner'
	| 'vault_member_exists'
	| 'vault_no_account'
	| 'wrong_two_factor_code'
	| 'two_factor_setup_expired'
	| 'invalid_share_password'
	| 'invalid_expiry'
	| 'too_many_shares'
	| 'not_a_note'
	| 'not_an_image'
	| 'note_too_large'
	| 'invalid_title'
	| 'invalid_notebook'
	| 'not_a_photo'
	| 'thumbnail_pending'
	| 'invalid_album_name'
	| 'too_many_albums'
	| 'wrong_password'
	| 'login_expired'
	| 'wrong_two_step_code'
	| 'passkey_failed'
	| 'too_many_passkeys'
	| 'invalid_passkey_name'
	| 'unknown_user'
	| 'invalid_category'
	| 'invalid_page'
	| 'passkey_cancelled' // client-side: the browser's passkey prompt was closed
	| 'passkey_unsupported' // client-side: this browser can't use passkeys
	| 'network' // client-side: the server couldn't be reached
	| 'unknown'; // client-side: a code this client doesn't know yet

export type ErrorParams = Record<string, string | number>;

export type DeviceKind = 'desktop' | 'mobile' | 'cli';

export type Device = {
	id: string;
	name: string;
	kind: DeviceKind;
	scopes: string[];
	created_at: string;
	last_seen_at: string;
	last_ip: string;
};

/** The approval page's request; see POST /devices/authorize in api/openapi.yaml. */
export type DeviceAuthorization = {
	device_name: string;
	device_kind: string;
	scopes: string[];
	redirect_uri: string;
	code_challenge: string;
	code_challenge_method: string;
	state: string;
	approve: boolean;
};

export type FileNode = {
	id: string;
	parent_id: string | null;
	name: string;
	kind: 'file' | 'dir';
	path: string;
	size: number;
	sha256?: string;
	mime?: string;
	mtime_ms: number;
	version: number;
	created_at: string;
	updated_at: string;
	trashed_at?: string;
};

export type TrashItem = FileNode & { original_path: string; trashed_at: string };

export type AppPassword = {
	id: string;
	name: string;
	created_at: string;
	last_used_at: string | null;
	last_ip?: string;
};

/** Returned once, on creation: the password itself is never shown again. */
export type CreatedAppPassword = {
	app_password: AppPassword;
	password: string;
	username: string;
	webdav_url: string;
};

export type Share = {
	id: string;
	/** A file or folder link. */
	node_id: string | null;
	/** An album link. */
	album_id: string | null;
	url: string;
	name: string;
	kind: 'file' | 'dir' | 'album';
	/** Empty for an album. */
	path: string;
	has_password: boolean;
	expires_at: string | null;
	created_at: string;
	downloads: number;
	last_accessed_at: string | null;
	/** False while the item is in the trash or after the link expired. */
	available: boolean;
};

/** A file or folder as a share visitor sees it; path is relative to the share. */
export type PublicNode = {
	name: string;
	kind: 'file' | 'dir';
	path: string;
	size: number;
	mime?: string;
	mtime_ms: number;
};

/** An album as a share visitor sees it. */
export type PublicAlbum = { name: string; kind: 'album'; path: '/'; count: number; sort: AlbumSort };

export type PublicShareInfo = {
	password_required: boolean;
	expires_at: string | null;
	/** Absent until a password-protected link is unlocked. */
	item?: PublicNode | PublicAlbum;
};

/** A photo in a shared album: no path, place or camera. */
export type PublicPhoto = Pick<
	Photo,
	'id' | 'name' | 'kind' | 'mime' | 'size' | 'taken_at' | 'width' | 'height' | 'duration_ms' | 'state' | 'thumb_version'
>;

export type Usage = { used_bytes: number; quota_bytes: number | null };

/** A note: a Markdown file under /Notes. Paths are relative to /Notes. */
export type Note = {
	id: string;
	path: string;
	notebook: string;
	title: string;
	tags: string[];
	snippet: string;
	size: number;
	mtime_ms: number;
	version: number;
	/** Search results only: the matching text, hits marked. */
	match?: { text: string; hit?: boolean }[];
	/** Read or saved notes only: its links that point to a note (see lib/notelinks.ts). */
	links?: { key: string; id: string; title: string }[];
};

/** A photo or video under /Photos. */
export type Photo = {
	id: string;
	path: string;
	name: string;
	kind: 'image' | 'video';
	mime: string;
	size: number;
	version: number;
	/** Wall-clock time taken, no time zone: "2026-12-01T14:03:00". */
	taken_at: string;
	width: number;
	height: number;
	duration_ms?: number;
	camera?: string;
	latitude?: number;
	longitude?: number;
	state: 'pending' | 'ready' | 'failed';
	/** 0 while there's no thumbnail. */
	thumb_version: number;
	/** Single photo only: the albums it's in. */
	albums?: string[];
};

export type Album = {
	id: string;
	name: string;
	count: number;
	cover_id: string | null;
	/** added: in the order added, the first first; taken: newest first. */
	sort: AlbumSort;
	created_at: string;
	updated_at: string;
};

export type AlbumSort = 'added' | 'taken';

export type VaultStatus = {
	enabled: boolean;
	/** The address to enter in a Bitwarden app as the self-hosted server. */
	server_url: string;
	/** Until when an app may create the vault account, if allowed. */
	registration_open: string | null;
	email?: string;
	created_at?: string;
	items?: number;
	folders?: number;
	devices?: { id: string; name: string; type: string; created_at: string; last_seen_at: string }[];
	/** How the apps derive keys from the master password (0 PBKDF2, 1 Argon2id). */
	kdf?: VaultKdf;
	/** Two-step login (authenticator codes) is on. */
	two_factor?: boolean;
	/** Space attachments take, counted in the storage quota. */
	attachment_bytes?: number;
};

/** 0 owner, 1 admin, 2 user. */
export type VaultOrgRole = 0 | 1 | 2;

export type VaultCollectionGrant = { id: string; read_only: boolean; hide_passwords: boolean };

export type VaultOrg = {
	id: string;
	name: string;
	role: VaultOrgRole;
	/** 0 invited, 2 member. */
	status: 0 | 2;
	/** The organization key, wrapped with the user's public key. */
	key: string;
	/** Collections the user sees; names are encrypted with the organization key. */
	collections: { id: string; name: string; items: number }[];
	/** For owners and admins. */
	members: {
		id: string;
		user_id: string;
		name: string;
		email: string;
		role: VaultOrgRole;
		status: 0 | 2;
		collections: VaultCollectionGrant[];
	}[];
};

export type VaultTwoFactorSetup = {
	/** Base32 key, for typing into an authenticator app. */
	secret: string;
	/** otpauth:// URI, as in the QR code. */
	uri: string;
	expires_at: string;
	/** QR code: size × size modules, row by row, "1" dark. */
	qr: { size: number; modules: string };
};

export type NotesOverview = {
	/** The Notes folder, null until the first note or notebook. */
	folder_id: string | null;
	total: number;
	notebooks: { path: string; count: number }[];
	tags: { name: string; count: number }[];
};

export class ApiError extends Error {
	constructor(
		public status: number,
		public code: ErrorCode,
		public field?: string,
		public params: ErrorParams = {}
	) {
		super(code);
	}
}

/** Turns a non-2xx API response into an ApiError. */
export async function errorFromResponse(res: { status: number; json(): Promise<any> }): Promise<ApiError> {
	const data = await res.json().catch(() => ({}));
	return new ApiError(res.status, data.error ?? 'unknown', data.field, data.params ?? {});
}

async function request<T>(
	method: string,
	path: string,
	body?: unknown,
	headers: Record<string, string> = {}
): Promise<T> {
	let res: Response;
	try {
		res = await fetch(`/api/v1${path}`, {
			method,
			credentials: 'same-origin',
			headers: body === undefined ? headers : { 'Content-Type': 'application/json', ...headers },
			body: body === undefined ? undefined : JSON.stringify(body)
		});
	} catch {
		throw new ApiError(0, 'network');
	}
	if (res.status === 204) return undefined as T;
	if (!res.ok) throw await errorFromResponse(res);
	return (await res.json().catch(() => ({}))) as T;
}

const enc = encodeURIComponent;
const accessHeader = (access: string): Record<string, string> =>
	access ? { 'Kumokeep-Share-Access': access } : {};
// Conditional writes: fail with version_conflict if the item changed meanwhile.
const ifMatch = (version?: number): Record<string, string> =>
	version ? { 'If-Match': `"${version}"` } : {};

export const api = {
	me: () => request<User>('GET', '/me'),
	updateMe: (changes: { locale?: Locale }) => request<User>('PATCH', '/me', changes),
	login: (login: string, password: string) =>
		request<LoginResult>('POST', '/auth/login', { login, password }),
	/** Finishes a pending sign-in with an authenticator or recovery code. */
	loginSecondStep: (token: string, method: 'totp' | 'recovery_code', code: string) =>
		request<User>('POST', '/auth/login/second-step', { token, method, code }),
	/** Passkey sign-in: with a pending sign-in's token as its second step, without on its own. */
	passkeyLoginOptions: (token = '') => request<PasskeyCeremony>('POST', '/auth/login/passkey/options', { token }),
	passkeyLogin: (token: string, credential: unknown) =>
		request<User>('POST', '/auth/login/passkey', { token, credential }),

	/** The Security page: changes ask for the account password. */
	twoStep: {
		status: () => request<TwoStepStatus>('GET', '/account/two-step'),
		totpSetup: (password: string) => request<TotpSetup>('POST', '/account/two-step/totp/setup', { password }),
		/** Recovery codes come back when this is the first second step. */
		enableTotp: (code: string) =>
			request<{ recovery_codes: string[] | null }>('POST', '/account/two-step/totp', { code }),
		disableTotp: (password: string) => request<void>('POST', '/account/two-step/totp/disable', { password }),
		passkeyOptions: (password: string) =>
			request<PasskeyCeremony>('POST', '/account/two-step/passkeys/options', { password }),
		addPasskey: (token: string, name: string, credential: unknown) =>
			request<{ passkey: Passkey; recovery_codes: string[] | null }>('POST', '/account/two-step/passkeys', {
				token,
				name,
				credential
			}),
		renamePasskey: (id: string, name: string) =>
			request<void>('PATCH', `/account/two-step/passkeys/${encodeURIComponent(id)}`, { name }),
		deletePasskey: (id: string, password: string) =>
			request<void>('DELETE', `/account/two-step/passkeys/${encodeURIComponent(id)}`, { password }),
		recoveryCodes: (password: string) =>
			request<{ recovery_codes: string[] }>('POST', '/account/two-step/recovery-codes', { password })
	},
	/** The signed-in user's own security events. */
	myActivity: (q: Omit<ActivityQuery, 'user'> = {}) => request<ActivityPage>('GET', `/account/activity${activityQuery(q)}`),
	/** Everyone's (administrators only); `user` is a username. */
	adminActivity: (q: ActivityQuery = {}) => request<ActivityPage>('GET', `/admin/activity${activityQuery(q)}`),
	logout: () => request<void>('POST', '/auth/logout'),
	authorizeDevice: (req: DeviceAuthorization) =>
		request<{ redirect_url: string }>('POST', '/devices/authorize', req),
	devices: () => request<{ devices: Device[] }>('GET', '/devices'),
	revokeDevice: (id: string) => request<void>('DELETE', `/devices/${encodeURIComponent(id)}`),
	register: (invite: string, username: string, email: string, password: string, locale: Locale) =>
		request<User>('POST', '/auth/register', { invite, username, email, password, locale }),

	appPasswords: {
		list: () => request<{ app_passwords: AppPassword[] }>('GET', '/app-passwords'),
		create: (name: string) => request<CreatedAppPassword>('POST', '/app-passwords', { name }),
		revoke: (id: string) => request<void>('DELETE', `/app-passwords/${enc(id)}`)
	},

	files: {
		resolve: (path: string) => request<FileNode>('GET', `/files?path=${enc(path)}`),
		children: (id: string) => request<{ children: FileNode[] }>('GET', `/files/${enc(id)}/children`),
		mkdir: (parentId: string, name: string) =>
			request<FileNode>('POST', `/files/${enc(parentId)}/children`, { name, kind: 'dir' }),
		move: (id: string, to: { name?: string; parent_id?: string }, version?: number) =>
			request<FileNode>('PATCH', `/files/${enc(id)}`, to, ifMatch(version)),
		trash: (id: string, version?: number) =>
			request<void>('DELETE', `/files/${enc(id)}`, undefined, ifMatch(version)),
		/** Download URL. The server always sends files as attachments. */
		contentUrl: (id: string) => `/api/v1/files/${enc(id)}/content`,
		usage: () => request<Usage>('GET', '/usage')
	},

	shares: {
		list: () => request<{ shares: Share[] }>('GET', '/shares'),
		forNode: (nodeId: string) => request<{ shares: Share[] }>('GET', `/files/${enc(nodeId)}/shares`),
		create: (nodeId: string, opts: { password?: string; expires_at?: string }) =>
			request<Share>('POST', `/files/${enc(nodeId)}/shares`, opts),
		forAlbum: (albumId: string) => request<{ shares: Share[] }>('GET', `/albums/${enc(albumId)}/shares`),
		createForAlbum: (albumId: string, opts: { password?: string; expires_at?: string }) =>
			request<Share>('POST', `/albums/${enc(albumId)}/shares`, opts),
		revoke: (id: string) => request<void>('DELETE', `/shares/${enc(id)}`)
	},

	/** Share-link visitors: no login. `access` comes from unlock() for password links. */
	publicShare: {
		info: (token: string, access = '') =>
			request<PublicShareInfo>('GET', `/public/shares/${enc(token)}`, undefined, accessHeader(access)),
		unlock: (token: string, password: string) =>
			request<{ access_token: string; expires_in: number }>('POST', `/public/shares/${enc(token)}/unlock`, {
				password
			}),
		children: (token: string, path: string, access = '') =>
			request<{ folder: PublicNode; children: PublicNode[] }>(
				'GET',
				`/public/shares/${enc(token)}/children?path=${enc(path)}`,
				undefined,
				accessHeader(access)
			),
		contentUrl: (token: string, path: string, access = '') =>
			`/api/v1/public/shares/${enc(token)}/content?path=${enc(path)}${access ? `&access=${enc(access)}` : ''}`,
		/** Everything in the folder at path (or the album) as a zip. */
		zipUrl: (token: string, path = '/', access = '') =>
			`/api/v1/public/shares/${enc(token)}/zip?path=${enc(path)}${access ? `&access=${enc(access)}` : ''}`,
		/** Form action for a zip of some of an album's photos (fields ids, access). */
		zipAction: (token: string) => `/api/v1/public/shares/${enc(token)}/zip`,
		photos: (token: string, cursor = '', access = '') =>
			request<{ photos: PublicPhoto[]; next: string | null }>(
				'GET',
				`/public/shares/${enc(token)}/photos${cursor ? `?cursor=${enc(cursor)}` : ''}`,
				undefined,
				accessHeader(access)
			),
		thumbnailUrl: (token: string, p: PublicPhoto, size: 's' | 'l', access = '') =>
			`/api/v1/public/shares/${enc(token)}/photos/${enc(p.id)}/thumbnail?size=${size}&v=${p.thumb_version}${access ? `&access=${enc(access)}` : ''}`,
		photoUrl: (token: string, id: string, access = '', download = false) =>
			`/api/v1/public/shares/${enc(token)}/photos/${enc(id)}/content?${download ? 'download=1&' : ''}${access ? `access=${enc(access)}` : ''}`
	},

	notes: {
		list: (opts: { q?: string; notebook?: string; tag?: string } = {}) => {
			const qs = new URLSearchParams(Object.entries(opts).filter(([, v]) => v) as [string, string][]);
			return request<{ notes: Note[] }>('GET', `/notes${qs.size ? `?${qs}` : ''}`);
		},
		overview: () => request<NotesOverview>('GET', '/notes/overview'),
		create: (title: string, notebook = '', content = '') =>
			request<Note>('POST', '/notes', { title, notebook, content }),
		createNotebook: (path: string) => request<{ path: string }>('POST', '/notes/notebooks', { path }),
		get: (id: string) =>
			request<{ note: Note; content: string; linked_from: Note[] }>('GET', `/notes/${enc(id)}`),
		/** Saves the Markdown if the note is still at version; else version_conflict. */
		save: async (id: string, content: string, version: number): Promise<Note> => {
			let res: Response;
			try {
				res = await fetch(`/api/v1/notes/${enc(id)}/content`, {
					method: 'PUT',
					credentials: 'same-origin',
					headers: { 'Content-Type': 'text/markdown; charset=utf-8', ...ifMatch(version) },
					body: content
				});
			} catch {
				throw new ApiError(0, 'network');
			}
			if (!res.ok) throw await errorFromResponse(res);
			return res.json();
		},
		/** Saves an image in the attachments folder next to the note; put ![alt](link) in it. */
		addImage: async (id: string, image: Blob, name: string): Promise<{ file: FileNode; link: string; alt: string }> => {
			let res: Response;
			try {
				res = await fetch(`/api/v1/notes/${enc(id)}/attachments?name=${enc(name)}`, {
					method: 'POST',
					credentials: 'same-origin',
					headers: { 'Content-Type': image.type || 'application/octet-stream' },
					body: image
				});
			} catch {
				throw new ApiError(0, 'network');
			}
			if (!res.ok) throw await errorFromResponse(res);
			return res.json();
		},
		/** An image the note links to, for the preview. */
		attachmentUrl: (id: string, path: string) => `/api/v1/notes/${enc(id)}/attachment?path=${enc(path)}`
	},

	photos: {
		timeline: (opts: { cursor?: string; album?: string; no_album?: boolean; limit?: number } = {}) => {
			const qs = new URLSearchParams(
				Object.entries(opts)
					.filter(([, v]) => v)
					.map(([k, v]) => [k, String(v)])
			);
			return request<{ photos: Photo[]; next: string | null; processing: number }>(
				'GET',
				`/photos${qs.size ? `?${qs}` : ''}`
			);
		},
		get: (id: string) => request<Photo>('GET', `/photos/${enc(id)}`),
		uploadFolder: () => request<FileNode>('POST', '/photos/upload-folder'),
		/** Thumbnail URL; versioned, so the browser can keep it. */
		thumbnailUrl: (p: Photo, size: 's' | 'l') =>
			`/api/v1/photos/${enc(p.id)}/thumbnail?size=${size}&v=${p.thumb_version}`
	},

	albums: {
		list: () => request<{ albums: Album[] }>('GET', '/albums'),
		get: (id: string) => request<Album>('GET', `/albums/${enc(id)}`),
		create: (name: string) => request<Album>('POST', '/albums', { name }),
		update: (id: string, changes: { name?: string; cover_id?: string; sort?: AlbumSort }) =>
			request<Album>('PATCH', `/albums/${enc(id)}`, changes),
		remove: (id: string) => request<void>('DELETE', `/albums/${enc(id)}`),
		addPhotos: (id: string, ids: string[]) => request<Album>('POST', `/albums/${enc(id)}/photos`, { ids }),
		removePhotos: (id: string, ids: string[]) =>
			request<Album>('POST', `/albums/${enc(id)}/photos/remove`, { ids })
	},

	vault: {
		status: () => request<VaultStatus>('GET', '/vault'),
		openRegistration: () => request<{ registration_open: string }>('POST', '/vault/registration'),
		signOutDevice: (id: string) => request<void>('DELETE', `/vault/devices/${enc(id)}`),
		/** The user key (wrapped by the master key) and key pair, for the current master password's hash. */
		unlockKey: (hash: string) =>
			request<{ user_key: string; public_key: string; private_key: string }>('POST', '/vault/unlock-key', {
				master_password_hash: hash
			}),
		changeMasterPassword: (change: MasterPasswordChange & { hint: string }) =>
			request<void>('PUT', '/vault/master-password', change),
		twoFactorSetup: (hash: string) =>
			request<VaultTwoFactorSetup>('POST', '/vault/two-factor/setup', { master_password_hash: hash }),
		enableTwoFactor: (code: string) => request<{ recovery_code: string }>('POST', '/vault/two-factor', { code }),
		disableTwoFactor: (hash: string) =>
			request<void>('POST', '/vault/two-factor/disable', { master_password_hash: hash }),
		orgs: () => request<{ orgs: VaultOrg[] }>('GET', '/vault/orgs'),
		createOrg: (org: { name: string; key: string; public_key: string; private_key: string; collection_name: string }) =>
			request<{ id: string }>('POST', '/vault/orgs', org),
		renameOrg: (id: string, name: string) => request<void>('PATCH', `/vault/orgs/${enc(id)}`, { name }),
		deleteOrg: (id: string, hash: string) =>
			request<void>('DELETE', `/vault/orgs/${enc(id)}`, { master_password_hash: hash }),
		acceptOrg: (id: string) => request<void>('POST', `/vault/orgs/${enc(id)}/accept`),
		leaveOrg: (id: string) => request<void>('POST', `/vault/orgs/${enc(id)}/leave`),
		findMember: (id: string, email: string) =>
			request<{ user_id: string; name: string; email: string; public_key: string }>(
				'GET',
				`/vault/orgs/${enc(id)}/candidate?email=${enc(email)}`
			),
		addMember: (id: string, m: { user_id: string; role: VaultOrgRole; key: string; collections: VaultCollectionGrant[] }) =>
			request<{ id: string }>('POST', `/vault/orgs/${enc(id)}/members`, m),
		updateMember: (id: string, member: string, m: { role: VaultOrgRole; collections: VaultCollectionGrant[] }) =>
			request<void>('PUT', `/vault/orgs/${enc(id)}/members/${enc(member)}`, m),
		removeMember: (id: string, member: string) =>
			request<void>('DELETE', `/vault/orgs/${enc(id)}/members/${enc(member)}`),
		createCollection: (id: string, name: string) =>
			request<{ id: string }>('POST', `/vault/orgs/${enc(id)}/collections`, { name }),
		renameCollection: (id: string, coll: string, name: string) =>
			request<void>('PATCH', `/vault/orgs/${enc(id)}/collections/${enc(coll)}`, { name }),
		deleteCollection: (id: string, coll: string) =>
			request<void>('DELETE', `/vault/orgs/${enc(id)}/collections/${enc(coll)}`)
	},

	trash: {
		list: () => request<{ items: TrashItem[] }>('GET', '/trash'),
		restore: (id: string) => request<FileNode>('POST', `/trash/${enc(id)}/restore`),
		purge: (id: string) => request<void>('DELETE', `/trash/${enc(id)}`),
		/** Permanently deletes everything in the trash. */
		empty: () => request<{ deleted: number }>('DELETE', '/trash')
	}
};
