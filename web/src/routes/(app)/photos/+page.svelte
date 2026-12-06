<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import {
		api,
		errorMessage,
		Icon,
		m,
		onChange,
		ShareDialog,
		uploads,
		type Album,
		type AlbumSort,
		type Photo
	} from '#lib';
	import PhotoGrid from '#lib/PhotoGrid.svelte';
	import PhotoViewer from '#lib/PhotoViewer.svelte';

	// ?view=albums lists albums; ?album=<id> shows one; otherwise the timeline,
	// with ?filter=no-album only the photos in no album.
	const albumId = $derived(page.url.searchParams.get('album') ?? '');
	let sharing = $state<Album | null>(null);
	const noAlbum = $derived(!albumId && page.url.searchParams.get('filter') === 'no-album');
	const view = $derived(albumId ? 'album' : page.url.searchParams.get('view') === 'albums' ? 'albums' : 'timeline');

	let photos = $state<Photo[]>([]);
	let next = $state<string | null>(null);
	let processing = $state(0);
	let loading = $state(true);
	let loadingMore = false;
	let error = $state('');
	let albums = $state<Album[]>([]);
	let album = $state<Album | null>(null);
	let selected = $state(new Set<string>());
	let lastToggled = '';
	let viewing = $state<number | null>(null);
	let toast = $state<{ text: string; undo?: () => void } | null>(null);
	let toastTimer: ReturnType<typeof setTimeout> | undefined;
	let fileInput: HTMLInputElement | undefined = $state();

	let creatingAlbum = $state(false);
	let albumName = $state('');
	let renaming = $state(false);
	let renameValue = $state('');
	let confirmDelete = $state(false);

	function showToast(text: string, undo?: () => void) {
		clearTimeout(toastTimer);
		toast = { text, undo };
		toastTimer = setTimeout(() => (toast = null), 6000);
	}

	let seq = 0;
	/** Loads the first page; quiet keeps what's shown meanwhile and re-reads
	 * as many photos as are already loaded. */
	async function load(quiet = false) {
		const s = ++seq;
		if (!quiet) {
			loading = true;
			photos = [];
			next = null;
		}
		try {
			const [res, al] = await Promise.all([
				view === 'albums'
					? null
					: api.photos.timeline({
							album: albumId,
							no_album: noAlbum,
							limit: quiet ? Math.min(Math.max(photos.length, 200), 500) : 200
						}),
				api.albums.list()
			]);
			if (s !== seq) return;
			albums = al.albums;
			album = albumId ? (al.albums.find((a) => a.id === albumId) ?? null) : null;
			if (res) {
				photos = res.photos;
				next = res.next;
				processing = res.processing;
			}
			error = '';
		} catch (err) {
			if (s === seq) error = errorMessage(err);
		} finally {
			if (s === seq) loading = false;
		}
	}

	async function more() {
		if (!next || loadingMore) return;
		loadingMore = true;
		const s = seq;
		try {
			const res = await api.photos.timeline({ album: albumId, no_album: noAlbum, cursor: next });
			if (s !== seq) return;
			photos = [...photos, ...res.photos];
			next = res.next;
		} catch (err) {
			error = errorMessage(err);
		} finally {
			loadingMore = false;
		}
	}

	$effect(() => {
		void view;
		void albumId;
		void noAlbum;
		selected = new Set();
		viewing = null;
		renaming = confirmDelete = false;
		load();
	});

	// New or changed files: re-read. While photos are being prepared, check
	// back now and then (making thumbnails doesn't change any file).
	$effect(() => onChange(() => load(true), 2500));
	$effect(() => {
		if (processing === 0 || view === 'albums') return;
		const t = setTimeout(() => load(true), 3000);
		return () => clearTimeout(t);
	});

	function toggle(id: string, range: boolean) {
		const s = new Set(selected);
		if (range && lastToggled) {
			const a = photos.findIndex((p) => p.id === lastToggled);
			const b = photos.findIndex((p) => p.id === id);
			if (a >= 0 && b >= 0) {
				for (const p of photos.slice(Math.min(a, b), Math.max(a, b) + 1)) s.add(p.id);
				selected = s;
				lastToggled = id;
				return;
			}
		}
		if (s.has(id)) s.delete(id);
		else s.add(id);
		selected = s;
		lastToggled = id;
	}

	/** Uploads into this month's folder; from an album, into the album too,
	 * in the order picked (the upload queue adds them, so leaving the page
	 * doesn't stop it). */
	async function upload(list: FileList | null | undefined) {
		// Copy now: clearing the input (right after this is called) empties the list.
		const files = Array.from(list ?? []);
		if (!files.length) return;
		const into = view === 'album' ? albumId : '';
		try {
			const folder = await api.photos.uploadFolder();
			uploads.add(
				files,
				folder.id,
				into
					? async (done) => {
							const a = await api.albums.addPhotos(into, done.map((t) => t.nodeId));
							if (albumId === into) {
								album = a;
								load(true);
							}
						}
					: undefined
			);
		} catch (err) {
			error = errorMessage(err);
		}
	}

	async function setSort(sort: AlbumSort) {
		if (!album || album.sort === sort) return;
		try {
			album = await api.albums.update(album.id, { sort });
			load();
		} catch (err) {
			error = errorMessage(err);
		}
	}

	async function addTo(albumId: string, ids: string[]) {
		try {
			const a = await api.albums.addPhotos(albumId, ids);
			albums = albums.map((x) => (x.id === a.id ? a : x));
			showToast(m.photos_added({ album: a.name }));
			selected = new Set();
			if (noAlbum) photos = photos.filter((p) => !ids.includes(p.id)); // now in one
		} catch (err) {
			error = errorMessage(err);
		}
	}

	async function removeFromAlbum(ids: string[]) {
		if (!album) return;
		try {
			album = await api.albums.removePhotos(album.id, ids);
			photos = photos.filter((p) => !ids.includes(p.id));
			selected = new Set();
		} catch (err) {
			error = errorMessage(err);
		}
	}

	async function remove(ids: string[]) {
		const trashed: string[] = [];
		for (const id of ids) {
			try {
				await api.files.trash(id);
				trashed.push(id);
			} catch (err) {
				error = errorMessage(err);
			}
		}
		photos = photos.filter((p) => !trashed.includes(p.id));
		selected = new Set();
		if (viewing !== null) {
			if (!photos.length) viewing = null;
			else viewing = Math.min(viewing, photos.length - 1);
		}
		if (trashed.length) {
			showToast(m.photos_deleted({ count: trashed.length }), async () => {
				toast = null;
				for (const id of trashed) await api.trash.restore(id).catch(() => {});
				load(true);
			});
		}
	}

	async function createAlbum(e: SubmitEvent) {
		e.preventDefault();
		try {
			const a = await api.albums.create(albumName);
			const ids = [...selected];
			if (ids.length) await api.albums.addPhotos(a.id, ids);
			creatingAlbum = false;
			albumName = '';
			selected = new Set();
			goto(`?album=${a.id}`);
		} catch (err) {
			error = errorMessage(err);
		}
	}

	async function renameAlbum(e: SubmitEvent) {
		e.preventDefault();
		if (!album) return;
		try {
			album = await api.albums.update(album.id, { name: renameValue });
			renaming = false;
		} catch (err) {
			error = errorMessage(err);
		}
	}

	async function deleteAlbum() {
		if (!album) return;
		try {
			await api.albums.remove(album.id);
			goto('?view=albums');
		} catch (err) {
			error = errorMessage(err);
		}
	}

	async function setCover(id: string) {
		if (!album) return;
		try {
			album = await api.albums.update(album.id, { cover_id: id });
		} catch (err) {
			error = errorMessage(err);
		}
	}

	function coverUrl(a: Album) {
		return a.cover_id ? `/api/v1/photos/${encodeURIComponent(a.cover_id)}/thumbnail?size=s` : null;
	}
