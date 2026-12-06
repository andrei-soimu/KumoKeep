<script lang="ts" generics="P extends PublicPhoto">
	// Photos as a grid of square tiles, grouped by the month they were taken
	// unless grouped is false (an album in the order its photos were added).
	import Icon from './Icon.svelte';
	import { api, type Photo, type PublicPhoto } from './api';
	import { getLocale, photoDate } from './i18n';
	import { m } from './paraglide/messages.js';

	let {
		photos,
		selected,
		onopen,
		ontoggle,
		onmore,
		grouped = true,
		thumbnailUrl = (p) => api.photos.thumbnailUrl(p as unknown as Photo, 's')
	}: {
		photos: P[];
		grouped?: boolean;
		/** Where tiles come from; a shared album's own URLs on its page. */
		thumbnailUrl?: (p: P) => string;
		selected: Set<string>;
		onopen: (index: number) => void;
		ontoggle: (id: string, range: boolean) => void;
		/** Called when the end of the grid scrolls into view. */
		onmore?: () => void;
	} = $props();

	const groups = $derived.by(() => {
		if (!grouped) return [{ key: 'all', label: '', items: photos.map((photo, index) => ({ photo, index })) }];
		const locale = getLocale();
		const out: { key: string; label: string; items: { photo: P; index: number }[] }[] = [];
		photos.forEach((photo, index) => {
			const { date, timeZone } = photoDate(photo.taken_at);
			const key = new Intl.DateTimeFormat('en-CA', { year: 'numeric', month: '2-digit', timeZone }).format(date);
			let g = out[out.length - 1];
			if (!g || g.key !== key) {
				const label = new Intl.DateTimeFormat(locale, { month: 'long', year: 'numeric', timeZone }).format(date);
				g = { key, label: label.charAt(0).toLocaleUpperCase(getLocale()) + label.slice(1), items: [] };
				out.push(g);
			}
			g.items.push({ photo, index });
		});
		return out;
	});

	function src(p: P): string | null {
		return p.thumb_version > 0 ? thumbnailUrl(p) : null;
	}

	function duration(ms = 0) {
		const s = Math.round(ms / 1000);
		return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
	}

	let sentinel: HTMLElement | undefined = $state();
	$effect(() => {
		if (!sentinel || !onmore) return;
		const more = onmore;
		const io = new IntersectionObserver((entries) => entries.some((e) => e.isIntersecting) && more(), {
			rootMargin: '600px'
		});
		io.observe(sentinel);
		return () => io.disconnect();
	});
</script>

{#each groups as g (g.key)}
	<section class="month">
		{#if g.label}<h2>{g.label}</h2>{/if}
		<ul class="grid" aria-label={m.photos_grid_label()}>
			{#each g.items as { photo: p, index } (p.id)}
				{@const url = src(p)}
				<li class="tile" class:selected={selected.has(p.id)}>
					<button type="button" class="open" onclick={(e) => (selected.size ? ontoggle(p.id, e.shiftKey) : onopen(index))}>
						{#if url}
							<img src={url} alt={p.name} loading="lazy" decoding="async" />
						{:else}
							<span class="placeholder" class:pending={p.state === 'pending'}>
								<Icon name={p.kind === 'video' ? 'play' : 'photo'} size={22} />
							</span>
						{/if}
						{#if p.kind === 'video'}
							<span class="badge"><Icon name="play" size={12} />{duration(p.duration_ms)}</span>
						{/if}
					</button>
					<label class="check" title={m.photos_select()}>
						<input
							type="checkbox"
							checked={selected.has(p.id)}
							aria-label={`${m.photos_select()}: ${p.name}`}
							onclick={(e) => ontoggle(p.id, e.shiftKey)}
						/>
					</label>
				</li>
			{/each}
		</ul>
	</section>
{/each}
<div bind:this={sentinel} class="sentinel"></div>

<style>
	.month h2 {
		font-size: 15px;
		font-weight: 600;
		margin: 24px 0 10px;
		color: var(--text);
	}
	.month:first-child h2 {
		margin-top: 0;
	}
	.grid {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(150px, 1fr));
		gap: 4px;
	}
	.tile {
		position: relative;
		aspect-ratio: 1;
		border-radius: 6px;
		overflow: hidden;
		background: var(--surface);
	}
	.open {
		display: block;
		width: 100%;
		height: 100%;
		padding: 0;
		border: 0;
		background: none;
		cursor: pointer;
	}
	.open img {
		width: 100%;
		height: 100%;
		object-fit: cover;
		display: block;
		transition: transform 120ms ease;
	}
	.tile.selected .open img {
		transform: scale(0.88);
		border-radius: 6px;
	}
	.tile.selected {
		background: var(--selected);
		outline: 2px solid var(--accent);
		outline-offset: -2px;
	}
	.placeholder {
		width: 100%;
		height: 100%;
		display: flex;
		align-items: center;
		justify-content: center;
		color: var(--faint);
	}
	.placeholder.pending {
		animation: pulse 1.4s ease-in-out infinite;
	}
	@keyframes pulse {
		50% {
			background: var(--raised);
		}
	}
	.badge {
		position: absolute;
		right: 6px;
		bottom: 6px;
		display: inline-flex;
		align-items: center;
		gap: 3px;
		padding: 2px 6px;
		border-radius: 10px;
		background: rgb(0 0 0 / 0.6);
		color: #fff;
		font-size: 11px;
		font-weight: 600;
		pointer-events: none;
	}
	.check {
		position: absolute;
		top: 6px;
		left: 6px;
		display: flex;
		padding: 3px;
		border-radius: 50%;
		background: rgb(0 0 0 / 0.45);
		opacity: 0;
		transition: opacity 120ms;
	}
	.tile:hover .check,
	.tile.selected .check,
	.check:focus-within {
		opacity: 1;
	}
	.check input {
		margin: 0;
		width: 18px;
		height: 18px;
		accent-color: var(--accent);
		cursor: pointer;
	}
	.sentinel {
		height: 1px;
	}
	@media (hover: none) {
		.check {
			opacity: 1;
		}
	}
</style>
