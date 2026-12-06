<script lang="ts">
	// One photo or video at a time, full screen, with details and actions.
	// With shared, a visitor of an album link: its own URLs, and only the
	// date, size and download.
	import Icon from './Icon.svelte';
	import { api, type Album, type Photo } from './api';
	import { formatBytes, getLocale, photoDate } from './i18n';
	import { m } from './paraglide/messages.js';

	let {
		photos,
		index,
		albums = [],
		album,
		onindex,
		onclose,
		onaddto,
		ondelete,
		oncover,
		shared
	}: {
		photos: Photo[];
		index: number;
		albums?: Album[];
		/** The album being viewed, if any. */
		album?: Album | null;
		onindex: (i: number) => void;
		onclose: () => void;
		onaddto?: (albumId: string, ids: string[]) => void;
		ondelete?: (ids: string[]) => void;
		oncover?: (id: string) => void;
		shared?: {
			thumbnailUrl: (p: Photo, size: 's' | 'l') => string;
			contentUrl: (p: Photo) => string;
			downloadUrl: (p: Photo) => string;
		};
	} = $props();
	const thumbnailUrl = (p: Photo, size: 's' | 'l') =>
		shared ? shared.thumbnailUrl(p, size) : api.photos.thumbnailUrl(p, size);

	const photo = $derived(photos[index]);
	let details = $state<Photo | null>(null);
	let showInfo = $state(true);
	let dialog: HTMLDivElement | undefined = $state();

	$effect(() => {
		const id = photo?.id;
		details = null;
		if (id && !shared) api.photos.get(id).then((p) => (details = p)).catch(() => {});
	});
	$effect(() => {
		dialog?.focus();
	});

	function onkey(e: KeyboardEvent) {
		if (e.key === 'Escape') onclose();
		else if (e.key === 'ArrowLeft' && index > 0) onindex(index - 1);
		else if (e.key === 'ArrowRight' && index < photos.length - 1) onindex(index + 1);
		else return;
		e.preventDefault();
	}

	const taken = $derived.by(() => {
		if (!photo) return '';
		const { date, timeZone } = photoDate(photo.taken_at);
		return new Intl.DateTimeFormat(getLocale(), { dateStyle: 'full', timeStyle: 'short', timeZone }).format(date);
	});
	const sizeLine = $derived(
		photo
			? [photo.width ? `${photo.width} × ${photo.height}` : '', formatBytes(photo.size)].filter(Boolean).join(' · ')
			: ''
	);
	const contentUrl = $derived(photo ? (shared ? shared.contentUrl(photo) : api.files.contentUrl(photo.id)) : '');
	const downloadUrl = $derived(photo && shared ? shared.downloadUrl(photo) : contentUrl);
	const folderHref = $derived(
		photo && !shared ? '/files/Photos/' + photo.path.split('/').slice(0, -1).map(encodeURIComponent).join('/') : ''
	);
	// Browsers show these themselves when no preview could be made.
	const shownOriginal = $derived(
		photo && photo.thumb_version === 0 && ['image/jpeg', 'image/png', 'image/gif', 'image/webp', 'image/avif'].includes(photo.mime)
	);
	const coord = (v: number) => v.toFixed(5);
</script>

