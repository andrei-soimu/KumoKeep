// Passkeys in the browser: the server's WebAuthn options (JSON, binary
// fields as base64url) become navigator.credentials calls, and the
// credential goes back as JSON in the same encoding.

import { ApiError } from './api';

const fromB64u = (s: string): ArrayBuffer => {
	const b = atob(s.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - (s.length % 4)) % 4));
	const out = new Uint8Array(b.length);
	for (let i = 0; i < b.length; i++) out[i] = b.charCodeAt(i);
	return out.buffer;
};

const toB64u = (buf: ArrayBuffer): string => {
	let s = '';
	for (const byte of new Uint8Array(buf)) s += String.fromCharCode(byte);
	return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
};

type Json = Record<string, any>;

const descriptors = (list: Json[] | undefined) =>
	list?.map((c) => ({ ...c, id: fromB64u(c.id) })) as PublicKeyCredentialDescriptor[] | undefined;

/** Whether this browser can use passkeys at all. */
export const passkeysSupported = () =>
	typeof window !== 'undefined' && !!window.PublicKeyCredential && !!navigator.credentials;

// The prompt closed (cancelled, timed out) or the browser refused.
function browserError(err: unknown): never {
	if (err instanceof DOMException && (err.name === 'NotAllowedError' || err.name === 'AbortError')) {
		throw new ApiError(0, 'passkey_cancelled');
	}
	if (err instanceof DOMException && err.name === 'InvalidStateError') {
		throw new ApiError(0, 'passkey_failed'); // this authenticator already has one
	}
	if (err instanceof DOMException && (err.name === 'NotSupportedError' || err.name === 'SecurityError')) {
		throw new ApiError(0, 'passkey_unsupported');
	}
	throw err;
}

/** Creates a passkey from registration options; returns the credential as JSON. */
export async function createPasskey(options: { publicKey: Json }): Promise<Json> {
	if (!passkeysSupported()) throw new ApiError(0, 'passkey_unsupported');
	const pk = options.publicKey;
	let cred: PublicKeyCredential;
	try {
		cred = (await navigator.credentials.create({
			publicKey: {
				...pk,
				challenge: fromB64u(pk.challenge),
				user: { ...pk.user, id: fromB64u(pk.user.id) },
				excludeCredentials: descriptors(pk.excludeCredentials)
			} as PublicKeyCredentialCreationOptions
		})) as PublicKeyCredential;
	} catch (err) {
		browserError(err);
	}
	const res = cred.response as AuthenticatorAttestationResponse;
	return {
		id: cred.id,
		rawId: toB64u(cred.rawId),
		type: cred.type,
		authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
		response: {
			clientDataJSON: toB64u(res.clientDataJSON),
			attestationObject: toB64u(res.attestationObject),
			transports: res.getTransports?.() ?? []
		},
		clientExtensionResults: cred.getClientExtensionResults()
	};
}

/** Signs in with a passkey from login options; returns the assertion as JSON. */
export async function getPasskey(options: { publicKey: Json }): Promise<Json> {
	if (!passkeysSupported()) throw new ApiError(0, 'passkey_unsupported');
	const pk = options.publicKey;
	let cred: PublicKeyCredential;
	try {
		cred = (await navigator.credentials.get({
			publicKey: {
				...pk,
				challenge: fromB64u(pk.challenge),
				allowCredentials: descriptors(pk.allowCredentials)
			} as PublicKeyCredentialRequestOptions
		})) as PublicKeyCredential;
	} catch (err) {
		browserError(err);
	}
	const res = cred.response as AuthenticatorAssertionResponse;
	return {
		id: cred.id,
		rawId: toB64u(cred.rawId),
		type: cred.type,
		authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
		response: {
			clientDataJSON: toB64u(res.clientDataJSON),
			authenticatorData: toB64u(res.authenticatorData),
			signature: toB64u(res.signature),
			userHandle: res.userHandle ? toB64u(res.userHandle) : undefined
		},
		clientExtensionResults: cred.getClientExtensionResults()
	};
}

/** A name for a new passkey, from the browser: "Firefox on Linux". */
export function suggestPasskeyName(): string {
	const ua = navigator.userAgent;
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
	return [browser, os].filter(Boolean).join(' · ') || 'Passkey';
}
