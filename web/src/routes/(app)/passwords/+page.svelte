<script lang="ts">
	import {
		api,
		errorMessage,
		formatBytes,
		formatDate,
		formatRelative,
		getLocale,
		Icon,
		m,
		PasswordInput,
		prepareMasterPasswordChange,
		UnsupportedKdfError,
		VaultKeyError,
		type User,
		type VaultStatus
	} from '#lib';
	import SharedVaults from './SharedVaults.svelte';
	import TwoFactor from './TwoFactor.svelte';

	// The password vault is served to the Bitwarden apps under /vault; this
	// page sets it up and shows which apps are signed in.
	let status = $state<VaultStatus | null>(null);
	let user = $state<User | null>(null);
	let error = $state('');
	let notice = $state('');
	let copied = $state(false);
	let busy = $state(false);

	async function load() {
		try {
			[status, user] = await Promise.all([api.vault.status(), api.me()]);
		} catch (err) {
			error = errorMessage(err);
		}
	}

	$effect(() => {
		load();
	});

	async function allow() {
		busy = true;
		error = '';
		try {
			await api.vault.openRegistration();
			await load();
		} catch (err) {
			error = errorMessage(err);
		} finally {
			busy = false;
		}
	}

	async function copy() {
		if (!status) return;
		await navigator.clipboard.writeText(status.server_url);
		copied = true;
		setTimeout(() => (copied = false), 2000);
	}

	async function signOut(id: string, name: string) {
		error = '';
		try {
			await api.vault.signOutDevice(id);
			notice = m.vault_signed_out({ name });
			await load();
		} catch (err) {
			error = errorMessage(err);
		}
	}

	// Changing the master password happens in the browser (see vaultcrypto):
	// the server only gets hashes and the re-wrapped vault key.
	const MIN_MASTER = 12;
	const emptyForm = { current: '', next: '', confirm: '', hint: '' };
	let changing = $state(false);
	let mp = $state({ ...emptyForm });
	let mpError = $state('');
	let mpBusy = $state(false);

	function closeChange() {
		changing = false;
		mp = { ...emptyForm };
		mpError = '';
	}

	async function changeMaster(e: SubmitEvent) {
		e.preventDefault();
		if (!status?.kdf || !status.email || mpBusy) return;
		const hint = mp.hint.trim();
		mpError =
			mp.next.length < MIN_MASTER
				? m.vault_master_too_short({ min: MIN_MASTER })
				: mp.next !== mp.confirm
					? m.vault_master_mismatch()
					: mp.next === mp.current
						? m.vault_master_same()
						: hint && hint === mp.next
							? m.vault_master_hint_is_password()
							: '';
		if (mpError) return;
		mpBusy = true;
		notice = '';
		try {
			const change = await prepareMasterPasswordChange(
				status.email,
				status.kdf,
				mp.current,
				mp.next,
				async (hash) => (await api.vault.unlockKey(hash)).user_key
			);
			await api.vault.changeMasterPassword({ ...change, hint });
			closeChange();
			notice = m.vault_master_done();
			await load();
		} catch (err) {
			mpError =
				err instanceof UnsupportedKdfError
					? m.vault_master_unsupported()
					: err instanceof VaultKeyError
						? m.vault_master_key_error()
						: errorMessage(err);
		} finally {
			mpBusy = false;
		}
	}

	const time = (iso: string) =>
		new Intl.DateTimeFormat(getLocale(), { timeStyle: 'short' }).format(new Date(iso));
</script>

<svelte:head>
	<title>{m.vault_title()} · KumoKeep</title>
</svelte:head>

