// The window's link to kumokeep-desktop's Go side (App in
// cmd/kumokeep-desktop/app.go), which talks to the sync daemon. Types
// follow internal/control.
import { Call, Events } from '@wailsio/runtime';

export type ErrorInfo = { code: string; message?: string; detail?: string };

export type DaemonState = 'connecting' | 'running' | 'stopped';
export type SyncState = 'idle' | 'syncing' | 'paused' | 'offline' | 'signed_out';

export type Pair = {
	id: string;
	local: string;
	remote: string;
	last_sync?: string;
	error?: ErrorInfo;
	held_local?: number;
	held_remote?: number;
	conflicts: string[];
};

export type Activity = {
	time: string;
	pair: string;
	kind: string;
	path: string;
	from?: string;
	error?: string;
};

export type Status = {
	version: string;
	server?: string;
	device_name?: string;
	tokens_in_file?: boolean;
	state: SyncState;
	error?: ErrorInfo;
	login?: { server: string; url?: string; error?: ErrorInfo };
	last_pass?: string;
	pairs: Pair[];
	activity: Activity[];
	vault?: { last_backup?: string; backing?: boolean; error?: ErrorInfo };
};

export type VaultFile = { path: string; time: string; size: number };
export type VaultBackups = { dir: string; files: VaultFile[] | null };
export type VaultExportResult = { path: string; items: number; folders: number; problems?: string[] };
export type VaultRestoreResult = { items: number; folders: number; problems?: string[] };

export type AppState = { daemon: DaemonState; status: Status | null };
export type Info = { language: string; hostname: string; home: string; version: string };
export type AddDefaultsResult = { added: Pair[]; skipped?: { local: string; error: ErrorInfo }[] };

function call<T = void>(method: string, ...args: unknown[]): Promise<T> {
	return Call.ByName(`main.App.${method}`, ...args) as Promise<T>;
}

export const app = {
	state: () => call<AppState>('State'),
	info: () => call<Info>('Info'),
	syncNow: () => call('SyncNow'),
	pause: () => call('Pause'),
	resume: () => call('Resume'),
	login: (server: string, deviceName: string) => call<string>('Login', server, deviceName),
	cancelLogin: () => call('CancelLogin'),
	logout: () => call('Logout'),
	addPair: (local: string, remote: string) => call<Pair>('AddPair', local, remote),
	addDefaults: () => call<AddDefaultsResult>('AddDefaults'),
	removePair: (id: string) => call('RemovePair', id),
	allowDeletes: (id: string) => call('AllowDeletes', id),
	remoteFolders: () => call<string[] | null>('RemoteFolders'),
	chooseFolder: () => call<string>('ChooseFolder'),
	open: (path: string) => call('Open', path),
	showInFolder: (path: string) => call('ShowInFolder', path),
	openURL: (url: string) => call('OpenURL', url),
	openWeb: () => call('OpenWeb'),
	startService: () => call('StartService'),
	autostart: () => call<boolean>('Autostart'),
	setAutostart: (on: boolean) => call('SetAutostart', on),
	vaultBackups: () => call<VaultBackups>('VaultBackups'),
	vaultBackupNow: () => call<VaultFile>('VaultBackupNow'),
	vaultExport: (backup: string, masterPassword: string, exportPassword: string) =>
		call<VaultExportResult>('VaultExport', backup, masterPassword, exportPassword),
	vaultRestore: (backup: string, backupPassword: string, currentPassword: string) =>
		call<VaultRestoreResult>('VaultRestore', backup, backupPassword, currentPassword)
};

/** Follows the daemon's state; returns a function that stops following. */
export function onState(fn: (s: AppState) => void): () => void {
	return Events.On('state', (ev) => fn(ev.data as AppState));
}

/** The daemon's error behind a failed call (Go's error is the cause). */
export function errorInfo(e: unknown): ErrorInfo {
	const cause = (e as { cause?: unknown })?.cause;
	if (cause && typeof cause === 'object' && 'code' in cause) return cause as ErrorInfo;
	return { code: 'internal', message: e instanceof Error ? e.message : String(e) };
}
