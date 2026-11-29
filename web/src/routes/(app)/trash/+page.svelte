<script lang="ts">
	import { api, errorMessage, formatBytes, formatDate, Icon, m, type TrashItem } from '#lib';

	const RETENTION_DAYS = 30; // server: files.TrashRetention

	let items = $state<TrashItem[] | null>(null);
	let error = $state('');
	let notice = $state('');

	async function load() {
		try {
			items = (await api.trash.list()).items;
		} catch (err) {
			error = errorMessage(err);
		}
	}

	$effect(() => {
		load();
	});

	async function restore(it: TrashItem) {
		error = notice = '';
		try {
			const n = await api.trash.restore(it.id);
			notice = m.trash_restored({ name: n.name, path: n.path });
			await load();
		} catch (err) {
			error = errorMessage(err);
		}
	}

	async function purge(it: TrashItem) {
		if (!confirm(m.trash_delete_confirm({ name: it.name }))) return;
		error = notice = '';
		try {
			await api.trash.purge(it.id);
			await load();
		} catch (err) {
			error = errorMessage(err);
		}
	}
</script>

<svelte:head>
	<title>{m.trash_title()} · KumoKeep</title>
</svelte:head>

<section class="page">
	<header>
		<h1>{m.trash_title()}</h1>
		<p>{m.trash_intro({ days: RETENTION_DAYS })}</p>
	</header>

	{#if error}<p class="error" role="alert">{error}</p>{/if}
	{#if notice}<p class="notice" role="status">{notice}</p>{/if}

	{#if items === null}
		<p class="muted">{m.common_loading()}</p>
	{:else if items.length === 0}
		<p class="empty">{m.trash_empty()}</p>
	{:else}
		<ul class="list">
			{#each items as it (it.id)}
				<li class="row">
					<span class="icon"><Icon name={it.kind === 'dir' ? 'folder' : 'file'} /></span>
					<div class="info">
						<span class="name">{it.name}</span>
						<span class="meta">
							{it.original_path} · {m.trash_deleted_on({ date: formatDate(it.trashed_at) })}{it.kind === 'file' ? ` · ${formatBytes(it.size)}` : ''}
						</span>
					</div>
					<button type="button" class="btn" onclick={() => restore(it)}>
						<Icon name="restore" />{m.trash_restore()}
					</button>
					<button type="button" class="btn btn-ghost danger" onclick={() => purge(it)}>
						{m.trash_delete_forever()}
					</button>
				</li>
			{/each}
		</ul>
	{/if}
</section>

<style>
	.page {
		max-width: 820px;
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
	header p,
	.muted {
		color: var(--muted);
	}
	.empty {
		padding: 24px;
		border: 1px dashed var(--line-strong);
		border-radius: var(--radius-lg);
		text-align: center;
		color: var(--muted);
	}
	.notice {
		padding: 10px 12px;
		border-radius: var(--radius);
		background: var(--surface-2);
		color: var(--success);
		font-size: 13px;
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
		gap: 12px;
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
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.meta {
		font-size: 12px;
		color: var(--muted);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.danger:hover {
		color: var(--danger);
	}
</style>
