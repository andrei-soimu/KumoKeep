// Minimal client for the KumoKeep API (see api/openapi.yaml).

export type Locale = 'en' | 'it';

export type User = {
	id: string;
	username: string;
	email: string;
	role: 'admin' | 'user';
	locale: Locale;
	created_at: string;
};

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
	| 'invalid_share_password'
	| 'invalid_expiry'
	| 'too_many_shares'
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
	node_id: string;
	url: string;
	name: string;
	kind: 'file' | 'dir';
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

export type PublicShareInfo = {
	password_required: boolean;
	expires_at: string | null;
	/** Absent until a password-protected link is unlocked. */
	item?: PublicNode;
};

export type Usage = { used_bytes: number; quota_bytes: number | null };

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
		request<User>('POST', '/auth/login', { login, password }),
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
			`/api/v1/public/shares/${enc(token)}/content?path=${enc(path)}${access ? `&access=${enc(access)}` : ''}`
	},

	trash: {
		list: () => request<{ items: TrashItem[] }>('GET', '/trash'),
		restore: (id: string) => request<FileNode>('POST', `/trash/${enc(id)}/restore`),
		purge: (id: string) => request<void>('DELETE', `/trash/${enc(id)}`)
	}
};
