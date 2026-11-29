<script lang="ts">
	import { api, type AppPassword, type CreatedAppPassword } from './api';
	import { errorMessage, formatDate, formatRelative } from './i18n';
	import Icon from './Icon.svelte';
	import { m } from './paraglide/messages.js';

	// App passwords for WebDAV clients: create one per app, see it once, revoke any time.
	let items = $state<AppPassword[] | null>(null);
	let name = $state('');
	let created = $state<CreatedAppPassword | null>(null);
	let copied = $state('');
	let error = $state('');
	let busy = $state(false);

	async function load() {
		try {
			items = (await api.appPasswords.list()).app_passwords;
		} catch (err) {
			error = errorMessage(err);
		}
	}

	$effect(() => {
		load();
	});

	async function create(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		busy = true;
		try {
			created = await api.appPasswords.create(name.trim());
			name = '';
			await load();
		} catch (err) {
			error = errorMessage(err);
		} finally {
			busy = false;
		}
	}

	async function revoke(a: AppPassword) {
		if (!confirm(m.app_passwords_revoke_confirm({ name: a.name }))) return;
		error = '';
		try {
			await api.appPasswords.revoke(a.id);
			items = items?.filter((x) => x.id !== a.id) ?? null;
		} catch (err) {
			error = errorMessage(err);
		}
	}

	async function copy(key: string, value: string) {
		try {
			await navigator.clipboard.writeText(value);
			copied = key;
			setTimeout(() => copied === key && (copied = ''), 2000);
		} catch {
			// Clipboard blocked: the value is selectable on screen.
		}
	}
</script>

<section class="block">
	<header>
		<h2>{m.app_passwords_title()}</h2>
		<p>{m.app_passwords_intro()}</p>
	</header>

	{#if error}<p class="error" role="alert">{error}</p>{/if}

	{#if created}
		<div class="created" role="status">
			<p class="created-title">{m.app_passwords_created_title({ name: created.app_password.name })}</p>
			<p class="hint">{m.app_passwords_shown_once()}</p>
			<dl>
				{#each [['server', m.app_passwords_server(), created.webdav_url], ['user', m.app_passwords_username(), created.username], ['password', m.app_passwords_password(), created.password]] as [key, label, value] (key)}
					<dt>{label}</dt>
					<dd>
						<code>{value}</code>
						<button type="button" class="btn btn-ghost small" onclick={() => copy(key, value)}>
							{copied === key ? m.app_passwords_copied() : m.app_passwords_copy()}
						</button>
					</dd>
				{/each}
			</dl>
			<button type="button" class="btn" onclick={() => (created = null)}>{m.app_passwords_done()}</button>
		</div>
	{/if}

	<form class="create" onsubmit={create}>
		<label class="field grow">
			<span class="field-label">{m.app_passwords_name_label()}</span>
			<input class="input" bind:value={name} maxlength="64" placeholder={m.app_passwords_name_placeholder()} required />
		</label>
		<button type="submit" class="btn btn-primary" disabled={busy || !name.trim()}>{m.app_passwords_create()}</button>
	</form>

	{#if items && items.length === 0}
		<p class="muted">{m.app_passwords_empty()}</p>
	{:else if items}
		<ul class="list">
			{#each items as a (a.id)}
				<li class="row">
					<span class="icon"><Icon name="lock" /></span>
					<div class="info">
						<span class="name">{a.name}</span>
						<span class="meta">
							{a.last_used_at ? m.app_passwords_last_used({ when: formatRelative(a.last_used_at) }) : m.app_passwords_never_used()}
							· {m.app_passwords_created_on({ date: formatDate(a.created_at) })}
						</span>
					</div>
					<button type="button" class="btn btn-ghost" onclick={() => revoke(a)}>{m.app_passwords_revoke()}</button>
				</li>
			{/each}
		</ul>
	{/if}
</section>

<style>
	.block {
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	header {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	h2 {
		font-size: 18px;
		font-weight: 700;
	}
	header p,
	.muted {
		color: var(--muted);
	}
	.create {
		display: flex;
		align-items: flex-end;
		gap: 10px;
	}
	.grow {
		flex: 1;
	}
	.created {
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 10px;
		padding: 16px;
		border-radius: var(--radius-lg);
		border: 1px solid var(--accent);
		background: var(--selected);
	}
	.created-title {
		font-weight: 600;
	}
	dl {
		display: grid;
		grid-template-columns: auto 1fr;
		gap: 8px 16px;
		align-items: center;
		margin: 0;
		width: 100%;
	}
	dt {
		font-size: 13px;
		color: var(--muted);
	}
	dd {
		margin: 0;
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
	}
	code {
		font: 500 13px var(--mono);
		color: var(--text);
		word-break: break-all;
		user-select: all;
	}
	.btn.small {
		height: 28px;
		padding: 0 10px;
		font-size: 12px;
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
		padding: 12px 16px;
	}
	.row + .row {
		border-top: 1px solid var(--line);
	}
	.icon {
		color: var(--muted);
		display: flex;
	}
	.info {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.name {
		font-weight: 600;
	}
	.meta {
		font-size: 13px;
		color: var(--muted);
	}
</style>