<section class="page">
	<header>
		<h1>{m.vault_title()}</h1>
		<p>{m.vault_intro()}</p>
	</header>

	{#if error}<p class="error" role="alert">{error}</p>{/if}
	{#if notice}<p class="notice" role="status">{notice}</p>{/if}

	{#if status === null}
		{#if !error}<p class="muted">{m.common_loading()}</p>{/if}
	{:else if !status.enabled}
		<div class="card">
			<h2>{m.vault_setup_title()}</h2>
			<ol class="steps">
				<li>
					<p>{m.vault_step_allow()}</p>
					{#if status.registration_open}
						<p class="ok"><Icon name="check" size={16} />{m.vault_allowed_until({ time: time(status.registration_open) })}</p>
					{:else}
						<button type="button" class="btn btn-primary" disabled={busy} onclick={allow}>{m.vault_allow()}</button>
					{/if}
				</li>
				<li>
					<p>{m.vault_step_app()}</p>
					<div class="url">
						<code>{status.server_url}</code>
						<button type="button" class="btn" onclick={copy}><Icon name="copy" size={16} />{copied ? m.vault_copied() : m.vault_copy()}</button>
					</div>
				</li>
				<li>
					<p>{m.vault_step_create({ email: user?.email ?? '' })}</p>
					<p class="warn"><Icon name="alert" size={16} />{m.vault_master_warning()}</p>
				</li>
			</ol>
			<a class="apps" href="https://bitwarden.com/download/" target="_blank" rel="noopener noreferrer">
				<Icon name="external" size={16} />{m.vault_get_apps()}
			</a>
		</div>
	{:else}
		<div class="card">
			<h2><Icon name="shield" />{m.vault_ready()}</h2>
			<p class="muted">
				{m.vault_summary({ items: status.items ?? 0, folders: status.folders ?? 0, date: formatDate(status.created_at ?? '') })}
				{m.vault_signed_in_as({ email: status.email ?? '' })}
				{#if status.attachment_bytes}{m.vault_attachments_used({ size: formatBytes(status.attachment_bytes) })}{/if}
			</p>
			<div class="field">
				<span class="field-label">{m.vault_server_label()}</span>
				<div class="url">
					<code>{status.server_url}</code>
					<button type="button" class="btn" onclick={copy}><Icon name="copy" size={16} />{copied ? m.vault_copied() : m.vault_copy()}</button>
				</div>
			</div>
		</div>

		<h2 class="section">{m.vault_devices()}</h2>
		{#if !status.devices?.length}
			<p class="empty">{m.vault_devices_empty()}</p>
		{:else}
			<ul class="list">
				{#each status.devices as d (d.id)}
					<li class="row">
						<span class="icon"><Icon name={d.type.includes('CLI') ? 'terminal' : d.type.includes('Desktop') ? 'laptop' : d.type === 'Android' || d.type === 'iOS' ? 'phone' : 'globe'} /></span>
						<div class="info">
							<span class="name">{d.name}</span>
							<span class="meta">{m.vault_last_seen({ when: formatRelative(d.last_seen_at) })} · {d.type}</span>
						</div>
						<button type="button" class="btn btn-ghost" onclick={() => signOut(d.id, d.name)}>{m.vault_sign_out()}</button>
					</li>
				{/each}
			</ul>
		{/if}

		<TwoFactor
			{status}
			onchange={(n) => {
				notice = n;
				load();
			}}
		/>

		<SharedVaults {status} />

		<h2 class="section">{m.vault_master_title()}</h2>
		<div class="card">
			<p class="muted">{m.vault_master_intro()}</p>
			{#if status.kdf && status.kdf.type !== 0}
				<p class="muted">{m.vault_master_unsupported()}</p>
			{:else if !changing}
				<div>
					<button type="button" class="btn" onclick={() => (changing = true)}>
						<Icon name="lock" size={16} />{m.vault_master_change()}
					</button>
				</div>
			{:else}
				<form class="master" onsubmit={changeMaster}>
					{#if mpError}<p class="error" role="alert">{mpError}</p>{/if}
					<div class="field">
						<label class="field-label" for="vault-current">{m.vault_master_current()}</label>
						<PasswordInput id="vault-current" bind:value={mp.current} autocomplete="off" required />
					</div>
					<div class="field">
						<label class="field-label" for="vault-new">{m.vault_master_new()}</label>
						<PasswordInput id="vault-new" bind:value={mp.next} autocomplete="new-password" required />
					</div>
					<div class="field">
						<label class="field-label" for="vault-confirm">{m.vault_master_confirm()}</label>
						<PasswordInput id="vault-confirm" bind:value={mp.confirm} autocomplete="new-password" required />
					</div>
					<div class="field">
						<label class="field-label" for="vault-hint">{m.vault_master_hint()}</label>
						<input id="vault-hint" class="input" bind:value={mp.hint} maxlength="200" autocomplete="off" aria-describedby="vault-hint-help" />
						<span class="hint" id="vault-hint-help">{m.vault_master_hint_help()}</span>
					</div>
					<p class="warn"><Icon name="alert" size={16} />{m.vault_master_warning()}</p>
					<div class="actions">
						<button type="submit" class="btn btn-primary" disabled={mpBusy}>
							{mpBusy ? m.vault_master_working() : m.vault_master_change()}
						</button>
						<button type="button" class="btn btn-ghost" disabled={mpBusy} onclick={closeChange}>{m.vault_cancel()}</button>
					</div>
				</form>
			{/if}
		</div>
	{/if}
</section>

<style>
	.page {
		max-width: 720px;
		display: flex;
		flex-direction: column;
		gap: 20px;
	}
	header {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	h1 {
		font-size: 24px;
		font-weight: 700;
		letter-spacing: -0.02em;
	}
	h2 {
		font-size: 17px;
		display: flex;
		align-items: center;
		gap: 8px;
	}
	h2 :global(.icon) {
		color: var(--success);
	}
	.section {
		margin-top: 8px;
	}
	header p,
	.muted {
		color: var(--muted);
	}
	.card {
		display: flex;
		flex-direction: column;
		gap: 14px;
		padding: 20px;
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
	}
	.steps {
		margin: 0;
		padding-left: 20px;
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	.steps li {
		display: flex;
		flex-direction: column;
		gap: 8px;
		align-items: flex-start;
	}
	.url {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
	}
	code {
		font: 500 13px var(--mono);
		padding: 8px 10px;
		border-radius: var(--radius);
		background: #1a1e24;
		border: 1px solid var(--line-strong);
		user-select: all;
	}
	.ok {
		display: flex;
		align-items: center;
		gap: 6px;
		color: var(--success);
		font-size: 13px;
	}
	.warn {
		display: flex;
		gap: 8px;
		align-items: flex-start;
		padding: 10px 12px;
		border-radius: var(--radius);
		background: #2a2414;
		color: #f2cf8a;
		font-size: 13px;
	}
	.warn :global(.icon) {
		margin-top: 2px;
	}
	.master {
		display: flex;
		flex-direction: column;
		gap: 14px;
		max-width: 420px;
	}
	.actions {
		display: flex;
		gap: 8px;
	}
	.apps {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		font-size: 13px;
	}
	.notice {
		padding: 10px 12px;
		border-radius: var(--radius);
		background: var(--raised);
		font-size: 13px;
	}
	.empty {
		padding: 24px;
		border: 1px dashed var(--line-strong);
		border-radius: var(--radius-lg);
		text-align: center;
		color: var(--muted);
	}
	.list {
		list-style: none;
		margin: 0;
		padding: 0;
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
	}
	.row {
		display: flex;
		align-items: center;
		gap: 14px;
		padding: 14px 16px;
	}
	.row + .row {
		border-top: 1px solid var(--line);
	}
	.icon {
		width: 40px;
		height: 40px;
		flex: none;
		border-radius: var(--radius);
		background: var(--raised);
		display: flex;
		align-items: center;
		justify-content: center;
		color: var(--accent);
	}
	.info {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 3px;
	}
	.name {
		font-weight: 600;
	}
	.meta {
		font-size: 13px;
		color: var(--muted);
	}
</style>
