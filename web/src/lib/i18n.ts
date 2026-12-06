// Locale helpers on top of the Paraglide runtime.
import { ApiError, type ErrorCode, type ErrorParams, type Locale, type User } from './api';
import { m } from './paraglide/messages.js';
import { getLocale, setLocale } from './paraglide/runtime.js';

export { getLocale, locales } from './paraglide/runtime.js';

/** A language's name in that language ("English", "Italiano"), for the switcher. */
export function languageName(locale: Locale): string {
	const name = new Intl.DisplayNames([locale], { type: 'language' }).of(locale) ?? locale;
	return name.charAt(0).toLocaleUpperCase(locale) + name.slice(1);
}

/**
 * Makes the UI follow the signed-in user's saved language. The server's
 * preference wins over this browser's, so it follows the user across devices.
 * Reloads the page if the language changes.
 */
export function followUserLocale(user: User): void {
	if (user.locale !== getLocale()) setLocale(user.locale);
}

const n = (v: string | number | undefined, fallback: number) =>
	typeof v === 'number' ? v : Number(v ?? fallback);

const units = ['byte', 'kilobyte', 'megabyte', 'gigabyte', 'terabyte'] as const;

/** A byte count in the current language, e.g. "1.5 GB" / "1,5 GB". */
export function formatBytes(bytes: number, locale: Locale = getLocale()): string {
	// Intl's short form for plain bytes is the word ("12 byte"); "B" reads better.
	if (bytes < 1000) return `${new Intl.NumberFormat(locale).format(bytes)} B`;
	let i = 0;
	while (bytes >= 1000 && i < units.length - 1) {
		bytes /= 1000;
		i++;
	}
	return new Intl.NumberFormat(locale, {
		style: 'unit',
		unit: units[i],
		unitDisplay: 'short',
		maximumFractionDigits: i === 0 ? 0 : 1
	}).format(bytes);
}

// One entry per error code. Typed as a full Record so a new code in ErrorCode
// fails the type check until it gets a message.
const errorMessages: Record<ErrorCode, (p: ErrorParams) => string> = {
	bad_request: () => m.error_bad_request(),
	password_too_short: (p) => m.error_password_too_short({ min: n(p.min, 12) }),
	password_too_long: () => m.error_password_too_long(),
	invalid_username: (p) => m.error_invalid_username({ min: n(p.min, 3), max: n(p.max, 32) }),
	invalid_email: () => m.error_invalid_email(),
	invalid_role: () => m.error_invalid_role(),
	invalid_locale: () => m.error_invalid_locale(),
	invite_email_mismatch: () => m.error_invite_email_mismatch(),
	invalid_credentials: () => m.error_invalid_credentials(),
	unauthenticated: () => m.error_unauthenticated(),
	forbidden: () => m.error_forbidden(),
	invalid_invite: () => m.error_invalid_invite(),
	not_found: () => m.error_not_found(),
	username_taken: () => m.error_username_taken(),
	email_taken: () => m.error_email_taken(),
	too_large: () => m.error_too_large(),
	unsupported_media_type: () => m.error_unsupported_media_type(),
	rate_limited: (p) =>
		m.error_rate_limited({ minutes: Math.max(1, Math.ceil(n(p.retry_after_seconds, 900) / 60)) }),
	internal: () => m.error_internal(),
	invalid_name: (p) => m.error_invalid_name({ max: n(p.max, 255) }),
	name_taken: () => m.error_name_taken(),
	not_a_directory: () => m.error_not_a_directory(),
	not_a_file: () => m.error_not_a_file(),
	invalid_move: () => m.error_invalid_move(),
	root_readonly: () => m.error_root_readonly(),
	version_conflict: () => m.error_version_conflict(),
	quota_exceeded: (p) =>
		m.error_quota_exceeded({ used: formatBytes(n(p.used_bytes, 0)), quota: formatBytes(n(p.quota_bytes, 0)) }),
	upload_too_large: (p) => m.error_upload_too_large({ max: formatBytes(n(p.max_bytes, 0)) }),
	upload_offset_mismatch: () => m.error_upload_offset_mismatch(),
	upload_busy: () => m.error_upload_busy(),
	checksum_mismatch: () => m.error_checksum_mismatch(),
	invalid_upload: () => m.error_invalid_upload(),
	invalid_cursor: () => m.error_invalid_cursor(),
	cursor_expired: () => m.error_cursor_expired(),
	invalid_redirect_uri: () => m.error_invalid_redirect_uri(),
	invalid_scope: () => m.error_invalid_scope(),
	invalid_code_challenge: () => m.error_invalid_code_challenge(),
	invalid_device_name: (p) => m.error_invalid_device_name({ max: n(p.max, 64) }),
	invalid_device_kind: () => m.error_invalid_device_kind(),
	invalid_grant: () => m.error_invalid_grant(),
	insufficient_scope: () => m.error_insufficient_scope(),
	invalid_app_password_name: (p) => m.error_invalid_app_password_name({ max: n(p.max, 64) }),
	too_many_app_passwords: (p) => m.error_too_many_app_passwords({ max: n(p.max, 50) }),
	share_expired: () => m.error_share_expired(),
	share_password_required: () => m.error_share_password_required(),
	wrong_share_password: () => m.error_wrong_share_password(),
	wrong_master_password: () => m.error_wrong_master_password(),
	vault_forbidden: () => m.error_vault_forbidden(),
	vault_last_owner: () => m.error_vault_last_owner(),
	vault_member_exists: () => m.error_vault_member_exists(),
	vault_no_account: () => m.error_vault_no_account(),
	wrong_two_factor_code: () => m.error_wrong_two_factor_code(),
	two_factor_setup_expired: () => m.error_two_factor_setup_expired(),
	invalid_share_password: (p) => m.error_invalid_share_password({ min: n(p.min, 6) }),
	invalid_expiry: () => m.error_invalid_expiry(),
	too_many_shares: (p) => m.error_too_many_shares({ max: n(p.max, 1000) }),
	not_a_note: () => m.error_not_a_note(),
	not_an_image: () => m.error_not_an_image(),
	note_too_large: (p) => m.error_note_too_large({ max: formatBytes(n(p.max_bytes, 8 << 20)) }),
	invalid_title: () => m.error_invalid_title(),
	invalid_notebook: () => m.error_invalid_notebook(),
	not_a_photo: () => m.error_not_a_photo(),
	thumbnail_pending: () => m.error_thumbnail_pending(),
	invalid_album_name: (p) => m.error_invalid_album_name({ max: n(p.max, 100) }),
	too_many_albums: (p) => m.error_too_many_albums({ max: n(p.max, 1000) }),
	wrong_password: () => m.error_wrong_password(),
	login_expired: () => m.error_login_expired(),
	wrong_two_step_code: () => m.error_wrong_two_step_code(),
	passkey_failed: () => m.error_passkey_failed(),
	too_many_passkeys: (p) => m.error_too_many_passkeys({ max: n(p.max, 20) }),
	invalid_passkey_name: (p) => m.error_invalid_passkey_name({ max: n(p.max, 64) }),
	unknown_user: () => m.error_unknown_user(),
	invalid_category: () => m.error_bad_request(),
	invalid_page: () => m.error_bad_request(),
	passkey_cancelled: () => m.error_passkey_cancelled(),
	passkey_unsupported: () => m.error_passkey_unsupported(),
	network: () => m.error_network(),
	unknown: () => m.error_unknown()
};