</script>

<section class="photos" aria-busy={loading}>
	<header class="bar">
		{#if view === 'album' && album}
			<a class="icon-btn" href="?view=albums" aria-label={m.photos_back()} title={m.photos_back()}>
				<Icon name="chevronRight" class="flip" />
			</a>
			{#if renaming}
				<form class="inline" onsubmit={renameAlbum}>
					<!-- svelte-ignore a11y_autofocus -->
					<input class="input small" bind:value={renameValue} aria-label={m.photos_album_name()} autofocus />
					<button class="btn btn-primary small" type="submit">{m.photos_rename_album()}</button>
					<button class="btn btn-ghost small" type="button" onclick={() => (renaming = false)}>{m.photos_cancel()}</button>
				</form>
			{:else}
				<h1>{album.name}</h1>
				<span class="muted">{m.photos_album_count({ count: album.count })}</span>
			{/if}
		{:else}
			<nav class="tabs" aria-label={m.nav_photos()}>
				<a href="/photos" aria-current={view === 'timeline' ? 'page' : undefined}>{m.photos_timeline()}</a>
				<a href="?view=albums" aria-current={view === 'albums' ? 'page' : undefined}>{m.photos_albums()}</a>
			</nav>
			{#if view === 'timeline'}
				<button type="button" class="chip" aria-pressed={noAlbum} onclick={() => goto(noAlbum ? '/photos' : '?filter=no-album')}>
					{#if noAlbum}<Icon name="check" size={14} />{/if}{m.photos_no_album()}
				</button>
			{/if}
		{/if}
		<span class="spacer"></span>
		{#if processing > 0 && view !== 'albums'}
			<span class="muted small">{m.photos_processing({ count: processing })}</span>
		{/if}
		{#if view === 'album' && album && !renaming}
			<label class="sort">
				<span class="sr-only">{m.photos_sort_label()}</span>
				<select class="select small" value={album.sort} onchange={(e) => setSort(e.currentTarget.value as AlbumSort)}>
					<option value="added">{m.photos_sort_added()}</option>
					<option value="taken">{m.photos_sort_taken()}</option>
				</select>
			</label>
			<button type="button" class="btn" onclick={() => (sharing = album)}>
				<Icon name="link" size={16} />{m.share_action()}
			</button>
			<button type="button" class="btn" onclick={() => ((renameValue = album?.name ?? ''), (renaming = true))}>
				<Icon name="edit" size={16} />{m.photos_rename_album()}
			</button>
			<button type="button" class="btn" onclick={() => (confirmDelete = !confirmDelete)}>
				<Icon name="trash" size={16} />{m.photos_delete_album()}
			</button>
			<button type="button" class="btn btn-primary" title={m.photos_upload_to_album()} onclick={() => fileInput?.click()}>
				<Icon name="upload" size={16} />{m.photos_upload()}
			</button>
		{:else if view === 'albums'}
			<button type="button" class="btn btn-primary" onclick={() => (creatingAlbum = true)}>
				<Icon name="plus" size={16} />{m.photos_new_album()}
			</button>
		{:else if view === 'timeline'}
			<button type="button" class="btn btn-primary" onclick={() => fileInput?.click()}>
				<Icon name="upload" size={16} />{m.photos_upload()}
			</button>
		{/if}
		<input
			bind:this={fileInput}
			class="sr-only"
			type="file"
			accept="image/*,video/*,.heic,.heif"
			multiple
			tabindex="-1"
			aria-hidden="true"
			onchange={(e) => {
				upload(e.currentTarget.files);
				e.currentTarget.value = '';
			}}
		/>
	</header>

	{#if confirmDelete && album}
		<div class="notice">
			<span>{m.photos_delete_album_confirm()}</span>
			<button type="button" class="btn small" onclick={deleteAlbum}>{m.photos_delete_album()}</button>
			<button type="button" class="btn btn-ghost small" onclick={() => (confirmDelete = false)}>{m.photos_cancel()}</button>
		</div>
	{/if}
	{#if creatingAlbum && !selected.size}
		<form class="notice" onsubmit={createAlbum}>
			<!-- svelte-ignore a11y_autofocus -->
			<input class="input small" bind:value={albumName} placeholder={m.photos_album_name()} aria-label={m.photos_album_name()} autofocus />
			<button class="btn btn-primary small" type="submit">{m.photos_create()}</button>
			<button class="btn btn-ghost small" type="button" onclick={() => (creatingAlbum = false)}>{m.photos_cancel()}</button>
		</form>
	{/if}
	{#if error}<p class="error" role="alert">{error}</p>{/if}

	{#if view === 'albums'}
		{#if !loading && albums.length === 0}
			<p class="muted empty">{m.photos_albums_empty()}</p>
		{/if}
		<ul class="albums">
			{#each albums as a (a.id)}
				{@const cover = coverUrl(a)}
				<li>
					<a class="album" href={`?album=${a.id}`}>
						<span class="cover">
							{#if cover}<img src={cover} alt="" loading="lazy" />{:else}<Icon name="photo" size={28} />{/if}
						</span>
						<span class="album-name">{a.name}</span>
						<span class="muted small">{m.photos_album_count({ count: a.count })}</span>
					</a>
				</li>
			{/each}
		</ul>
	{:else}
		{#if !loading && photos.length === 0}
			<div class="empty">
				{#if view === 'album'}
					<p class="muted">{m.photos_album_empty()}</p>
				{:else if noAlbum}
					<p class="muted">{m.photos_no_album_empty()}</p>
				{:else}
					<h2>{m.photos_empty_title()}</h2>
					<p class="muted">{m.photos_empty_body()}</p>
				{/if}
			</div>
		{/if}
		<PhotoGrid {photos} {selected} grouped={view !== 'album' || album?.sort !== 'added'} onopen={(i) => (viewing = i)} ontoggle={toggle} onmore={next ? more : undefined} />
	{/if}
</section>

{#if selected.size}
	<div class="selection" role="toolbar" aria-label={m.photos_selected({ count: selected.size })}>
		<span>{m.photos_selected({ count: selected.size })}</span>
		{#if albums.length}
			<select
				class="select small"
				value=""
				aria-label={m.photos_add_to_album()}
				onchange={(e) => {
					const id = e.currentTarget.value;
					e.currentTarget.value = '';
					if (id) addTo(id, [...selected]);
				}}
			>
				<option value="">{m.photos_add_to_album()}</option>
				{#each albums as a (a.id)}<option value={a.id}>{a.name}</option>{/each}
			</select>
		{/if}
		{#if creatingAlbum}
			<form class="inline" onsubmit={createAlbum}>
				<!-- svelte-ignore a11y_autofocus -->
				<input class="input small" bind:value={albumName} placeholder={m.photos_album_name()} aria-label={m.photos_album_name()} autofocus />
				<button class="btn btn-primary small" type="submit">{m.photos_create()}</button>
				<button class="btn btn-ghost small" type="button" onclick={() => (creatingAlbum = false)}>{m.photos_cancel()}</button>
			</form>
		{:else}
			<button type="button" class="btn small" onclick={() => (creatingAlbum = true)}>
				<Icon name="plus" size={14} />{m.photos_new_album()}
			</button>
		{/if}
		{#if view === 'album'}
			<button type="button" class="btn small" onclick={() => removeFromAlbum([...selected])}>{m.photos_remove_from_album()}</button>
		{/if}
		<button type="button" class="btn small" onclick={() => remove([...selected])}>
			<Icon name="trash" size={14} />{m.photos_delete()}
		</button>
		<button type="button" class="icon-btn" aria-label={m.photos_clear()} title={m.photos_clear()} onclick={() => (selected = new Set())}>
			<Icon name="close" />
		</button>
	</div>
{/if}

{#if viewing !== null}
	<PhotoViewer
		{photos}
		index={viewing}
		{albums}
		{album}
		onindex={(i) => {
			viewing = i;
			if (i >= photos.length - 5) more();
		}}
		onclose={() => (viewing = null)}
		onaddto={addTo}
		ondelete={remove}
		oncover={album ? setCover : undefined}
	/>
{/if}

{#if toast}
	<div class="toast" role="status">
		<span>{toast.text}</span>
		{#if toast.undo}<button type="button" class="btn btn-ghost" onclick={toast.undo}>{m.photos_undo()}</button>{/if}
	</div>
{/if}

<ShareDialog album={sharing} onclose={() => (sharing = null)} />
<style>
	.photos {
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	.bar {
		display: flex;
		align-items: center;
		gap: 10px;
		flex-wrap: wrap;
	}
	.bar h1 {
		font-size: 20px;
	}
	.bar :global(.flip) {
		transform: scaleX(-1);
	}
	.tabs {
		display: flex;
		gap: 4px;
	}
	.tabs a {
		padding: 6px 12px;
		border-radius: var(--radius);
		color: var(--muted);
		text-decoration: none;
		font-size: 15px;
		font-weight: 600;
	}
	.tabs a:hover {
		color: var(--text);
	}
	.tabs a[aria-current='page'] {
		color: var(--text);
		background: var(--raised);
	}
	.spacer {
		flex: 1;
	}
	.chip {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		height: 30px;
		padding: 0 12px;
		border: 1px solid var(--line-strong);
		border-radius: 15px;
		background: none;
		color: var(--text-2);
		font: 400 13px var(--font);
		cursor: pointer;
	}
	.chip:hover {
		color: var(--text);
		background: var(--raised-hover);
	}
	.chip[aria-pressed='true'] {
		border-color: var(--accent);
		background: var(--selected);
		color: var(--text);
	}
	.small {
		font-size: 12px;
	}
	.inline,
	.notice {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
	}
	.notice {
		padding: 10px 12px;
		border-radius: var(--radius);
		background: var(--surface);
		border: 1px solid var(--line);
		font-size: 13px;
	}
	.input.small,
	.select.small {
		height: 32px;
		font-size: 13px;
		padding: 0 10px;
		width: auto;
	}
	.btn.small {
		height: 30px;
		padding: 0 10px;
		font-size: 12px;
	}
	.muted {
		color: var(--muted);
	}
	.empty {
		padding: 48px 0;
		text-align: center;
		display: flex;
		flex-direction: column;
		gap: 8px;
		align-items: center;
	}
	.empty h2 {
		font-size: 17px;
	}
	.empty p {
		max-width: 460px;
	}
	.albums {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(180px, 1fr));
		gap: 16px;
	}
	.album {
		display: flex;
		flex-direction: column;
		gap: 4px;
		text-decoration: none;
		color: var(--text);
	}
	.cover {
		aspect-ratio: 1;
		border-radius: var(--radius-lg);
		overflow: hidden;
		background: var(--surface);
		display: flex;
		align-items: center;
		justify-content: center;
		color: var(--faint);
	}
	.cover img {
		width: 100%;
		height: 100%;
		object-fit: cover;
		transition: transform 160ms ease;
	}
	.album:hover .cover img {
		transform: scale(1.03);
	}
	.album-name {
		font-weight: 600;
		font-size: 14px;
	}
	.selection {
		position: fixed;
		left: 50%;
		bottom: 24px;
		transform: translateX(-50%);
		z-index: 20;
		display: flex;
		align-items: center;
		gap: 8px;
		padding: 8px 8px 8px 16px;
		border-radius: var(--radius-lg);
		background: var(--raised);
		border: 1px solid var(--line-strong);
		box-shadow: 0 8px 24px rgb(0 0 0 / 0.45);
		font-size: 13px;
		flex-wrap: wrap;
		max-width: calc(100vw - 32px);
	}
	.toast {
		position: fixed;
		left: 50%;
		bottom: 84px;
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
		z-index: 25;
	}
</style>
