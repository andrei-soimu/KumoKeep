<script lang="ts" module>
	import type { FileNode } from './api';

	export type PreviewKind = 'image' | 'pdf' | 'text' | 'video' | 'audio';

	// Images an <img> shows as pictures. Not SVG: it can carry script, and is
	// better downloaded than rendered here.
	const IMAGES = ['image/jpeg', 'image/png', 'image/gif', 'image/webp', 'image/avif', 'image/bmp'];
	const TEXT_TYPES = ['application/json', 'application/xml', 'application/yaml', 'application/x-yaml', 'application/toml', 'application/javascript', 'application/x-sh'];
	const TEXT_EXT = /\.(txt|md|markdown|csv|tsv|log|json|xml|ya?ml|toml|ini|conf|cfg|env|sh|bash|zsh|fish|py|js|mjs|ts|go|rs|c|h|cpp|hpp|java|kt|swift|rb|php|sql|css|scss|html?|svelte|vue|tex|srt|vtt)$/i;

	/** Files are read whole to show them; past these, only the download is offered. */
	const MAX_IMAGE = 25 << 20;
	const MAX_PDF = 30 << 20;
	/** Text files show their beginning. */
	export const TEXT_BYTES = 64 << 10;

	/** How a file can be previewed, or null. */
	export function previewKind(n: FileNode): PreviewKind | null {
		const mime = (n.mime ?? '').split(';')[0].trim().toLowerCase();
		if (n.kind !== 'file' || n.size === 0) return null;
		if (IMAGES.includes(mime)) return n.size <= MAX_IMAGE ? 'image' : null;
		if (mime === 'application/pdf' || /\.pdf$/i.test(n.name)) return n.size <= MAX_PDF ? 'pdf' : null;
		if (mime.startsWith('video/')) return 'video';
		if (mime.startsWith('audio/')) return 'audio';
		if (mime.startsWith('text/') || TEXT_TYPES.includes(mime) || TEXT_EXT.test(n.name)) return 'text';
		return null;
	}
</script>

<script lang="ts">
	import { api } from './api';
	import { m } from './paraglide/messages.js';

	let { node }: { node: FileNode } = $props();

	const kind = $derived(previewKind(node));

	// The server sends files as sandboxed downloads, never rendered on this
	// origin. Images and PDFs are fetched and shown from a blob whose type is
	// set here (so nothing can pass itself off as a page), text as text, and
	// media through the browser's players, none of which run what's inside.
	let url = $state('');
	let text = $state('');
	let truncated = $state(false);
	let status = $state<'loading' | 'ready' | 'failed'>('loading');

	$effect(() => {
		const n = node;
		const k = kind;
		url = text = '';
		truncated = false;
		status = 'loading';
		if (k === 'video' || k === 'audio') {
			url = api.files.contentUrl(n.id);
			return;
		}
		if (!k) return;
		const ctrl = new AbortController();
		let objectUrl = '';
		load(n, k, ctrl.signal)
			.then((r) => {
				if (ctrl.signal.aborted) return;
				if (r === null) {
					status = 'failed';
					return;
				}
				if (r instanceof Blob) url = objectUrl = URL.createObjectURL(r);
				else text = r;
				status = 'ready';
			})
			.catch(() => {
				if (!ctrl.signal.aborted) status = 'failed';
			});
		return () => {
			ctrl.abort();
			if (objectUrl) URL.revokeObjectURL(objectUrl);
		};
	});

	async function load(n: FileNode, k: PreviewKind, signal: AbortSignal): Promise<Blob | string | null> {
		const headers: HeadersInit = k === 'text' ? { Range: `bytes=0-${TEXT_BYTES - 1}` } : {};
		const res = await fetch(api.files.contentUrl(n.id), { signal, headers, credentials: 'same-origin' });
		if (!res.ok) return null;
		const buf = new Uint8Array(await res.arrayBuffer());
		switch (k) {
			case 'image':
				return new Blob([buf], { type: n.mime });
			case 'pdf':
				// Only a real PDF goes to the browser's PDF viewer.
				if (new TextDecoder().decode(buf.subarray(0, 5)) !== '%PDF-') return null;
				return new Blob([buf], { type: 'application/pdf' });
			case 'text': {
				if (buf.subarray(0, 8192).includes(0)) return null; // binary after all
				truncated = buf.length < n.size;
				// A cut may split a character: drop the broken end.
				return new TextDecoder('utf-8').decode(buf).replace(/�+$/, '');
			}
		}
		return null;
	}
</script>

{#if kind && status !== 'failed'}
	<div class="preview" class:media={kind === 'video' || kind === 'audio'} aria-label={m.files_preview()}>
		{#if kind === 'video'}
			<!-- svelte-ignore a11y_media_has_caption -->
			<video src={url} controls preload="metadata" onerror={() => (status = 'failed')}></video>
		{:else if kind === 'audio'}
			<audio src={url} controls preload="metadata" onerror={() => (status = 'failed')}></audio>
		{:else if status === 'loading'}
			<p class="muted loading">{m.files_preview_loading()}</p>
		{:else if kind === 'image'}
			<img src={url} alt={node.name} onerror={() => (status = 'failed')} />
		{:else if kind === 'pdf'}
			<iframe src="{url}#navpanes=0&view=FitH" title={node.name}></iframe>
		{:else}
			<pre class="selectable">{text}</pre>
			{#if truncated}<p class="muted more">{m.files_preview_more()}</p>{/if}
		{/if}
	</div>
{/if}

<style>
	.preview {
		margin-top: 16px;
		border: 1px solid var(--line);
		border-radius: 12px;
		background: var(--bg);
		overflow: hidden;
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		min-height: 120px;
	}
	.preview.media {
		min-height: 0;
		background: #000;
	}
	.loading {
		padding: 40px 16px;
		font-size: 13px;
	}
	img {
		display: block;
		max-width: 100%;
		max-height: 60vh;
		object-fit: contain;
	}
	video {
		display: block;
		width: 100%;
		max-height: 60vh;
	}
	audio {
		width: 100%;
		background: var(--surface);
	}
	iframe {
		display: block;
		width: 100%;
		height: 60vh;
		border: 0;
		background: #fff;
	}
	pre {
		align-self: stretch;
		margin: 0;
		padding: 12px 14px;
		max-height: 50vh;
		overflow: auto;
		font: 12.5px/1.5 ui-monospace, SFMono-Regular, Menlo, monospace;
		white-space: pre-wrap;
		word-break: break-word;
		color: var(--text);
	}
	.more {
		align-self: stretch;
		padding: 6px 14px 10px;
		font-size: 12px;
		border-top: 1px solid var(--line);
	}
</style>
