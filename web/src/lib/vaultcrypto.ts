// The password vault's client-side keys, made the way the Bitwarden apps
// make them, so the web app can change the master password without the
// server ever seeing it or the vault's key:
//
// - master key: PBKDF2-SHA256(password, lowercased email), 32 bytes
// - master password hash (what the server checks): PBKDF2(master key, password, 1)
// - stretched master key: HKDF-Expand(master key, "enc" / "mac"), 32 + 32 bytes
// - the user key (64 bytes) is wrapped by the stretched master key as an
//   encrypted string "2.<iv>|<ciphertext>|<mac>" (AES-256-CBC, HMAC-SHA256)
//
// Changing the master password re-wraps the same user key, so nothing in
// the vault needs re-encrypting. Uses only Web Crypto.

export type VaultKdf = { type: number; iterations: number; memory: number | null; parallelism: number | null };

/** The vault uses a key derivation this page can't run (Argon2id). */
export class UnsupportedKdfError extends Error {}

/** The user key didn't open: wrong password or damaged data. */
export class VaultKeyError extends Error {}

const subtle = globalThis.crypto.subtle;
const utf8 = (s: string) => new TextEncoder().encode(s);

const b64 = (b: Uint8Array) => btoa(String.fromCharCode(...b));
function unb64(s: string): Uint8Array<ArrayBuffer> {
	const bin = atob(s);
	const out = new Uint8Array(bin.length);
	for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
	return out;
}

const concat = (...parts: Uint8Array[]) => {
	const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
	let i = 0;
	for (const p of parts) {
		out.set(p, i);
		i += p.length;
	}
	return out;
};

async function pbkdf2(secret: Uint8Array<ArrayBuffer>, salt: Uint8Array<ArrayBuffer>, iterations: number) {
	const key = await subtle.importKey('raw', secret, 'PBKDF2', false, ['deriveBits']);
	return new Uint8Array(await subtle.deriveBits({ name: 'PBKDF2', hash: 'SHA-256', salt, iterations }, key, 256));
}

