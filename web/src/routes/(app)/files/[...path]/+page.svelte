<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import {
		api,
		ApiError,
		errorMessage,
		formatBytes,
		formatDate,
		getLocale,
		Icon,
		m,
		ShareDialog,
		uploads,
		type FileNode,
		type Usage
	} from '#lib';

	// /files/Photos/2026 shows the folder "/Photos/2026".
	const folderPath = $derived('/' + (page.params.path ?? ''));
	const NODE_TYPE = 'application/x-kumokeep-node';

	let folder = $state<FileNode | null>(null);
	let children = $state<FileNode[]>([]);
	let usage = $state<Usage | null>(null);
	let loading = $state(true);
	let error = $state('');
	let toast = $state<{ text: string; undo?: () => void } | null>(null);
	let toastTimer: ReturnType<typeof setTimeout> | undefined;

	let creating = $state(false);
	let newName = $state('');
	let renamingId = $state<string | null>(null);
	let renameValue = $state('');
	let dropActive = $state(false);
	let dropTargetId = $state<string | null>(null);
	let fileInput: HTMLInputElement | undefined = $state();
	let sharing = $state<FileNode | null>(null);

	function hrefFor(path: string): string {
		return '/files' + path.split('/').map(encodeURIComponent).join('/').replace(/\/$/, '');
	}

	// Locale-aware, numbers in order ("2" before "10"), folders first.
	const sorted = $derived.by(() => {
		const collator = new Intl.Collator(getLocale(), { numeric: true, sensitivity: 'base' });
		return [...children].sort(
			(a, b) => (a.kind === b.kind ? 0 : a.kind === 'dir' ? -1 : 1) || collator.compare(a.name, b.name)
		);
	});

	const crumbs = $derived.by(() => {
		const out: { name: string; path: string }[] = [{ name: m.nav_files(), path: '/' }];
		if (!folder || folder.path === '/') return out;
		const parts = folder.path.split('/').slice(1);
		parts.forEach((name, i) => out.push({ name, path: '/' + parts.slice(0, i + 1).join('/') }));
		return out;
	});

	// Dropping a row on a breadcrumb moves it to that ancestor folder.
	async function dropOnCrumb(e: DragEvent, c: { name: string; path: string }) {
		if (!isNode(e)) return;
		e.preventDefault();
		dropTargetId = null;
		const id = e.dataTransfer!.getData(NODE_TYPE);
		try {
			const dest = await api.files.resolve(c.path);
			move(id, { id: dest.id, name: c.name });
		} catch (err) {
			error = errorMessage(err);
		}
	}

	let loadSeq = 0;
	async function load(path: string, quiet = false) {
		const seq = ++loadSeq;
		if (!quiet) loading = true;
		try {
			const f = await api.files.resolve(path);
			const { children: kids } = await api.files.children(f.id);
			if (seq !== loadSeq) return; // a newer navigation won
			folder = f;
			children = kids;
			error = '';
		} catch (err) {
			if (seq !== loadSeq) return;
			if (quiet && err instanceof ApiError && err.code === 'not_found') {
				goto('/files'); // the folder we're in was moved or deleted elsewhere
				return;
			}
			error = errorMessage(err);
		} finally {
			if (seq === loadSeq) loading = false;
		}
		api.files.usage().then((u) => (usage = u)).catch(() => {});
	}

	$effect(() => {
		const path = folderPath;
		creating = false;
		renamingId = null;
		load(path);
	});

	// Live updates: the server says "something changed", we re-read the folder.
	$effect(() => {
		const events = new EventSource('/api/v1/sync/events');
		let timer: ReturnType<typeof setTimeout> | undefined;
		events.addEventListener('change', () => {
			clearTimeout(timer);
			timer = setTimeout(() => load(folderPath, true), 250);
		});
		return () => {
			clearTimeout(timer);
			events.close();
		};
	});

	function showToast(text: string, undo?: () => void) {
		clearTimeout(toastTimer);
		toast = { text, undo };
		toastTimer = setTimeout(() => (toast = null), 6000);
	}

	async function act(fn: () => Promise<unknown>) {
		error = '';
		try {
			await fn();
			await load(folderPath, true);
		} catch (err) {
			error = errorMessage(err);
		}
	}

	function startCreate() {
		creating = true;
		newName = '';
	}

	function createFolder(e: SubmitEvent) {
		e.preventDefault();
		if (!folder || !newName.trim()) return;
		const parent = folder.id;
		act(async () => {
			await api.files.mkdir(parent, newName.trim());
			creating = false;
		});
	}

	function startRename(n: FileNode) {
		renamingId = n.id;
		renameValue = n.name;
	}

	function rename(e: SubmitEvent, n: FileNode) {
		e.preventDefault();
		const name = renameValue.trim();
		if (!name || name === n.name) {
			renamingId = null;
			return;
		}
		act(async () => {
			await api.files.move(n.id, { name }, n.version);
			renamingId = null;
		});
	}

	// Select the name without its extension, like file managers do.
	function selectBaseName(el: HTMLInputElement) {
		el.focus();
		const dot = el.value.lastIndexOf('.');
		el.setSelectionRange(0, dot > 0 ? dot : el.value.length);
	}

	function trash(n: FileNode) {
		act(async () => {
			await api.files.trash(n.id, n.version);
			showToast(m.files_moved_to_trash({ name: n.name }), () =>
				act(async () => {
					toast = null;
					await api.trash.restore(n.id);
				})
			);
		});
	}

	function move(id: string, target: { id: string; name: string }) {
		const n = children.find((c) => c.id === id);
		if (!n || n.id === target.id || n.parent_id === target.id) return;
		act(async () => {
			await api.files.move(n.id, { parent_id: target.id }, n.version);
			showToast(m.files_moved({ name: n.name, folder: target.name }));
		});
	}

	function upload(files: FileList | null | undefined) {
		if (folder && files?.length) uploads.add(files, folder.id);
	}

	// Drag and drop: files from the desktop upload; rows dragged onto a folder move.
	const isExternal = (e: DragEvent) => e.dataTransfer?.types.includes('Files') ?? false;
	const isNode = (e: DragEvent) => e.dataTransfer?.types.includes(NODE_TYPE) ?? false;

	function onAreaDragOver(e: DragEvent) {
		if (!isExternal(e)) return;
		e.preventDefault();
		dropActive = true;
	}

	function onAreaDrop(e: DragEvent) {
		if (!isExternal(e)) return;
		e.preventDefault();
		dropActive = false;
		upload(e.dataTransfer?.files);
	}

	function onTargetDragOver(e: DragEvent, id: string) {
		if (!isNode(e) || !id) return;
		e.preventDefault();
		dropTargetId = id;
	}

	function onTargetDrop(e: DragEvent, target: { id: string; name: string }) {
		if (!isNode(e) || !target.id) return;
		e.preventDefault();
		dropTargetId = null;
		move(e.dataTransfer!.getData(NODE_TYPE), target);
	}

	function modified(n: FileNode) {
		return formatDate(new Date(n.mtime_ms).toISOString());
	}

	const kindIcon = (n: FileNode) =>
		n.kind === 'dir'
			? 'folder'
			: n.mime?.startsWith('image/') || n.mime?.startsWith('video/')
				? 'photo'
				: n.mime?.startsWith('text/')
					? 'note'
					: 'file';
