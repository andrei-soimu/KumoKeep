<script lang="ts">
	import { onMount } from 'svelte';
	import Icon from '$web/lib/Icon.svelte';
	import { m } from '../paraglide/messages.js';
	import { app, errorInfo, type Status, type VaultFile } from './api';
	import { ago, errorText, tildify } from './format';

	// Password vault backups: the daemon makes one a day; here they can be
	// listed, made now, exported (decrypted in this app) and restored (by the
	// daemon, which has the sign-in). Passwords typed here are sent once and
	// cleared.

	let { status, now }: { status: Status; now: number } = $props();

	let files = $state<VaultFile[]>([]);
	let dir = $state('');
	let chosen = $state('');
	let busy = $state('');
	let error = $state('');
	let done = $state('');
	let problems = $state<string[]>([]);
	let shownIn = $state(''); // the card the messages belong to

	let master = $state('');
	let protect = $state(true);
	let exportPw = $state('');
	let exportPw2 = $state('');
	let restoreMaster = $state('');
	let current = $state('');
	let confirmRestore = $state(false);

	const vault = $derived(status.vault);
	const notAllowed = $derived(vault?.error?.code === 'vault_not_allowed');
	const noAccount = $derived(vault?.error?.code === 'vault_no_account');
	const lastBackup = $derived(vault?.last_backup);

	async function load() {
		try {
			const res = await app.vaultBackups();
			files = res.files ?? [];
			dir = res.dir;
			if (!files.some((f) => f.path === chosen)) chosen = files[0]?.path ?? '';
		} catch (e) {
			shownIn = 'backup';
			error = errorText(errorInfo(e));
		}
	}

	onMount(load);

	// A new backup shows in the status: reload the list.
	$effect(() => {
		if (lastBackup) load();
	});

	async function act(what: string, f: () => Promise<void>) {
		busy = shownIn = what;
		error = '';
		done = '';
		problems = [];
		try {
			await f();
		} catch (e) {
			error = errorText(errorInfo(e));
		} finally {
			busy = '';
		}
	}

	function when(iso: string): string {
		return new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
	}

	function size(n: number): string {
		return n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : `${Math.max(1, Math.round(n / 1024))} kB`;
	}

	const exportMismatch = $derived(protect && exportPw2 !== '' && exportPw !== exportPw2);
	const canExport = $derived(
		!!chosen && master !== '' && (!protect || (exportPw !== '' && exportPw === exportPw2))
	);

	async function exportNow() {
		await act('export', async () => {
			const res = await app.vaultExport(chosen, master, protect ? exportPw : '');
			if (!res.path) return; // cancelled
			done = m.vault_exported({ items: res.items, folders: res.folders, path: tildify(res.path) });
			if (!protect) done += ' ' + m.vault_exported_plain();
			problems = res.problems ?? [];
			master = exportPw = exportPw2 = '';
		});
	}

	async function restoreNow() {
		confirmRestore = false;
		await act('restore', async () => {
			const res = await app.vaultRestore(chosen, restoreMaster, current);
			done = m.vault_restored({ items: res.items, folders: res.folders });
			problems = res.problems ?? [];
			restoreMaster = current = '';
		});
	}
</script>