{#if photo}
	<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
	<div
		class="viewer"
		role="dialog"
		aria-modal="true"
		aria-label={photo.name}
		tabindex="-1"
		bind:this={dialog}
		onkeydown={onkey}
	>
		<div class="stage">
			<header class="bar">
				<button type="button" class="icon-btn" aria-label={m.photos_close()} title={m.photos_close()} onclick={onclose}>
					<Icon name="close" />
				</button>
				<span class="name">{photo.name}</span>
				<a class="icon-btn" href={downloadUrl} download={photo.name} aria-label={m.photos_download()} title={m.photos_download()}>
					<Icon name="download" />
				</a>
				<button
					type="button"
					class="icon-btn"
					class:on={showInfo}
					aria-pressed={showInfo}
					aria-label={m.photos_info()}
					title={m.photos_info()}
					onclick={() => (showInfo = !showInfo)}><Icon name="info" /></button
				>
				{#if ondelete}
					<button type="button" class="icon-btn danger" aria-label={m.photos_delete()} title={m.photos_delete()} onclick={() => ondelete([photo.id])}>
						<Icon name="trash" />
					</button>
				{/if}
			</header>
			<div class="media">
				{#if photo.kind === 'video'}
					<!-- svelte-ignore a11y_media_has_caption -->
					<video
						src={contentUrl}
						poster={photo.thumb_version ? thumbnailUrl(photo, 'l') : undefined}
						controls
						preload="metadata"
					></video>
				{:else if photo.thumb_version}
					<img src={thumbnailUrl(photo, 'l')} alt={photo.name} />
				{:else if shownOriginal}
					<img src={contentUrl} alt={photo.name} />
				{:else}
					<p class="muted">{m.photos_no_preview()}</p>
				{/if}
			</div>
			{#if index > 0}
				<button type="button" class="nav prev" aria-label={m.photos_previous()} onclick={() => onindex(index - 1)}>
					<Icon name="chevronRight" class="flip" size={28} />
				</button>
			{/if}
			{#if index < photos.length - 1}
				<button type="button" class="nav next" aria-label={m.photos_next()} onclick={() => onindex(index + 1)}>
					<Icon name="chevronRight" size={28} />
				</button>
			{/if}
		</div>

		{#if showInfo}
			<aside class="info" aria-label={m.photos_info()}>
				<dl>
					<dt>{m.photos_taken()}</dt>
					<dd>{taken}</dd>
					{#if photo.camera}
						<dt>{m.photos_camera()}</dt>
						<dd>{photo.camera}</dd>
					{/if}
					<dt>{m.photos_dimensions()}</dt>
					<dd>{sizeLine}</dd>
					{#if photo.latitude !== undefined && photo.longitude !== undefined}
						<dt>{m.photos_location()}</dt>
						<dd>
							{coord(photo.latitude)}, {coord(photo.longitude)}<br />
							<a
								href={`https://www.openstreetmap.org/?mlat=${photo.latitude}&mlon=${photo.longitude}#map=14/${photo.latitude}/${photo.longitude}`}
								target="_blank"
								rel="noopener noreferrer">{m.photos_location_map()}</a
							>
						</dd>
					{/if}
					{#if !shared}
						<dt>{m.photos_file()}</dt>
						<dd class="path"><a href={folderHref}>Photos/{photo.path}</a></dd>
					{/if}
					{#if details?.albums?.length}
						<dt>{m.photos_in_albums()}</dt>
						<dd>{albums.filter((a) => details?.albums?.includes(a.id)).map((a) => a.name).join(', ')}</dd>
					{/if}
				</dl>
				{#if albums.length && onaddto}
					<label class="field">
						<span class="field-label">{m.photos_add_to_album()}</span>
						<select
							class="select small"
							value=""
							onchange={(e) => {
								const id = e.currentTarget.value;
								e.currentTarget.value = '';
								if (id) {
									onaddto?.(id, [photo.id]);
									if (details) details = { ...details, albums: [...(details.albums ?? []), id] };
								}
							}}
						>
							<option value="">{m.photos_choose_album()}</option>
							{#each albums as a (a.id)}<option value={a.id}>{a.name}</option>{/each}
						</select>
					</label>
				{/if}
				{#if album && oncover && album.cover_id !== photo.id}
					<button type="button" class="btn small" onclick={() => oncover?.(photo.id)}>{m.photos_set_cover()}</button>
				{/if}
			</aside>
		{/if}
	</div>
{/if}

<style>
	.viewer {
		position: fixed;
		inset: 0;
		z-index: 30;
		display: flex;
		background: #050607;
		outline: none;
	}
	.stage {
		position: relative;
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
	}
	.bar {
		display: flex;
		align-items: center;
		gap: 4px;
		padding: 8px 12px;
		color: var(--text-2);
	}
	.bar .name {
		flex: 1;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		font-size: 13px;
		padding: 0 8px;
	}
	.icon-btn.on {
		color: var(--text);
		background: var(--raised);
	}
	.icon-btn.danger:hover {
		color: var(--danger);
	}
	.media {
		flex: 1;
		min-height: 0;
		display: flex;
		align-items: center;
		justify-content: center;
		padding: 0 56px 24px;
	}
	.media img,
	.media video {
		max-width: 100%;
		max-height: 100%;
		object-fit: contain;
		border-radius: 4px;
	}
	.nav {
		position: absolute;
		top: 50%;
		transform: translateY(-50%);
		width: 44px;
		height: 64px;
		border: 0;
		border-radius: var(--radius);
		background: rgb(255 255 255 / 0.06);
		color: var(--text);
		cursor: pointer;
		display: flex;
		align-items: center;
		justify-content: center;
	}
	.nav:hover {
		background: rgb(255 255 255 / 0.14);
	}
	.prev {
		left: 8px;
	}
	.next {
		right: 8px;
	}
	.nav :global(.flip) {
		transform: scaleX(-1);
	}
	.info {
		width: 300px;
		flex: none;
		padding: 20px;
		background: var(--surface);
		border-left: 1px solid var(--line);
		overflow-y: auto;
		display: flex;
		flex-direction: column;
		gap: 18px;
	}
	dl {
		margin: 0;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
	dt {
		font-size: 11px;
		text-transform: uppercase;
		letter-spacing: 0.06em;
		color: var(--faint);
		margin-top: 10px;
	}
	dt:first-child {
		margin-top: 0;
	}
	dd {
		margin: 0;
		font-size: 13px;
		color: var(--text-2);
		user-select: text;
	}
	.path {
		word-break: break-all;
	}
	.select.small {
		height: 34px;
		font-size: 13px;
	}
	.btn.small {
		height: 32px;
		font-size: 12px;
	}
	.muted {
		color: var(--muted);
	}
	@media (max-width: 800px) {
		.viewer {
			flex-direction: column;
		}
		.info {
			width: auto;
			max-height: 40vh;
			border-left: 0;
			border-top: 1px solid var(--line);
		}
		.media {
			padding: 0 8px 8px;
		}
	}
</style>