/** A translated, user-facing message for any error thrown by the API client. */
export function errorMessage(err: unknown): string {
	if (err instanceof ApiError) {
		return (errorMessages[err.code] ?? errorMessages.unknown)(err.params);
	}
	return errorMessages.unknown({});
}

/**
 * When a photo was taken, and the zone to show it in. A camera's wall-clock
 * time ("2026-11-20T17:00:00", no zone known) is shown exactly as recorded;
 * an instant ("…Z") in the viewer's own zone.
 */
export function photoDate(takenAt: string): { date: Date; timeZone?: string } {
	return takenAt.endsWith('Z') ? { date: new Date(takenAt) } : { date: new Date(takenAt + 'Z'), timeZone: 'UTC' };
}

/** A date like "29 Nov 2026" / "29 nov 2026". */
export function formatDate(iso: string, locale: Locale = getLocale()): string {
	return new Intl.DateTimeFormat(locale, { dateStyle: 'medium' }).format(new Date(iso));
}

/** A date and time like "29 Nov 2026, 14:05". */
export function formatDateTime(iso: string, locale: Locale = getLocale()): string {
	return new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(iso));
}

/** A relative time like "3 hours ago" / "3 ore fa". */
export function formatRelative(iso: string, locale: Locale = getLocale(), now = Date.now()): string {
	const secs = (new Date(iso).getTime() - now) / 1000;
	const rtf = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' });
	const steps: [Intl.RelativeTimeFormatUnit, number][] = [
		['second', 60],
		['minute', 60],
		['hour', 24],
		['day', 30],
		['month', 12],
		['year', Infinity]
	];
	let v = secs;
	for (const [unit, size] of steps) {
		if (Math.abs(v) < size) return rtf.format(Math.round(v), unit);
		v /= size;
	}
	return rtf.format(Math.round(v), 'year');
}

/**
 * A same-site path to continue to after signing in, or "/". Rejects anything
 * that could leave the site ("//evil.example", "/\\evil", "https://...").
 */
export function safeNext(raw: string | null | undefined): string {
	if (!raw || !raw.startsWith('/') || raw.startsWith('//') || raw.startsWith('/\\')) return '/';
	return raw;
}
