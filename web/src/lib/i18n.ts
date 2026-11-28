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
