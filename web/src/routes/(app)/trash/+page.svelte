<script lang="ts">
	import { api, errorMessage, formatBytes, formatDate, Icon, m, type TrashItem } from '#lib';

	const RETENTION_DAYS = 30; // server: files.TrashRetention

	let items = $state<TrashItem[] | null>(null);
	let error = $state('');
	let notice = $state('');
	let busy = $state(false);
	let selected = $state(new Set<string>());
	let lastToggled = '';

	const allSelected = $derived(!!items?.length && items.every((it) => selected.has(it.id)));

	async function load() {
		try {
			items = (await api.trash.list()).items;
			// Keep only what's still in the trash selected.
			const ids = new Set(items.map((it) => it.id));
			selected = new Set([...selected].filter((id) => ids.has(id)));
		} catch (err) {
			error = errorMessage(err);
		}
	}

	$effect(() => {
		load();
	});

	/** Shift-click selects the range from the last one ticked. */
	function toggle(id: string, range: boolean) {
		const s = new Set(selected);
		const list = items ?? [];
		const a = list.findIndex((it) => it.id === lastToggled);
		const b = list.findIndex((it) => it.id === id);
		const on = !s.has(id);
		if (range && a >= 0 && b >= 0) {
			for (const it of list.slice(Math.min(a, b), Math.max(a, b) + 1)) {
				if (on) s.add(it.id);
				else s.delete(it.id);
			}
		} else if (on) s.add(id);
		else s.delete(id);
		lastToggled = id;
		selected = s;
	}

	function toggleAll() {
		selected = allSelected ? new Set() : new Set(items?.map((it) => it.id));
	}

	/** Runs fn on each id, one at a time; returns how many worked. */
	async function each(ids: string[], fn: (id: string) => Promise<unknown>) {
		let done = 0;
		for (const id of ids) {
			try {
				await fn(id);
				done++;
			} catch (err) {
				error = errorMessage(err);
			}
		}
		return done;
	}

	async function run(work: () => Promise<void>) {
		error = notice = '';
		busy = true;
		try {
			await work();
		} catch (err) {
			error = errorMessage(err);
		} finally {
			busy = false;
			await load();
		}
	}

	function restore(it: TrashItem) {
		return run(async () => {
			const n = await api.trash.restore(it.id);
			notice = m.trash_restored({ name: n.name, path: n.path });
		});
	}

	function purge(it: TrashItem) {
		if (!confirm(m.trash_delete_confirm({ name: it.name }))) return;
		return run(() => api.trash.purge(it.id));
	}

	function restoreSelected() {
		const ids = [...selected];
		return run(async () => {
			const n = await each(ids, (id) => api.trash.restore(id));
			if (n) notice = m.trash_restored_many({ count: n });
		});
	}

	function purgeSelected() {
		const ids = [...selected];
		if (!confirm(m.trash_delete_selected_confirm({ count: ids.length }))) return;
		return run(async () => {
			const n = await each(ids, (id) => api.trash.purge(id));
			if (n) notice = m.trash_deleted_many({ count: n });
		});
	}

	function emptyTrash() {
		if (!items?.length || !confirm(m.trash_empty_confirm({ count: items.length }))) return;
		return run(async () => {
			const { deleted } = await api.trash.empty();
			selected = new Set();
			notice = m.trash_deleted_many({ count: deleted });
		});
	}
</script>

<svelte:head>
	<title>{m.trash_title()} · KumoKeep</title>
</svelte:head>

<section class="page">
	<header>
		<div class="title-row">
			<h1>{m.trash_title()}</h1>
			{#if items?.length}
				<button type="button" class="btn danger-btn" onclick={emptyTrash} disabled={busy}>
					<Icon name="trash" size={16} />{m.trash_empty_button()}
				</button>
			{/if}
		</div>
		<p>{m.trash_intro({ days: RETENTION_DAYS })}</p>
	</header>

	{#if error}<p class="error" role="alert">{error}</p>{/if}
	{#if notice}<p class="notice" role="status">{notice}</p>{/if}

	{#if items === null}
		<p class="muted">{m.common_loading()}</p>
	{:else if items.length === 0}
		<p class="empty">{m.trash_empty()}</p>
	{:else}
		<div class="list" aria-busy={busy}>
			<div class="row head">
				<input type="checkbox" checked={allSelected} indeterminate={selected.size > 0 && !allSelected} onchange={toggleAll} aria-label={m.trash_select_all()} />
				{#if selected.size}
					<span class="count">{m.trash_selected({ count: selected.size })}</span>
					<span class="spacer"></span>
					<button type="button" class="btn small" onclick={restoreSelected} disabled={busy}>
						<Icon name="restore" size={14} />{m.trash_restore()}
					</button>
					<button type="button" class="btn small danger-btn" onclick={purgeSelected} disabled={busy}>
						{m.trash_delete_forever()}
					</button>
					<button type="button" class="icon-btn" aria-label={m.trash_clear_selection()} title={m.trash_clear_selection()} onclick={() => (selected = new Set())}>
						<Icon name="close" />
					</button>
				{:else}
					<span class="count muted">{m.trash_select_all()}</span>
				{/if}
			</div>
			<ul>
				{#each items as it (it.id)}
					<li class="row" class:on={selected.has(it.id)}>
						<input
							type="checkbox"
							checked={selected.has(it.id)}
							onclick={(e) => {
								e.preventDefault();
								toggle(it.id, e.shiftKey);
							}}
							aria-label={m.trash_select({ name: it.name })}
						/>
						<span class="icon"><Icon name={it.kind === 'dir' ? 'folder' : 'file'} /></span>
						<div class="info">
							<span class="name">{it.name}</span>
							<span class="meta">
								{it.original_path} · {m.trash_deleted_on({ date: formatDate(it.trashed_at) })}{it.kind === 'file' ? ` · ${formatBytes(it.size)}` : ''}
							</span>
						</div>
						<button type="button" class="btn" onclick={() => restore(it)} disabled={busy}>
							<Icon name="restore" />{m.trash_restore()}
						</button>
						<button type="button" class="btn btn-ghost danger" onclick={() => purge(it)} disabled={busy}>
							{m.trash_delete_forever()}
						</button>
					</li>
				{/each}
			</ul>
		</div>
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
	.title-row {
		display: flex;
		align-items: center;
		gap: 12px;
		flex-wrap: wrap;
		justify-content: space-between;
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
	ul {
		list-style: none;
		margin: 0;
		padding: 0;
	}
	.list {
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
		overflow: hidden;
	}
	.row {
		display: flex;
		align-items: center;
		gap: 12px;
		padding: 12px 16px;
	}
	ul .row {
		border-top: 1px solid var(--line);
	}
	.row.on {
		background: var(--selected);
	}
	.head {
		min-height: 48px;
		padding-top: 8px;
		padding-bottom: 8px;
		flex-wrap: wrap;
	}
	.count {
		font-size: 13px;
		font-weight: 600;
	}
	.count.muted {
		font-weight: 400;
	}
	.spacer {
		flex: 1;
	}
	input[type='checkbox'] {
		width: 16px;
		height: 16px;
		margin: 0;
		accent-color: var(--accent);
		flex: none;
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
	.danger:hover,
	.danger-btn:hover:not(:disabled) {
		color: var(--danger);
	}
</style>