async function hmac(key: Uint8Array<ArrayBuffer>, data: Uint8Array<ArrayBuffer>) {
	const k = await subtle.importKey('raw', key, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
	return new Uint8Array(await subtle.sign('HMAC', k, data));
}

type SymmetricKey = { enc: Uint8Array<ArrayBuffer>; mac: Uint8Array<ArrayBuffer> };

/** Derives the master key; only PBKDF2 for now. */
export async function masterKey(password: string, email: string, kdf: VaultKdf) {
	if (kdf.type !== 0) throw new UnsupportedKdfError();
	return pbkdf2(utf8(password), utf8(email.trim().toLowerCase()), kdf.iterations);
}

/** What the server checks instead of the master password. */
export async function masterPasswordHash(master: Uint8Array<ArrayBuffer>, password: string) {
	return b64(await pbkdf2(master, utf8(password), 1));
}

/** HKDF-Expand with a single 32-byte block, as the apps do (no extract step). */
async function stretch(master: Uint8Array<ArrayBuffer>): Promise<SymmetricKey> {
	const expand = (info: string) => hmac(master, concat(utf8(info), new Uint8Array([1])));
	return { enc: await expand('enc'), mac: await expand('mac') };
}

async function decrypt(key: SymmetricKey, s: string) {
	const [type, rest] = [s.slice(0, s.indexOf('.')), s.slice(s.indexOf('.') + 1)];
	const parts = rest.split('|');
	if (type !== '2' || parts.length !== 3) throw new VaultKeyError('not a type 2 encrypted string');
	const [iv, ct, mac] = parts.map(unb64);
	const want = await hmac(key.mac, concat(iv, ct));
	if (want.length !== mac.length || want.some((b, i) => b !== mac[i])) throw new VaultKeyError('MAC mismatch');
	const k = await subtle.importKey('raw', key.enc, 'AES-CBC', false, ['decrypt']);
	try {
		return new Uint8Array(await subtle.decrypt({ name: 'AES-CBC', iv }, k, ct));
	} catch {
		throw new VaultKeyError('bad ciphertext');
	}
}

async function encrypt(key: SymmetricKey, plain: Uint8Array<ArrayBuffer>) {
	const iv = globalThis.crypto.getRandomValues(new Uint8Array(16));
	const k = await subtle.importKey('raw', key.enc, 'AES-CBC', false, ['encrypt']);
	const ct = new Uint8Array(await subtle.encrypt({ name: 'AES-CBC', iv }, k, plain));
	const mac = await hmac(key.mac, concat(iv, ct));
	return `2.${b64(iv)}|${b64(ct)}|${b64(mac)}`;
}

export type MasterPasswordChange = {
	master_password_hash: string;
	new_master_password_hash: string;
	user_key: string;
};

/**
 * Prepares a master password change: proves the current password to the
 * server (fetchUserKey gets the wrapped user key for its hash), unwraps the
 * user key, wraps it with the new master key and checks the result opens
 * before anything is sent back.
 */
export async function prepareMasterPasswordChange(
	email: string,
	kdf: VaultKdf,
	current: string,
	next: string,
	fetchUserKey: (hash: string) => Promise<string>
): Promise<MasterPasswordChange> {
	const oldMaster = await masterKey(current, email, kdf);
	const hash = await masterPasswordHash(oldMaster, current);
	const userKey = await decrypt(await stretch(oldMaster), await fetchUserKey(hash));
	if (userKey.length !== 64) throw new VaultKeyError('the user key is not 64 bytes');

	const newMaster = await masterKey(next, email, kdf);
	const newStretched = await stretch(newMaster);
	const wrapped = await encrypt(newStretched, userKey);
	const check = await decrypt(newStretched, wrapped);
	if (check.length !== 64 || check.some((b, i) => b !== userKey[i])) throw new VaultKeyError('re-wrapping failed');
	return {
		master_password_hash: hash,
		new_master_password_hash: await masterPasswordHash(newMaster, next),
		user_key: wrapped
	};
}

// --- Shared vaults ---
//
// An organization has its own 64-byte key. Each member gets it wrapped
// with their RSA public key (RSA-OAEP, SHA-1: "4.<base64>"), which their
// apps unwrap with their private key. Collection names are encrypted with
// the organization key. To make or open any of this, the page unlocks the
// user's own keys with the master password, in memory only.

/** A symmetric key (AES-256-CBC + HMAC-SHA256), opaque to callers. */
export type VaultKey = SymmetricKey;

export type UnlockedVault = {
	/** What the server checks instead of the master password. */
	hash: string;
	privateKey: CryptoKey;
};

export type WrappedUserKeys = { user_key: string; public_key: string; private_key: string };

const RSA = { name: 'RSA-OAEP', hash: 'SHA-1' } as const;

const splitKey = (b: Uint8Array<ArrayBuffer>): SymmetricKey => {
	if (b.length !== 64) throw new VaultKeyError('the key is not 64 bytes');
	return { enc: b.slice(0, 32), mac: b.slice(32) };
};

/** Opens the user's private key with the master password. */
export async function unlockVault(
	email: string,
	kdf: VaultKdf,
	password: string,
	fetchKeys: (hash: string) => Promise<WrappedUserKeys>
): Promise<UnlockedVault> {
	const master = await masterKey(password, email, kdf);
	const hash = await masterPasswordHash(master, password);
	const keys = await fetchKeys(hash);
	const userKey = splitKey(await decrypt(await stretch(master), keys.user_key));
	const pkcs8 = await decrypt(userKey, keys.private_key);
	const privateKey = await subtle.importKey('pkcs8', pkcs8, RSA, false, ['decrypt']).catch(() => {
		throw new VaultKeyError('the private key did not open');
	});
	return { hash, privateKey };
}

async function rsaWrap(publicKey: string, data: Uint8Array<ArrayBuffer>) {
	const k = await subtle.importKey('spki', unb64(publicKey), RSA, false, ['encrypt']);
	return '4.' + b64(new Uint8Array(await subtle.encrypt(RSA, k, data)));
}

/** Unwraps an organization key given to the user (types 4 and 6). */
export async function openOrgKey(vault: UnlockedVault, wrapped: string): Promise<VaultKey> {
	const type = wrapped.slice(0, wrapped.indexOf('.'));
	if (type !== '4' && type !== '6') throw new VaultKeyError('not an RSA-encrypted key');
	const ct = unb64(wrapped.slice(2).split('|')[0]);
	try {
		return splitKey(new Uint8Array(await subtle.decrypt(RSA, vault.privateKey, ct)));
	} catch {
		throw new VaultKeyError('the organization key did not open');
	}
}

/** Wraps an organization key for a member's public key (base64 SPKI). */
export const wrapOrgKey = (orgKey: VaultKey, publicKey: string) =>
	rsaWrap(publicKey, concat(orgKey.enc, orgKey.mac) as Uint8Array<ArrayBuffer>);

export const encryptText = (key: VaultKey, text: string) => encrypt(key, utf8(text));

export async function decryptText(key: VaultKey, s: string) {
	return new TextDecoder().decode(await decrypt(key, s));
}

/**
 * Makes a new organization's keys: its key (wrapped for the creator), an
 * RSA key pair (the private key wrapped by the organization key) and the
 * first collection's encrypted name.
 */
export async function newOrganization(publicKey: string, collectionName: string) {
	const orgKey = splitKey(globalThis.crypto.getRandomValues(new Uint8Array(64)));
	const pair = await subtle.generateKey(
		{ ...RSA, modulusLength: 2048, publicExponent: new Uint8Array([1, 0, 1]) },
		true,
		['encrypt', 'decrypt']
	);
	const spki = new Uint8Array(await subtle.exportKey('spki', pair.publicKey));
	const pkcs8 = new Uint8Array(await subtle.exportKey('pkcs8', pair.privateKey));
	return {
		orgKey,
		key: await wrapOrgKey(orgKey, publicKey),
		public_key: b64(spki),
		private_key: await encrypt(orgKey, pkcs8),
		collection_name: await encryptText(orgKey, collectionName)
	};
}