</script>

<svelte:head>
	<title>{folder && folder.path !== '/' ? folder.name : m.nav_files()} · KumoKeep</title>
</svelte:head>

<section
	class="files"
	class:drop-active={dropActive}
	ondragover={onAreaDragOver}
	ondragleave={(e) => {
		if (e.currentTarget === e.target) dropActive = false;
	}}
	ondrop={onAreaDrop}
	aria-busy={loading}
	aria-label={m.nav_files()}
>
	<header class="bar">
		<nav class="crumbs" aria-label={m.files_breadcrumb_label()}>
			{#each crumbs as c, i (c.path)}
				{#if i > 0}<Icon name="chevronRight" size={16} class="sep" />{/if}
				{#if i === crumbs.length - 1}
					<span class="crumb current" aria-current="page">{c.name}</span>
				{:else}
					<a
						class="crumb"
						class:drop-target={dropTargetId === c.path}
						href={hrefFor(c.path)}
						ondragover={(e) => onTargetDragOver(e, c.path)}
						ondragleave={() => (dropTargetId = null)}
						ondrop={(e) => dropOnCrumb(e, c)}>{c.name}</a
					>
				{/if}
			{/each}
		</nav>
		<div class="actions">
			{#if usage}
				<span class="usage">
					{usage.quota_bytes === null
						? m.files_usage({ used: formatBytes(usage.used_bytes) })
						: m.files_usage_quota({ used: formatBytes(usage.used_bytes), quota: formatBytes(usage.quota_bytes) })}
				</span>
			{/if}
			<button type="button" class="btn" onclick={startCreate} disabled={!folder}>
				<Icon name="folderPlus" />{m.files_new_folder()}
			</button>
			<button type="button" class="btn btn-primary" onclick={() => fileInput?.click()} disabled={!folder}>
				<Icon name="upload" />{m.files_upload()}
			</button>
			<input
				bind:this={fileInput}
				class="sr-only"
				type="file"
				multiple
				tabindex="-1"
				aria-hidden="true"
				onchange={(e) => {
					upload(e.currentTarget.files);
					e.currentTarget.value = '';
				}}
			/>
		</div>
	</header>

	{#if error}<p class="error" role="alert">{error}</p>{/if}

	{#if loading && !folder}
		<p class="muted">{m.common_loading()}</p>
	{:else if folder}
		<table class="list">
			<thead>
				<tr>
					<th class="name-col">{m.files_col_name()}</th>
					<th class="size-col">{m.files_col_size()}</th>
					<th class="date-col">{m.files_col_modified()}</th>
					<th class="act-col"><span class="sr-only">{m.files_col_actions()}</span></th>
				</tr>
			</thead>
			<tbody>
				{#if creating}
					<tr class="row editing">
						<td colspan="4">
							<form class="inline-form" onsubmit={createFolder}>
								<Icon name="folder" />
								<!-- svelte-ignore a11y_autofocus -->
								<input
									class="input small"
									bind:value={newName}
									aria-label={m.files_folder_name_label()}
									placeholder={m.files_folder_name_label()}
									autofocus
									onkeydown={(e) => e.key === 'Escape' && (creating = false)}
								/>
								<button type="submit" class="btn btn-primary">{m.files_create()}</button>
								<button type="button" class="btn btn-ghost" onclick={() => (creating = false)}>{m.files_cancel()}</button>
							</form>
						</td>
					</tr>
				{/if}
				{#each sorted as n (n.id)}
					<tr
						class="row"
						class:drop-target={dropTargetId === n.id}
						draggable={renamingId !== n.id}
						ondragstart={(e) => {
							e.dataTransfer?.setData(NODE_TYPE, n.id);
							e.dataTransfer!.effectAllowed = 'move';
						}}
						ondragover={(e) => n.kind === 'dir' && onTargetDragOver(e, n.id)}
						ondragleave={() => dropTargetId === n.id && (dropTargetId = null)}
						ondrop={(e) => n.kind === 'dir' && onTargetDrop(e, n)}
					>
						<td class="name-col">
							{#if renamingId === n.id}
								<form class="inline-form" onsubmit={(e) => rename(e, n)}>
									<Icon name={kindIcon(n)} />
									<input
										class="input small"
										bind:value={renameValue}
										aria-label={m.files_rename()}
										use:selectBaseName
										onkeydown={(e) => e.key === 'Escape' && (renamingId = null)}
									/>
									<button type="submit" class="btn btn-primary">{m.files_rename()}</button>
								</form>
							{:else if n.kind === 'dir'}
								<a class="name" href={hrefFor(n.path)}><Icon name="folder" class="dir-icon" />{n.name}</a>
							{:else}
								<a class="name" href={api.files.contentUrl(n.id)} download={n.name}>
									<Icon name={kindIcon(n)} />{n.name}
								</a>
							{/if}
						</td>
						<td class="size-col">{n.kind === 'dir' ? '—' : formatBytes(n.size)}</td>
						<td class="date-col">{modified(n)}</td>
						<td class="act-col">
							<div class="row-actions">
								{#if n.kind === 'file'}
									<a class="icon-btn" href={api.files.contentUrl(n.id)} download={n.name} title={m.files_download()} aria-label="{m.files_download()}: {n.name}">
										<Icon name="download" />
									</a>
								{/if}
								<button type="button" class="icon-btn" title={m.share_action()} aria-label="{m.share_action()}: {n.name}" onclick={() => (sharing = n)}>
									<Icon name="link" />
								</button>
								<button type="button" class="icon-btn" title={m.files_rename()} aria-label="{m.files_rename()}: {n.name}" onclick={() => startRename(n)}>
									<Icon name="edit" />
								</button>
								<button type="button" class="icon-btn danger" title={m.files_delete()} aria-label="{m.files_delete()}: {n.name}" onclick={() => trash(n)}>
									<Icon name="trash" />
								</button>
							</div>
						</td>
					</tr>
				{/each}
			</tbody>
		</table>
		{#if sorted.length === 0 && !creating}
			<div class="empty">
				<Icon name="upload" size={28} />
				<p>{m.files_empty()}</p>
			</div>
		{/if}
	{/if}

	{#if dropActive && folder}
		<div class="drop-hint" aria-hidden="true">
			<Icon name="upload" size={28} />
			{m.files_drop_here({ folder: folder.path === '/' ? m.nav_files() : folder.name })}
		</div>
	{/if}
</section>

<ShareDialog node={sharing} onclose={() => (sharing = null)} />

{#if toast}
	<div class="toast" role="status">
		<span>{toast.text}</span>
		{#if toast.undo}<button type="button" class="btn btn-ghost" onclick={toast.undo}>{m.files_undo()}</button>{/if}
	</div>
{/if}

<style>
	.files {
		position: relative;
		display: flex;
		flex-direction: column;
		gap: 16px;
		min-height: calc(100vh - 64px);
	}
	.bar {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
	}
	.crumbs {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: 4px;
		font-size: 20px;
		font-weight: 700;
		letter-spacing: -0.01em;
		min-width: 0;
	}
	.crumbs :global(.sep) {
		color: var(--faint);
	}
	.crumb {
		padding: 2px 6px;
		border-radius: 6px;
		color: var(--muted);
		text-decoration: none;
	}
	a.crumb:hover {
		color: var(--text);
		background: var(--raised-hover);
	}
	.crumb.current {
		color: var(--text);
	}
	.actions {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	.usage {
		font-size: 13px;
		color: var(--muted);
		margin-right: 4px;
	}
	.list {
		width: 100%;
		border-collapse: collapse;
		table-layout: fixed;
	}
	th {
		text-align: left;
		font-size: 12px;
		font-weight: 500;
		color: var(--faint);
		padding: 8px 12px;
		border-bottom: 1px solid var(--line);
	}
	td {
		padding: 0 12px;
		height: 44px;
		border-bottom: 1px solid var(--line);
		color: var(--text-2);
		font-size: 13px;
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}
	.name-col {
		width: auto;
	}
	.size-col {
		width: 110px;
	}
	.date-col {
		width: 140px;
	}
	.act-col {
		width: 164px;
	}
	.row:hover td,
	.row:focus-within td {
		background: var(--surface);
	}
	.row.drop-target td,
	.crumb.drop-target {
		background: var(--selected);
		color: var(--text);
	}
	.name {
		display: inline-flex;
		align-items: center;
		gap: 10px;
		max-width: 100%;
		color: var(--text);
		text-decoration: none;
		font-size: 14px;
	}
	.name:hover {
		color: var(--link-hover);
	}
	.name :global(.dir-icon) {
		color: var(--accent);
	}
	.row-actions {
		display: flex;
		justify-content: flex-end;
		gap: 2px;
		opacity: 0;
	}
	.row:hover .row-actions,
	.row:focus-within .row-actions {
		opacity: 1;
	}
	.icon-btn.danger:hover {
		color: var(--danger);
	}
	.inline-form {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	.input.small {
		height: 32px;
		max-width: 360px;
		font-size: 13px;
	}
	.empty {
		display: flex;
		flex-direction: column;
		align-items: center;
		gap: 10px;
		padding: 48px 24px;
		border: 1px dashed var(--line-strong);
		border-radius: var(--radius-lg);
		color: var(--muted);
		text-align: center;
	}
	.drop-active {
		outline: 2px dashed var(--accent);
		outline-offset: 8px;
		border-radius: var(--radius-lg);
	}
	.drop-hint {
		position: absolute;
		inset: 0;
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		gap: 10px;
		background: rgb(11 13 16 / 0.85);
		color: var(--text);
		font-weight: 600;
		border-radius: var(--radius-lg);
		pointer-events: none;
	}
	.muted {
		color: var(--muted);
	}
	.toast {
		position: fixed;
		left: 50%;
		bottom: 24px;
		transform: translateX(-50%);
		display: flex;
		align-items: center;
		gap: 12px;
		padding: 8px 8px 8px 16px;
		border-radius: var(--radius);
		background: var(--raised);
		border: 1px solid var(--line-strong);
		box-shadow: 0 8px 24px rgb(0 0 0 / 0.4);
		font-size: 13px;
		z-index: 20;
	}
	@media (max-width: 720px) {
		.date-col {
			display: none;
		}
		.row-actions {
			opacity: 1;
		}
	}
</style>