{#snippet messages(card: string)}
	{#if shownIn === card}
		{#if error}<p class="error" role="alert">{error}</p>{/if}
		{#if done}<p class="notice" role="status">{done}</p>{/if}
		{#if problems.length}
			<div class="notice warn block">
				<span>{m.vault_problems()}</span>
				<ul class="selectable">
					{#each problems as p (p)}<li>{p}</li>{/each}
				</ul>
			</div>
		{/if}
	{/if}
{/snippet}

<div class="stack">

	<section class="card stack">
		<h2>{m.vault_title()}</h2>
		<p class="muted">{m.vault_intro()}</p>
		{#if notAllowed}
			<div class="notice warn block">
				<strong>{m.vault_not_allowed_title()}</strong>
				<span>{m.vault_not_allowed_body()}</span>
			</div>
		{:else if noAccount}
			<p class="notice">{m.vault_no_account()}</p>
		{:else}
			<p>
				{#if vault?.backing}{m.vault_backing()}
				{:else if lastBackup}{m.vault_last({ when: ago(lastBackup, now) })}
				{:else}{m.vault_never()}{/if}
			</p>
			{#if vault?.error}<p class="error">{errorText(vault.error)}</p>{/if}
		{/if}
		<div class="row">
			<button
				class="btn"
				disabled={!!busy || vault?.backing || notAllowed}
				onclick={() =>
					act('backup', async () => {
						await app.vaultBackupNow();
						done = m.vault_backed_up();
						await load();
					})}
			>
				<Icon name="refresh" size={16} />{busy === 'backup' ? m.common_working() : m.vault_backup_now()}
			</button>
		</div>
		{@render messages('backup')}
	</section>

	{#if files.length}
		<section class="card stack">
			<h2>{m.vault_backups()}</h2>
			<label class="field">
				<span class="field-label">{m.vault_choose()}</span>
				<select class="input" bind:value={chosen}>
					{#each files as f (f.path)}
						<option value={f.path}>{when(f.time)} · {size(f.size)}</option>
					{/each}
				</select>
			</label>
			<p class="hint selectable">{m.vault_folder({ dir: tildify(dir) })}</p>
		</section>

		<section class="card stack">
			<h2>{m.vault_export_title()}</h2>
			<p class="muted">{m.vault_export_body()}</p>
			<form
				class="stack"
				onsubmit={(e) => {
					e.preventDefault();
					if (canExport) exportNow();
				}}
			>
				<label class="field">
					<span class="field-label">{m.vault_master()}</span>
					<input class="input" type="password" autocomplete="off" bind:value={master} />
				</label>
				<label class="check">
					<input type="checkbox" bind:checked={protect} />
					<span>
						{m.vault_export_protect()}
						<span class="hint">{m.vault_export_protect_hint()}</span>
					</span>
				</label>
				{#if protect}
					<label class="field">
						<span class="field-label">{m.vault_export_password()}</span>
						<input class="input" type="password" autocomplete="new-password" bind:value={exportPw} />
					</label>
					<label class="field">
						<span class="field-label">{m.vault_export_password_again()}</span>
						<input
							class="input"
							type="password"
							autocomplete="new-password"
							bind:value={exportPw2}
							aria-invalid={exportMismatch}
						/>
						{#if exportMismatch}<span class="error">{m.vault_export_mismatch()}</span>{/if}
					</label>
				{/if}
				<div class="row">
					<button class="btn btn-primary" type="submit" disabled={!!busy || !canExport}>
						<Icon name="download" size={16} />{busy === 'export' ? m.common_working() : m.vault_export_button()}
					</button>
				</div>
			</form>
			{@render messages('export')}
		</section>

		<section class="card stack">
			<h2>{m.vault_restore_title()}</h2>
			<p class="muted">{m.vault_restore_body()}</p>
			<form
				class="stack"
				onsubmit={(e) => {
					e.preventDefault();
					if (restoreMaster) confirmRestore = true;
				}}
			>
				<label class="field">
					<span class="field-label">{m.vault_master()}</span>
					<input class="input" type="password" autocomplete="off" bind:value={restoreMaster} />
				</label>
				<label class="field">
					<span class="field-label">{m.vault_current()}</span>
					<input class="input" type="password" autocomplete="off" bind:value={current} />
					<span class="hint">{m.vault_current_hint()}</span>
				</label>
				{#if confirmRestore}
					<div class="notice block">
						<span>{m.vault_restore_confirm()}</span>
						<div class="row">
							<button class="btn btn-primary" type="button" disabled={!!busy} onclick={restoreNow}>
								{m.vault_restore_button()}
							</button>
							<button class="btn btn-ghost" type="button" onclick={() => (confirmRestore = false)}>
								{m.common_cancel()}
							</button>
						</div>
					</div>
				{:else}
					<div class="row">
						<button class="btn" type="submit" disabled={!!busy || !restoreMaster || notAllowed}>
							<Icon name="restore" size={16} />{busy === 'restore' ? m.common_working() : m.vault_restore_button()}
						</button>
					</div>
				{/if}
			</form>
			{@render messages('restore')}
		</section>
	{/if}
</div>

<style>
	h2 {
		font-size: 15px;
	}
	.block {
		flex-direction: column;
		align-items: flex-start;
	}
	ul {
		margin: 0;
		padding-left: 18px;
		font-size: 13px;
	}
	.check {
		display: flex;
		gap: 10px;
		align-items: flex-start;
		cursor: pointer;
	}
	.check input {
		margin-top: 3px;
		accent-color: var(--accent);
	}
	.check > span {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
</style>
