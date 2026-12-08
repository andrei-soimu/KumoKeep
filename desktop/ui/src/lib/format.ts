import { m } from '../paraglide/messages.js';
import { getLocale } from '../paraglide/runtime.js';
import type { ErrorInfo } from './api';

/** A translated message for a daemon or app error. */
export function errorText(e: ErrorInfo): string {
	switch (e.code) {
		case 'signed_out':
			return m.error_signed_out();
		case 'not_signed_in':
			return m.error_not_signed_in();
		case 'already_signed_in':
			return m.error_already_signed_in();
		case 'offline':
			return m.error_offline();
		case 'keyring_locked':
			return m.error_keyring_locked();
		case 'paused':
			return m.error_paused();
		case 'local_missing':
			return m.error_local_missing();
		case 'remote_missing':
			return m.error_remote_missing();
		case 'pair_overlap':
			return m.error_pair_overlap({ detail: tildify(e.detail ?? '') });
		case 'pair_not_found':
			return m.error_pair_not_found();
		case 'bad_local':
			return m.error_bad_local();
		case 'bad_remote':
			return m.error_bad_remote();
		case 'invalid_server':
			return m.error_invalid_server();
		case 'insecure_server':
			return m.error_insecure_server();
		case 'login_denied':
			return m.error_login_denied();
		case 'login_timeout':
			return m.error_login_timeout();
		case 'login_cancelled':
			return m.error_login_cancelled();
		case 'daemon_stopped':
			return m.error_daemon_stopped();
		case 'service_missing':
			return m.error_service_missing();
		case 'not_synced':
			return m.error_not_synced();
		case 'vault_not_allowed':
			return m.error_vault_not_allowed();
		case 'vault_no_account':
			return m.error_vault_no_account();
		case 'wrong_password':
			return m.error_wrong_password();
		case 'vault_format':
			return m.error_vault_format();
		case 'file_exists':
			return m.error_file_exists();
		case 'sync_failed':
			return e.message ?? e.code; // per-file details, in English
	}
	return m.error_internal({ message: e.message ?? e.code });
}

let home = '';
/** Set from the first status: the home folder, for ~ in paths. */
export function setHome(h: string) {
	home = h;
}

export function tildify(p: string): string {
	if (home && (p === home || p.startsWith(home + '/'))) return '~' + p.slice(home.length);
	return p;
}

const units: [Intl.RelativeTimeFormatUnit, number][] = [
	['day', 86400],
	['hour', 3600],
	['minute', 60]
];

/** "2 minutes ago", "just now"… in the UI's language. */
export function ago(iso: string, now = Date.now()): string {
	const secs = Math.round((new Date(iso).getTime() - now) / 1000);
	const rtf = new Intl.RelativeTimeFormat(getLocale(), { numeric: 'auto' });
	for (const [unit, size] of units) {
		if (Math.abs(secs) >= size) return rtf.format(Math.round(secs / size), unit);
	}
	return rtf.format(0, 'second');
}

export function basename(p: string): string {
	return p.slice(p.lastIndexOf('/') + 1) || p;
}

export function dirname(p: string): string {
	const i = p.lastIndexOf('/');
	return i > 0 ? p.slice(0, i) : '/';
}
