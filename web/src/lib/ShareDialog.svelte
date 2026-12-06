<script lang="ts">
	import { api, type Album, type FileNode, type Share } from './api';
	import { errorMessage, formatDate } from './i18n';
	import Icon from './Icon.svelte';
	import { m } from './paraglide/messages.js';
	import ShareLinkRow from './ShareLinkRow.svelte';

	// Create and manage share links for one file, folder or album.
	let {
		node = null,
		album = null,
		onclose
	}: { node?: FileNode | null; album?: Album | null; onclose: () => void } = $props();
	const target = $derived(node ?? album);
	const list = () => (node ? api.shares.forNode(node.id) : api.shares.forAlbum(album!.id));

	let dialog: HTMLDialogElement | undefined = $state();
	let shares = $state<Share[] | null>(null);
	let usePassword = $state(false);
	let password = $state('');
	let useExpiry = $state(false);
	let expiryDate = $state('');
	let error = $state('');
	let busy = $state(false);

	const tomorrow = () => {
		const d = new Date(Date.now() + 86400000);
		return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
	};

	$effect(() => {
		if (!target || !dialog) return;
		shares = null;
		error = '';
		usePassword = useExpiry = false;
		password = '';
		expiryDate = tomorrow();
		dialog.showModal();
		list()
			.then((r) => (shares = r.shares))
			.catch((err) => (error = errorMessage(err)));
	});

	async function create(e: SubmitEvent) {
		e.preventDefault();
		if (!target) return;
		error = '';
		busy = true;
		try {
			const opts: { password?: string; expires_at?: string } = {};
			if (usePassword) opts.password = password;
			// The link works until the end of the chosen day, in the owner's time zone.
			if (useExpiry && expiryDate) opts.expires_at = new Date(`${expiryDate}T23:59:59`).toISOString();
			const sh = node ? await api.shares.create(node.id, opts) : await api.shares.createForAlbum(album!.id, opts);
			shares = [sh, ...(shares ?? [])];
			usePassword = useExpiry = false;
			password = '';
		} catch (err) {
			error = errorMessage(err);
		} finally {
			busy = false;
		}
	}

	async function revoke(sh: Share) {
		error = '';
		try {
			await api.shares.revoke(sh.id);
			shares = shares?.filter((x) => x.id !== sh.id) ?? null;
		} catch (err) {
			error = errorMessage(err);
		}
	}
</script>

<dialog bind:this={dialog} onclose={onclose} aria-labelledby="share-title">
	{#if target}
		<header>
			<h2 id="share-title">{m.share_dialog_title({ name: target.name })}</h2>
			<button type="button" class="icon-btn" aria-label={m.share_close()} onclick={() => dialog?.close()}>
				<Icon name="close" />
			</button>
		</header>
		<p class="note">
			{!node ? m.share_note_album() : node.kind === 'dir' ? m.share_note_folder() : m.share_note_file()}
		</p>

		{#if error}<p class="error" role="alert">{error}</p>{/if}

		{#if shares && shares.length > 0}
			<ul class="links">
				{#each shares as sh (sh.id)}
					<ShareLinkRow share={sh} onrevoke={() => revoke(sh)} />
				{/each}
			</ul>
		{/if}

		<form class="create" onsubmit={create}>
			<label class="check">
				<input type="checkbox" bind:checked={usePassword} />
				{m.share_option_password()}
			</label>
			{#if usePassword}
				<input
					class="input"
					type="password"
					autocomplete="new-password"
					bind:value={password}
					minlength="6"
					required
					aria-label={m.share_password_label()}
					placeholder={m.share_password_label()}
				/>
			{/if}
			<label class="check">
				<input type="checkbox" bind:checked={useExpiry} />
				{m.share_option_expiry()}
			</label>
			{#if useExpiry}
				<input class="input" type="date" bind:value={expiryDate} min={tomorrow()} required aria-label={m.share_expiry_label()} />
				{#if expiryDate}<span class="hint">{m.share_expiry_hint({ date: formatDate(new Date(`${expiryDate}T23:59:59`).toISOString()) })}</span>{/if}
			{/if}
			<button type="submit" class="btn btn-primary" disabled={busy}>
				<Icon name="link" />{m.share_create()}
			</button>
		</form>
	{/if}
</dialog>

<style>
	dialog {
		width: min(560px, calc(100vw - 32px));
		padding: 20px;
		border-radius: 16px;
		border: 1px solid var(--line-strong);
		background: var(--surface);
		color: var(--text);
		box-shadow: 0 24px 64px rgb(0 0 0 / 0.5);
	}
	dialog::backdrop {
		background: rgb(0 0 0 / 0.55);
	}
	header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
	}
	h2 {
		font-size: 17px;
		font-weight: 700;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.note {
		margin: 6px 0 16px;
		color: var(--muted);
		font-size: 13px;
	}
	.links {
		list-style: none;
		margin: 0 0 16px;
		padding: 0;
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
	}
	.create {
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 10px;
	}
	.create .input {
		height: 38px;
		max-width: 280px;
	}
	.check {
		display: flex;
		align-items: center;
		gap: 8px;
		color: var(--text-2);
		cursor: pointer;
	}
	.check input {
		accent-color: var(--accent);
	}
	.error {
		margin-bottom: 12px;
	}
</style>
