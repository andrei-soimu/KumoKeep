import type { ActivityCategory, ActivityEvent } from './api';
import type { IconName } from './Icon.svelte';
import { m } from './paraglide/messages.js';

/** "Firefox · Linux" from a user agent; "" when it says nothing useful. */
export function describeAgent(ua: string): string {
	if (!ua) return '';
	if (/^kumokeep-sync\b/i.test(ua)) return 'KumoKeep Sync';
	if (/^kumokeep-desktop\b/i.test(ua)) return 'KumoKeep Desktop';
	if (/^kumokeep-mobile\b/i.test(ua)) {
		return /\(iOS/.test(ua) ? 'KumoKeep · iOS' : /\(Android/.test(ua) ? 'KumoKeep · Android' : 'KumoKeep';
	}
	const browser = /Edg\//.test(ua)
		? 'Edge'
		: /Firefox\//.test(ua)
			? 'Firefox'
			: /Chrome\//.test(ua)
				? 'Chrome'
				: /Safari\//.test(ua)
					? 'Safari'
					: '';
	const os = /Android/.test(ua)
		? 'Android'
		: /iPhone|iPad/.test(ua)
			? 'iOS'
			: /Mac OS X/.test(ua)
				? 'macOS'
				: /Windows/.test(ua)
					? 'Windows'
					: /Linux/.test(ua)
						? 'Linux'
						: '';
	const known = [browser, os].filter(Boolean).join(' · ');
	if (known) return known;
	// Apps and tools: their first product token ("curl/8.5", "Bitwarden_Mobile/2025.1").
	return ua.split(/[\s(]/)[0].slice(0, 40);
}

export const activityCategories: { value: ActivityCategory; label: () => string }[] = [
	{ value: 'sign_in', label: m.activity_cat_sign_in },
	{ value: 'two_step', label: m.activity_cat_two_step },
	{ value: 'devices', label: m.activity_cat_devices },
	{ value: 'sharing', label: m.activity_cat_sharing },
	{ value: 'vault', label: m.activity_cat_vault },
	{ value: 'accounts', label: m.activity_cat_accounts },
	{ value: 'problems', label: m.activity_cat_problems }
];

// Refused or suspicious events (the server's "problems" category).
const problems = new Set([
	'login.failed',
	'login.second_step_failed',
	'login.passkey_failed',
	'login.rate_limited',
	'device.code_rejected',
	'device.denied',
	'device.refresh_reuse_revoked'
]);

const str = (v: unknown) => (typeof v === 'string' ? v : '');

function method(v: unknown): string {
	switch (v) {
		case 'passkey':
			return m.activity_method_passkey();
		case 'totp':
			return m.activity_method_totp();
		case 'recovery_code':
			return m.activity_method_recovery();
		default:
			return str(v);
	}
}

function text(e: ActivityEvent): string {
	const d = e.detail ?? {};
	const name = str(d.name);
	switch (e.event) {
		case 'login.success':
			if (d.passwordless) return m.activity_login_passwordless();
			return d.method ? m.activity_login_success_with({ method: method(d.method) }) : m.activity_login_success();
		case 'login.password_ok':
			return m.activity_login_password_ok();
		case 'login.failed':
			return d.login ? m.activity_login_failed_unknown({ login: str(d.login) }) : m.activity_login_failed();
		case 'login.second_step_failed':
			return m.activity_login_second_step_failed({ method: method(d.method) });
		case 'login.passkey_failed':
			return m.activity_login_passkey_failed();
		case 'login.rate_limited':
			return m.activity_login_rate_limited({ login: str(d.login) });
		case 'two_step.totp_added':
			return m.activity_totp_added();
		case 'two_step.totp_removed':
			return m.activity_totp_removed();
		case 'two_step.passkey_added':
			return m.activity_passkey_added({ name });
		case 'two_step.passkey_removed':
			return m.activity_passkey_removed({ name });
		case 'two_step.recovery_codes_replaced':
			return m.activity_recovery_codes_replaced();
		case 'two_step.reset_cli':
			return m.activity_two_step_reset();
		case 'device.approved':
			return m.activity_device_approved({ name });
		case 'device.added':
			return m.activity_device_added({ name });
		case 'device.denied':
			return m.activity_device_denied({ name });
		case 'device.code_rejected':
			return m.activity_device_code_rejected();
		case 'device.refresh_reuse_revoked':
			return m.activity_device_reuse({ name });
		case 'device.revoked':
			return m.activity_device_revoked();
		case 'app_password.created':
			return m.activity_app_password_created({ name });
		case 'app_password.revoked':
			return m.activity_app_password_revoked();
		case 'share.created':
			return m.activity_share_created();
		case 'share.revoked':
			return m.activity_share_revoked();
		case 'vault.master_password_changed':
			return m.activity_vault_master_password();
		case 'vault.two_factor_enabled':
			return m.activity_vault_two_factor_on();
		case 'vault.two_factor_disabled':
			return m.activity_vault_two_factor_off();
		case 'vault.restored':
			return m.activity_vault_restored({ count: typeof d.items === 'number' ? d.items : 0 });
		case 'vault.org_created':
			return m.activity_vault_org_created();
		case 'vault.org_deleted':
			return m.activity_vault_org_deleted();
		case 'vault.org_member_added':
			return m.activity_vault_member_added();
		case 'vault.org_member_removed':
			return m.activity_vault_member_removed();
		case 'user.registered':
			return m.activity_user_registered();
		case 'user.created_cli':
			return m.activity_user_created_cli();
		case 'invite.created':
			return d.role === 'admin' ? m.activity_invite_created_admin() : m.activity_invite_created();
		default:
			return e.event;
	}
}

function icon(e: ActivityEvent): IconName {
	if (problems.has(e.event)) return 'alert';
	const area = e.event.split('.')[0];
	switch (area) {
		case 'login':
			return 'globe';
		case 'two_step':
			return 'shield';
		case 'device':
		case 'app_password':
			return 'laptop';
		case 'share':
			return 'link';
		case 'vault':
			return 'lock';
		case 'user':
		case 'invite':
			return 'users';
		default:
			return 'activity';
	}
}

/** How an event reads in an activity list. */
export function describeEvent(e: ActivityEvent): { text: string; icon: IconName; problem: boolean } {
	return { text: text(e), icon: icon(e), problem: problems.has(e.event) };
}
