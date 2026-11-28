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
	| 'invalid_redirect_uri'
	| 'invalid_scope'
	| 'invalid_code_challenge'
	| 'invalid_device_name'
	| 'invalid_device_kind'
	| 'invalid_grant'
	| 'insufficient_scope'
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

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
	let res: Response;
	try {
		res = await fetch(`/api/v1${path}`, {
			method,
			credentials: 'same-origin',
			headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
			body: body === undefined ? undefined : JSON.stringify(body)
		});
	} catch {
		throw new ApiError(0, 'network');
	}
	if (res.status === 204) return undefined as T;
	const data = await res.json().catch(() => ({}));
	if (!res.ok) {
		throw new ApiError(res.status, data.error ?? 'unknown', data.field, data.params ?? {});
	}
	return data as T;
}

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
		request<User>('POST', '/auth/register', { invite, username, email, password, locale })
};
